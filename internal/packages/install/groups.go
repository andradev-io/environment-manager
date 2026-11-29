package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// GroupsFile holds the remembered groups (phase 5 plan, section 2).
const GroupsFile = "packages.json"

const groupsVersion = 1

// maxGroups is the most remembered groups (a package file has at most 100).
const maxGroups = 100

type groupsDoc struct {
	Version int      `json:"version"`
	Groups  []string `json:"groups"`
}

// RememberedGroups returns the remembered groups of s's envmgr home, in the
// order they were written; nil when there are none. A file that cannot be
// trusted is not used: one inside the dotfiles repository or a destination
// of it gives nil and a warning (safe for a terminal); an unreadable or
// invalid one (read strictly: an unknown key or version is invalid) gives an
// error, which the command shows as a warning before treating the groups as
// none. The caller checks the names against the package file (a remembered
// group that no longer exists is named and ignored).
func RememberedGroups(s *packages.Service) (groups []string, warning string, err error) {
	home, err := s.Home()
	if err != nil {
		return nil, "", err
	}
	p := filepath.Join(home, GroupsFile)
	for _, q := range []string{home, p} {
		if inside, why := s.InsideDotfiles(q); inside {
			return nil, "remembered groups are not used: " + why, nil
		}
	}
	data, err := readState(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "", nil
	case err != nil:
		return nil, "", fmt.Errorf("the remembered groups %s cannot be read: %s", packages.Safe(p), packages.Safe(err.Error()))
	}
	g, err := parseGroups(data)
	if err != nil {
		return nil, "", fmt.Errorf("the remembered groups %s are not valid: %s", packages.Safe(p), packages.Safe(err.Error()))
	}
	return g, "", nil
}

// groupsKeys is the shape of packages.json: {"version", "groups"} exactly.
func groupsKeys(path []string) (map[string]bool, bool) {
	if len(path) == 0 {
		return keySet("version", "groups"), false
	}
	return nil, false
}

func parseGroups(data []byte) ([]string, error) {
	var doc groupsDoc
	if err := decodeStrict(data, &doc, groupsKeys); err != nil {
		return nil, err
	}
	if doc.Version != groupsVersion {
		return nil, fmt.Errorf("version %d is not %d", doc.Version, groupsVersion)
	}
	if doc.Groups == nil {
		return nil, errors.New(`no "groups"`)
	}
	if err := checkGroups(doc.Groups); err != nil {
		return nil, err
	}
	return doc.Groups, nil
}

func checkGroups(groups []string) error {
	if len(groups) > maxGroups {
		return fmt.Errorf("more than %d groups", maxGroups)
	}
	seen := map[string]bool{}
	for _, g := range groups {
		if !pkgid.ValidName(g) {
			return fmt.Errorf("the group name %s is not valid", packages.Safe(g))
		}
		if seen[g] {
			return fmt.Errorf("the group %s is listed twice", g)
		}
		seen[g] = true
	}
	return nil
}

// writeGroups writes the remembered groups atomically (0600).
func writeGroups(home string, groups []string) error {
	var uniq []string
	seen := map[string]bool{}
	for _, g := range groups {
		if !seen[g] {
			seen[g] = true
			uniq = append(uniq, g)
		}
	}
	if err := checkGroups(uniq); err != nil {
		return err
	}
	if uniq == nil {
		uniq = []string{}
	}
	data, err := json.Marshal(groupsDoc{Version: groupsVersion, Groups: uniq})
	if err != nil {
		return err
	}
	return writeState(filepath.Join(home, GroupsFile), append(data, '\n'))
}
