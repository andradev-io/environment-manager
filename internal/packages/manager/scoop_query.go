package manager

import (
	"context"
	"errors"
	"io/fs"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// scoopScriptRel is where detection finds scoop under its root.
const scoopScriptRel = `\apps\scoop\current\bin\scoop.ps1`

// scoopDefaultGlobal is scoop's global root when neither SCOOP_GLOBAL nor
// ProgramData is set.
const scoopDefaultGlobal = `C:\ProgramData\scoop`

func (d scoop) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Scoop, q, true, false); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Scoop, err)
	}
	if err := checkWindowsPath(pkgid.Scoop, info.Path, "scoop.ps1"); err != nil {
		return refusedQuery(pkgid.Scoop, err)
	}
	return nil
}

// scoopRoots are the user root (from the detected scoop.ps1) and the global
// root (SCOOP_GLOBAL, else %ProgramData%\scoop, else C:\ProgramData\scoop).
// Only plain drive-letter paths are used.
func scoopRoots(q Query, info platform.ManagerInfo) ([]string, *QueryError) {
	p := info.Path
	if len(p) <= len(scoopScriptRel) || !strings.EqualFold(p[len(p)-len(scoopScriptRel):], scoopScriptRel) {
		return nil, unknownf(pkgid.Scoop, "scoop.ps1 is not at <root>%s, so its root is not known", scoopScriptRel)
	}
	user := p[:len(p)-len(scoopScriptRel)]
	if !cleanWindowsDir(user) {
		return nil, unknownf(pkgid.Scoop, "the scoop root %s is not a plain drive-letter path", quote(user))
	}
	global := scoopDefaultGlobal
	if v, ok := lookupEnv(q.Env, "SCOOP_GLOBAL", true); ok && v != "" {
		global = v
	} else if v, ok := lookupEnv(q.Env, "ProgramData", true); ok && v != "" {
		global = strings.TrimRight(v, `\`) + `\scoop`
	}
	if !cleanWindowsDir(global) {
		return nil, unknownf(pkgid.Scoop, "the global scoop root %s is not a plain drive-letter path", quote(global))
	}
	return []string{strings.TrimRight(user, `\`), strings.TrimRight(global, `\`)}, nil
}

type scoopState int

const (
	scoopAbsent scoopState = iota
	scoopPresent
	scoopUnclear
)

// scoopApp reads one root: absent when <root>\apps\<id> does not exist;
// present when <root>\apps\<id>\current is a folder holding a regular
// install record (scoopRecord); anything else (a failed or half-removed install, an error
// other than "does not exist") is unclear, and the second result says which
// check failed and how.
func scoopApp(files platform.Probe, root, id string) (scoopState, string) {
	app := root + `\apps\` + id
	fi, err := files.Stat(app)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return scoopAbsent, ""
	case err != nil || !fi.IsDir():
		return scoopUnclear, scoopProblem(app, "a folder", fi, err)
	}
	current := app + `\current`
	cur, err := files.Stat(current)
	if err != nil || !cur.IsDir() {
		return scoopUnclear, scoopProblem(current, "a folder", cur, err)
	}
	record, man, err := scoopRecord(files, current)
	if err != nil || !man.Mode().IsRegular() {
		return scoopUnclear, scoopProblem(record, "a regular file", man, err)
	}
	return scoopPresent, ""
}

// scoopRecord looks for the manifest scoop saves in an installed version:
// scoop-manifest.json, or manifest.json where an older scoop installed it. As
// in scoop's own lib/versions.ps1, the older name counts only when the newer
// one does not exist.
func scoopRecord(files platform.Probe, current string) (string, fs.FileInfo, error) {
	record := current + `\scoop-manifest.json`
	fi, err := files.Stat(record)
	if !errors.Is(err, fs.ErrNotExist) {
		return record, fi, err
	}
	older := current + `\manifest.json`
	oldInfo, oldErr := files.Stat(older)
	if errors.Is(oldErr, fs.ErrNotExist) {
		return record, nil, err
	}
	return older, oldInfo, oldErr
}

// scoopProblem says why path did not pass: the system's error, or the type
// the file system reports instead of the wanted one.
func scoopProblem(path, want string, fi fs.FileInfo, err error) string {
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return strconv.Quote(path) + ": " + quote(err.Error())
	}
	return strconv.Quote(path) + " is not " + want + " (mode " + fi.Mode().String() + ")"
}

// Installed reads files only (no process): Installed when either root has
// the app (scoopApp), NotInstalled when both roots have no folder for it,
// unknown otherwise or without Query.Files.
func (d scoop) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	if err := ctx.Err(); err != nil {
		return PresenceUnknown, &QueryError{Manager: pkgid.Scoop, Reason: "the query did not finish", Err: err}
	}
	if q.Files == nil {
		return PresenceUnknown, unknownf(pkgid.Scoop, "no file access was given, so scoop's app folders cannot be read")
	}
	roots, e := scoopRoots(q, info)
	if e != nil {
		return PresenceUnknown, e
	}
	absent := 0
	var problems []string
	for _, r := range roots {
		state, problem := scoopApp(q.Files, r, s.ID)
		switch state {
		case scoopPresent:
			return Installed, nil
		case scoopAbsent:
			absent++
		default:
			problems = append(problems, problem)
		}
	}
	if absent == len(roots) {
		return NotInstalled, nil
	}
	return PresenceUnknown, &QueryError{Manager: pkgid.Scoop,
		Reason: "scoop has a folder for " + quote(s.ID) + " without a complete current install: " + strings.Join(problems, "; "),
		Hint:   "check it with scoop status, or reinstall it yourself"}
}

func (scoop) PreflightRequired() bool { return false }
func (scoop) PreflightProven() bool   { return true }

func (scoop) Available(context.Context, Query, platform.ManagerInfo, catalog.Source) (bool, error) {
	return false, noPreflight(pkgid.Scoop)
}

// Classify: scoop exits 0 also when the app is already installed and 1 on
// abort (documented); its codes are not reliable otherwise, so the
// verification query decides.
func (scoop) Classify(exit int, unattended bool) Verdict {
	if exit == 0 {
		return successVerdict("scoop")
	}
	return failedVerdict("scoop", exit, "")
}
