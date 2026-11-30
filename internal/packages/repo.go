package packages

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// dotfilesState is what the package service reads of the dotfiles state in
// the envmgr home (read only: dotfiles.Store.LoadConfig and LoadApplied).
type dotfilesState struct {
	repo       string // the registered repository; "" when none
	configErr  error  // dotfiles.json could not be read
	applied    dotfiles.Applied
	appliedErr error  // dotfiles-applied.json could not be read
	skipped    string // why nothing was read (the envmgr home is not a local path)
}

// readDotfilesState reads the registered repository and the applied record.
// On Windows an envmgr home that is not a plain drive-letter path (a UNC or
// device path) is not read at all, so that planning contacts no network
// share by itself; the package file location refuses such a home anyway.
func readDotfilesState(goos, home string) dotfilesState {
	if home == "" {
		return dotfilesState{skipped: "there is no envmgr home"}
	}
	abs, err := filepath.Abs(home)
	if err != nil {
		return dotfilesState{skipped: "the envmgr home " + Safe(home) + " cannot be made absolute"}
	}
	if goos == "windows" && !cleanDrivePath(abs) {
		return dotfilesState{skipped: "the envmgr home " + Safe(abs) + " is not a plain local drive path"}
	}
	st := dotfiles.Store{Dir: abs}
	var out dotfilesState
	cfg, ok, err := st.LoadConfig()
	switch {
	case err != nil:
		out.configErr = stateErr("the dotfiles registration", filepath.Join(abs, "dotfiles.json"), err)
	case ok && !filepath.IsAbs(cfg.Dir):
		// A relative folder would be read against the current directory,
		// where anyone could have put a package file that would then be
		// trusted as the person's own.
		out.configErr = &pathError{msg: fmt.Sprintf("the dotfiles registration %s names the relative folder %s, which envmgr does not use (it would depend on the current directory); register the repository again with envmgr dotfiles register <absolute folder>",
			Safe(filepath.Join(abs, "dotfiles.json")), quote(cfg.Dir))}
	case ok:
		out.repo = cfg.Dir
	}
	out.applied, err = st.LoadApplied()
	if err != nil {
		out.appliedErr = stateErr("the dotfiles applied record", filepath.Join(abs, "dotfiles-applied.json"), err)
	}
	return out
}

// stateErr names a dotfiles state file that cannot be used, safely for a
// terminal.
func stateErr(what, path string, err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return &pathError{msg: fmt.Sprintf("%s %s cannot be read: %s", what, Safe(path), osText(err)), cause: err}
	}
	return &pathError{msg: fmt.Sprintf("%s %s is not valid: %s", what, Safe(path), osText(err)), cause: err}
}

// repoFile decides Plan.RepoFile for the package file at given (absolute,
// as located): true when its resolved path (links followed, junctions
// included; compared ignoring case on Windows and macOS) is inside the
// registered dotfiles repository, or when given or the resolved path is, or
// lies inside, a destination of the dotfiles applied record (copy mode
// included), resolved or as recorded.
//
// It never answers false because something could not be read or resolved:
// then the answer is true (phase 5 asks before installing from a repository
// file unreviewed, so true is the safe direction) and the note says why.
func repoFile(given string, explicit bool, st dotfilesState) (bool, string) {
	const unsure = "treated as a dotfiles repository file because "
	if st.skipped != "" {
		return true, unsure + st.skipped + ", so the dotfiles state was not read"
	}
	if st.configErr != nil {
		return true, unsure + st.configErr.Error()
	}
	if st.appliedErr != nil {
		return true, unsure + st.appliedErr.Error()
	}
	var allow func(string) bool
	if explicit {
		// a file given on a share may resolve inside that share
		allow = dotfiles.AllowInside(given)
	}
	real, err := dotfiles.RealPath(given, allow)
	if err != nil {
		return true, unsure + "its real location could not be resolved (" + osText(err) + ")"
	}
	paths := []string{filepath.Clean(given), real}

	if st.repo != "" {
		roots, why := resolvedRoots(st.repo)
		if why != "" {
			return true, unsure + "the dotfiles repository " + why
		}
		if anyWithin(paths, roots) {
			return true, ""
		}
	}
	for _, l := range st.applied.Links {
		for _, d := range []string{l.Dest, l.Real} {
			if d == "" {
				continue
			}
			roots, why := resolvedRoots(d)
			if why != "" {
				return true, unsure + "the dotfiles destination " + why
			}
			if anyWithin(paths, roots) {
				return true, ""
			}
		}
	}
	return false, ""
}

// resolvedRoots returns p (absolute, cleaned) and where it really is. A
// path that does not exist resolves to itself (RealPath walks up to what
// exists). Any other failure is returned as a reason.
func resolvedRoots(p string) ([]string, string) {
	if !filepath.IsAbs(p) {
		return nil, Safe(p) + " is not an absolute path"
	}
	p = filepath.Clean(p)
	r, err := dotfiles.RealPath(p, nil)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return []string{p}, ""
		}
		return nil, Safe(p) + " could not be resolved (" + osText(err) + ")"
	}
	return []string{p, r}, ""
}

func anyWithin(paths, roots []string) bool {
	for _, p := range paths {
		for _, r := range roots {
			if within(runtime.GOOS, p, r) {
				return true
			}
		}
	}
	return false
}

// within reports whether child is parent or lies inside it, element by
// element, ignoring case on Windows and macOS (their usual file systems do;
// ignoring case can only make the answer true, the safe direction).
func within(goos, child, parent string) bool {
	eq := func(a, b string) bool { return a == b }
	if goos == "windows" || goos == "darwin" {
		eq = strings.EqualFold
	}
	cv, pv := filepath.VolumeName(child), filepath.VolumeName(parent)
	if !eq(cv, pv) {
		return false
	}
	sep := func(r rune) bool { return r == '/' || r == filepath.Separator }
	ce := strings.FieldsFunc(child[len(cv):], sep)
	pe := strings.FieldsFunc(parent[len(pv):], sep)
	if len(pe) > len(ce) {
		return false
	}
	for i := range pe {
		if !eq(ce[i], pe[i]) {
			return false
		}
	}
	return true
}
