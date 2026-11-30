package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

func (d nix) queryCheck(q Query, info platform.ManagerInfo, s catalog.Source) *QueryError {
	if e := checkQuery(pkgid.Nix, q, false, true); e != nil {
		return e
	}
	if err := checkSource(d, info, s, false); err != nil {
		return refusedQuery(pkgid.Nix, err)
	}
	if err := checkUnixPath(pkgid.Nix, info.Path, "nix"); err != nil {
		return refusedQuery(pkgid.Nix, err)
	}
	return nil
}

// nixProfileListArgs is the argv of the profile listing (after the program).
func nixProfileListArgs() []string {
	return []string{"--extra-experimental-features", "nix-command flakes", "profile", "list", "--json"}
}

// Installed: nix profile list --json, read by ParseNixProfile. A non-zero
// exit (a profile nix-env manages, an old nix) or JSON envmgr does not know
// is unknown. NotInstalled also needs a standard error that is empty or only
// nix's "warning: ..." notices (nix writes them in ordinary use: an unknown
// setting, a missing channels folder) with no error marker
// (stderrErrorMarkers); nix's own errors start with "error:".
func (d nix) Installed(ctx context.Context, q Query, info platform.ManagerInfo, s catalog.Source) (Presence, error) {
	if e := d.queryCheck(q, info, s); e != nil {
		return PresenceUnknown, e
	}
	res, e := q.run(ctx, pkgid.Nix, info.Path, nixProfileListArgs(), unixUserEnv(q.Env))
	if e != nil {
		return PresenceUnknown, e
	}
	if res.ExitCode != 0 {
		return PresenceUnknown, unknownf(pkgid.Nix, "%s", exitName("nix profile list", res.ExitCode))
	}
	p, err := ParseNixProfile(res.Stdout, s.ID)
	if p == NotInstalled && !stderrOnlyNotes(res.Stderr, "warning:") {
		return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list reported a problem on standard error, so its list may be incomplete")
	}
	return p, err
}

// nixElement is the part of a profile element envmgr reads.
type nixElement struct {
	Active     *bool    `json:"active"`
	AttrPath   string   `json:"attrPath"`
	StorePaths []string `json:"storePaths"`

	// name is the element's key in a version 3 profile; "" in version 2.
	name string
}

// nixMayBe reports whether an element without an attribute path could be
// attribute id: true unless the element has store paths envmgr can read and
// neither their package names nor the element's name look like id.
func nixMayBe(e nixElement, id string) bool {
	if len(e.StorePaths) == 0 {
		return true
	}
	names := make([]string, 0, len(e.StorePaths)+1)
	if e.name != "" {
		names = append(names, e.name)
	}
	for _, p := range e.StorePaths {
		n := nixStoreName(p)
		if n == "" {
			return true
		}
		names = append(names, n)
	}
	leaf := strings.ToLower(id[strings.LastIndexByte(id, '.')+1:])
	for _, n := range names {
		if nixNamesAlike(strings.ToLower(n), leaf) {
			return true
		}
	}
	return false
}

// nixStoreName is the package name in /nix/store/<hash>-<name>[-<version>...]:
// what follows the hash, up to the first "-" before a digit. "" when path is
// not of that shape.
func nixStoreName(path string) string {
	rest, ok := strings.CutPrefix(path, "/nix/store/")
	if !ok || strings.ContainsRune(rest, '/') {
		return ""
	}
	_, name, ok := strings.Cut(rest, "-")
	if !ok {
		return ""
	}
	for i := 0; i+1 < len(name); i++ {
		if name[i] == '-' && name[i+1] >= '0' && name[i+1] <= '9' {
			return name[:i]
		}
	}
	return name
}

// nixNamesAlike: the same name, or one is the other followed by a variant
// ("git" and "git-minimal", "nodejs" and "nodejs_20", "openssl" and
// "openssl3"). Wide on purpose: alike means unknown.
func nixNamesAlike(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	rest, ok := strings.CutPrefix(b, a)
	if !ok || a == "" {
		return false
	}
	return rest == "" || rest[0] == '-' || rest[0] == '_' || (rest[0] >= '0' && rest[0] <= '9')
}

