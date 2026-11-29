package packages

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// ErrChanged is matched by Commit's error when the package file is no
// longer byte for byte what was shown: nothing was written.
var ErrChanged = errors.New("the package file changed since it was shown; nothing was written: run envmgr packages adopt again")

// Adoption is a prepared `envmgr packages adopt` (section 4.4): everything
// the review must show, and the rewrite Commit makes once a person said yes.
type Adoption struct {
	Location pkgfile.Location
	// Data is the file as read and shown; Adopted is Data without its origin
	// line (pkgfile.Adopt), what Commit writes.
	Data, Adopted []byte
	// File is Adopted parsed as Private: exactly what is in effect after
	// adopting. (pkgfile has no way to read a file with origin under the
	// Private item rules, which a copy with added mappings needs, so the
	// review shows the parsed result of the rewrite itself.)
	File *pkgfile.File
	// OriginRef and OwnerID are the origin key being removed; OriginLine
	// and OriginText its line number and the exact line (without its line
	// break).
	OriginRef  string
	OwnerID    int64
	OriginLine int
	OriginText string
	// Comments is the number of comment lines that stay in the file (they
	// have no effect and are not part of the review).
	Comments int
	// Plans has one plan per group of File, in file order, for this
	// machine as it would be after adopting (Private, the built-in
	// catalog). Entries follow the group's items.
	Plans []plan.Plan
	// Header is a plan without entries: machine, managers, file, RepoFile.
	Header   plan.Plan
	Notes    []string
	Warnings []string

	info os.FileInfo // Lstat of the file when it was read
	read func(pkgfile.Location) ([]byte, error)
}

// PrepareAdopt reads the package file (explicit, else located) and
// prepares its adoption. It writes nothing. A file without origin gives
// pkgfile.ErrNothingToAdopt; an invalid file or one Adopt refuses, an error
// matching pkgfile.ErrInvalid. A file that is a link (symbolic link,
// junction or other reparse point) is refused: replacing it would cut the
// link, and writing through it would change a file elsewhere; the person
// adopts the file it leads to by naming it.
func (s *Service) PrepareAdopt(ctx context.Context, file string) (*Adoption, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env := shell.CleanEnviron(s.Environ)
	home, err := s.home(env)
	if err != nil && file == "" {
		return nil, err
	}
	st := s.state(runtime.GOOS, home)
	loc, data, err := s.find(file, home, st)
	if err != nil {
		return nil, err
	}
	fi, err := os.Lstat(loc.Path)
	if err != nil {
		return nil, fileErr("package file", loc.Path, err)
	}
	if err := adoptable(loc.Path, fi); err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o200 == 0 {
		// Windows cannot replace a read-only file, and on Unix replacing it
		// would quietly rewrite a file someone marked read-only.
		return nil, fmt.Errorf("package file %s is read-only; adopting rewrites it, so make it writable first if you want to adopt it (nothing was changed)", Safe(loc.Path))
	}
	adopted, err := pkgfile.Adopt(data)
	if err != nil {
		if errors.Is(err, pkgfile.ErrNothingToAdopt) {
			return nil, fmt.Errorf("package file %s: %w", Safe(loc.Path), err)
		}
		return nil, inFile(loc.Path, err)
	}
	after, err := pkgfile.Parse(adopted, pkgfile.Private)
	if err != nil {
		return nil, inFile(loc.Path, err)
	}
	a := &Adoption{Location: loc, Data: data, Adopted: adopted, File: after, info: fi, read: s.readFn()}
	if err := a.readOrigin(); err != nil {
		return nil, err
	}

	for _, ig := range loc.Ignored {
		a.Notes = append(a.Notes, "ignored "+Safe(ig)+": the dotfiles repository's package file wins")
	}
	repo, note := repoFile(loc.Path, file != "", st)
	if note != "" {
		a.Notes = append(a.Notes, "Package file "+note+".")
	}
	origin := loc.Origin
	if file != "" {
		origin = pkgfile.Origin{Kind: pkgfile.OriginPath, Ref: loc.Path}
	}
	base := plan.Input{
		File:       after,
		Catalog:    catalog.Builtin(),
		Mode:       manager.Mode{},
		FileOrigin: origin,
		FilePath:   loc.Path,
		FileHash:   pkgfile.Hash(adopted),
		RepoFile:   repo,
	}
	warns, err := s.machine(ctx, nil, env, &base)
	if err != nil {
		return nil, err
	}
	a.Warnings = warns
	if a.Header, err = plan.Build(base); err != nil {
		return nil, err
	}
	for _, g := range after.Groups {
		// One group at a time: the same name may sit in two groups with
		// different options, which Select refuses only when both are
		// planned together.
		items, err := after.Select([]string{g.Name}, nil)
		if err != nil {
			return nil, inFile(loc.Path, fmt.Errorf("group %s cannot be shown: %w", quote(g.Name), err))
		}
		in := base
		in.Items = items
		p, err := plan.Build(in)
		if err != nil {
			return nil, err
		}
		if len(p.Entries) != len(items) {
			return nil, fmt.Errorf("group %s: %d items planned as %d entries", quote(g.Name), len(items), len(p.Entries))
		}
		a.Plans = append(a.Plans, p)
	}
	return a, nil
}

