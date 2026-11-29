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
// is unknown.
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
	return ParseNixProfile(res.Stdout, s.ID)
}

// nixElement is the part of a profile element envmgr reads.
type nixElement struct {
	Active   *bool  `json:"active"`
	AttrPath string `json:"attrPath"`
}

// ParseNixProfile reads the output of "nix profile list --json" and reports
// whether attribute id of nixpkgs is installed. It knows two layouts [verify
// against the nix versions CI runs]: version 2, "elements" a list, and
// version 3, "elements" an object keyed by element name. An element matches
// when its attrPath is legacyPackages.<system>.<id> or packages.<system>.<id>.
//
//   - a matching active element: Installed;
//   - a matching element that is not active: unknown;
//   - no matching element: NotInstalled;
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
		for _, e := range byName {
			elems = append(elems, e)
		}
	default:
		return PresenceUnknown, unknownf(pkgid.Nix, "nix profile list printed version %d, which envmgr does not know", *doc.Version)
	}
	inactive := false
	for _, e := range elems {
		if !nixAttrMatches(e.AttrPath, id) {
			continue
		}
		if e.Active == nil || *e.Active {
			return Installed, nil
		}
		inactive = true
	}
	if inactive {
		return PresenceUnknown, unknownf(pkgid.Nix, "the profile has %s, but not active", quote(id))
	}
	return NotInstalled, nil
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