// ParseNixProfile reads the output of "nix profile list --json" and reports
// whether attribute id of nixpkgs is installed. It knows two layouts [verify
// against the nix versions CI runs]: version 2, "elements" a list, and
// version 3, "elements" an object keyed by element name. An element matches
// when its attrPath is legacyPackages.<system>.<id> or packages.<system>.<id>.
//
//   - a matching active element: Installed;
//   - a matching element that is not active: unknown;
//   - an element without a readable attrPath (installed from a store path,
//     or a layout envmgr does not know) that may be the package (nixMayBe:
//     its name or a store path's name looks like id, or it has no store path
//     envmgr can read): unknown. The official nixos/nix image installs its
//     whole base profile from store paths, so the others do not count;
//   - otherwise, no matching element: NotInstalled;
//   - any other version, layout or trailing data: unknown.
func ParseNixProfile(out []byte, id string) (Presence, error) {
	dec := json.NewDecoder(bytes.NewReader(out))
	var doc struct {
		Version  *int            `json:"version"`
		Elements json.RawMessage `json:"elements"`
	}
	if err := dec.Decode(&doc); err != nil {
		return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list printed no JSON envmgr can read")
	}
	if dec.More() {
		return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list printed more than one JSON value")
	}
	if doc.Version == nil || len(doc.Elements) == 0 || string(bytes.TrimSpace(doc.Elements)) == "null" {
		return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list printed no version or elements")
	}
	var elems []nixElement
	switch *doc.Version {
	case 2:
		if err := json.Unmarshal(doc.Elements, &elems); err != nil {
			return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list (version 2) has elements envmgr cannot read")
		}
	case 3:
		var byName map[string]nixElement
		if err := json.Unmarshal(doc.Elements, &byName); err != nil {
			return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list (version 3) has elements envmgr cannot read")
		}
		for name, e := range byName {
			e.name = name
			elems = append(elems, e)
		}
	default:
		return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list printed version %d, which envmgr does not know", *doc.Version)
	}
	inactive, unnamed := false, false
	for _, e := range elems {
		if !nixAttrReadable(e.AttrPath) {
			unnamed = unnamed || nixMayBe(e, id)
			continue
		}
		if !nixAttrMatches(e.AttrPath, id) {
			continue
		}
		if e.Active == nil || *e.Active {
			return Installed, nil
		}
		inactive = true
	}
	switch {
	case inactive:
		return PresenceUnknown, unknownf(pkgid.Nix, "the profile has %s, but not active", quote(id))
	case unnamed:
		return PresenceUnknown, unknownf(pkgid.Nix, "the profile has an element without an attribute path, which may be %s", quote(id))
	}
	return NotInstalled, nil
}

// nixAttrReadable: attrPath names an attribute envmgr can compare: not
// empty, printable ASCII without spaces.
func nixAttrReadable(attrPath string) bool {
	if attrPath == "" {
		return false
	}
	for i := 0; i < len(attrPath); i++ {
		if c := attrPath[i]; c <= ' ' || c > '~' {
			return false
		}
	}
	return true
}

func nixAttrMatches(attrPath, id string) bool {
	for _, prefix := range []string{"legacyPackages.", "packages."} {
		rest, ok := strings.CutPrefix(attrPath, prefix)
		if !ok {
			continue
		}
		system, attr, ok := strings.Cut(rest, ".")
		if ok && system != "" && attr == id {
			return true
		}
	}
	return false
}

func (nix) PreflightRequired() bool { return false }
func (nix) PreflightProven() bool   { return true }

func (nix) Available(context.Context, Query, platform.ManagerInfo, catalog.Source) (bool, error) {
	return false, noPreflight(pkgid.Nix)
}

// Classify: nix exits 0 on success, non-zero on failure [verify codes].
func (nix) Classify(exit int, unattended bool) Verdict {
	if exit == 0 {
		return successVerdict("nix")
	}
	return failedVerdict("nix", exit, "")
}
