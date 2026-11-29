package catalog

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog/strictyaml"
)

// validationError holds every problem Validate found, in a fixed order.
type validationError struct{ errs []error }

func (e *validationError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "invalid catalog: %d problem", len(e.errs))
	if len(e.errs) != 1 {
		b.WriteString("s")
	}
	for _, err := range e.errs {
		b.WriteString("\n")
		b.WriteString(err.Error())
	}
	return b.String()
}

func (e *validationError) Unwrap() []error      { return e.errs }
func (e *validationError) Is(target error) bool { return target == ErrInvalidSource }

// Validate checks a folder of catalog source files (the catalog repo's
// packages folder) with every rule of section 4.3: each file passes
// ParseSourceFile, and over the whole catalog no Windows device name, no
// lookalike names (equal after removing '.', '_' and '-'), no retired name
// (also after that folding), and one id per package (the same manager,
// bucket and id, case-folded for winget, scoop and choco, in two packages
// only when both sources list each other in sharedWith; one-sided, unknown,
// self and unused sharedWith names are errors). retired is checked too.
//
// dir holds only package files: every entry must be a regular file named
// <name>.yaml (links, folders and any other file are errors), there must be
// at least one and at most MaxPackages, and each must be at most 256 KiB.
//
// It reports every problem it finds, not just the first, in a fixed order
// (files by name, then the whole-catalog rules), as one error that matches
// ErrInvalidSource; errors.As can reach each problem through Unwrap.
func Validate(dir fs.FS, retired []Retired) error {
	_, err := loadSources(dir, retired)
	return err
}

// loadSources reads and validates dir and returns its packages in file name
// order.
func loadSources(dir fs.FS, retired []Retired) ([]Package, error) {
	if dir == nil {
		return nil, &validationError{errs: []error{errors.New("no catalog folder")}}
	}
	entries, err := fs.ReadDir(dir, ".")
	if err != nil {
		return nil, &validationError{errs: []error{fmt.Errorf("cannot read the catalog folder: %v", ioReason(err))}}
	}
	if len(entries) == 0 {
		return nil, &validationError{errs: []error{errors.New("the catalog folder holds no package files")}}
	}
	if len(entries) > MaxPackages {
		return nil, &validationError{errs: []error{fmt.Errorf("the catalog folder holds %d entries, more than the %d packages an index may have", len(entries), MaxPackages)}}
	}
	var errs []error
	var pkgs []Package
	for _, e := range entries { // fs.ReadDir sorts by name
		name := e.Name()
		shown := displayName(name)
		switch {
		case e.IsDir():
			errs = append(errs, fmt.Errorf("%s: unexpected folder: the catalog folder holds only <name>%s files", shown, SourceFileExt))
			continue
		case !e.Type().IsRegular():
			errs = append(errs, fmt.Errorf("%s: not a regular file (links and special files are not read)", shown))
			continue
		case !strings.HasSuffix(name, SourceFileExt):
			if _, err := sourceStem(name); err != nil {
				errs = append(errs, fmt.Errorf("%s: unexpected file: %w", shown, err))
			} else {
				errs = append(errs, fmt.Errorf("%s: unexpected file: the catalog folder holds only <name>%s files", shown, SourceFileExt))
			}
			continue
		}
		data, err := readSource(dir, name)
		if err != nil {
			errs = append(errs, &sourceError{file: shown, err: err})
			continue
		}
		p, err := ParseSourceFile(name, data)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		pkgs = append(pkgs, p)
	}
	if err := checkCatalogRules(pkgs, retired); err != nil {
		var joined interface{ Unwrap() []error }
		if errors.As(err, &joined) {
			errs = append(errs, joined.Unwrap()...)
		} else {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, &validationError{errs: errs}
	}
	return pkgs, nil
}

// readSource reads one source file, refusing anything that is not a regular
// file or is larger than a source file may be, without reading it all.
func readSource(dir fs.FS, name string) ([]byte, error) {
	f, err := dir.Open(name)
	if err != nil {
		return nil, fmt.Errorf("cannot open: %v", ioReason(err))
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("cannot stat: %v", ioReason(err))
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	const limit = strictyaml.MaxBytesNormal
	if st.Size() > limit {
		return nil, fmt.Errorf("the file is %d bytes; the limit is %d bytes", st.Size(), limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Errorf("cannot read: %v", ioReason(err))
	}
	if len(data) > limit {
		return nil, fmt.Errorf("the file is larger than %d bytes", limit)
	}
	return data, nil
}

// ioReason returns the reason of a file system error without the path it
// names (a path is file text that may not be safe to print; the caller names
// the file itself).
func ioReason(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}