// readOrigin finds the removed line and the origin values in Data.
func (a *Adoption) readOrigin() error {
	n := len(a.Data) - len(a.Adopted)
	if n <= 0 {
		return errors.New("internal error: adopting removes nothing")
	}
	i := 0
	for i < len(a.Adopted) && a.Data[i] == a.Adopted[i] {
		i++
	}
	if !bytes.Equal(append(append([]byte(nil), a.Data[:i]...), a.Data[i+n:]...), a.Adopted) {
		return errors.New("internal error: adopting changes more than one line")
	}
	line := bytes.TrimRight(a.Data[i:i+n], "\r\n")
	a.OriginText = string(line)
	a.OriginLine = bytes.Count(a.Data[:i], []byte("\n")) + 1

	doc, err := strictyaml.Parse(a.Data, strictyaml.Options{MaxBytes: pkgfile.MaxBytes})
	if err != nil {
		return err
	}
	o := doc.Root().Get("origin")
	if o == nil || o.Line() != a.OriginLine {
		return errors.New("internal error: the removed line is not the origin line")
	}
	ref := o.Get("ref")
	if ref == nil {
		return errors.New("internal error: origin has no ref")
	}
	if a.OriginRef, err = ref.AsString(); err != nil {
		return err
	}
	if id := o.Get("ownerId"); id != nil {
		if a.OwnerID, err = id.AsInt(1, math.MaxInt64); err != nil {
			return err
		}
	}
	kept, err := strictyaml.Parse(a.Adopted, strictyaml.Options{MaxBytes: pkgfile.MaxBytes})
	if err != nil {
		return err
	}
	last := 0
	for _, c := range kept.Comments() {
		if c.Line != last {
			a.Comments++
			last = c.Line
		}
	}
	return nil
}

func (s *Service) readFn() func(pkgfile.Location) ([]byte, error) {
	if s.read != nil {
		return s.read
	}
	return pkgfile.Read
}

// adoptable refuses a link and anything but a regular file.
func adoptable(p string, fi os.FileInfo) error {
	switch m := fi.Mode(); {
	case m&(os.ModeSymlink|os.ModeIrregular) != 0:
		return fmt.Errorf("package file %s is a link; envmgr does not rewrite a link (that would replace it with a file) or the file behind it (it lies elsewhere): adopt that file by naming it with --file", Safe(p))
	case !m.IsRegular():
		return fmt.Errorf("package file %s is not a regular file", Safe(p))
	}
	return nil
}

// Commit writes Adopted in place of the file, atomically: a temporary file
// in the same folder, with the file's permission bits, renamed over it. It
// refuses (ErrChanged) when the file is no longer byte for byte Data, or is
// no longer the same regular file, checked again immediately before the
// rename. On failure the temporary file is removed and the package file is
// unchanged.
func (a *Adoption) Commit() (err error) {
	p := a.Location.Path
	if err := a.unchanged(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), strings.ReplaceAll(filepath.Base(p), "*", "_")+".adopt-*.tmp")
	if err != nil {
		return fileErr("cannot write next to the package file", p, err)
	}
	tmpName := tmp.Name()
	defer func() {
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.Write(a.Adopted); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fileErr("cannot write the temporary file", tmpName, err)
	}
	if err = os.Chmod(tmpName, a.info.Mode().Perm()); err != nil {
		return fileErr("cannot set the permissions of", tmpName, err)
	}
	if err = a.unchanged(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, p); err != nil {
		return fileErr("cannot replace the package file", p, err)
	}
	return nil
}

// unchanged checks that the file is still the regular file read, with the
// same bytes.
func (a *Adoption) unchanged() error {
	p := a.Location.Path
	fi, err := os.Lstat(p)
	if err != nil {
		return fmt.Errorf("%w (%s)", ErrChanged, osText(err))
	}
	if err := adoptable(p, fi); err != nil {
		return fmt.Errorf("%w (%v)", ErrChanged, err)
	}
	if !os.SameFile(fi, a.info) {
		return fmt.Errorf("%w (it was replaced by another file)", ErrChanged)
	}
	now, err := a.read(a.Location)
	if err != nil {
		return fmt.Errorf("%w (%v)", ErrChanged, err)
	}
	if !bytes.Equal(now, a.Data) {
		return ErrChanged
	}
	return nil
}
