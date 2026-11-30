package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"time"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
)

// ApprovalsFile holds, per repository package file, what a person reviewed
// (phase 5 plan, section 2): the file hash and the resolved entries.
const ApprovalsFile = "packages-approved.json"

const approvalsVersion = 1

type approvalsDoc struct {
	Version int                       `json:"version"`
	Files   map[string]approvalRecord `json:"files"`
}

type approvalRecord struct {
	SHA256   string          `json:"sha256"`
	Approved string          `json:"approved"`
	Entries  []approvalEntry `json:"entries"`
}

// approvalEntry is the identity of one approved command: the same name,
// action kind, manager, bucket, id and elevation. Anything else (a new
// catalog that maps the name to another id, a run as administrator) asks
// again.
type approvalEntry struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Manager  string `json:"manager"`
	Bucket   string `json:"bucket"`
	ID       string `json:"id"`
	Elevated bool   `json:"elevated"`
}

func entryKey(e plan.Entry, elevated bool) approvalEntry {
	kind := ""
	if e.Action != nil {
		kind = string(e.Action.Kind)
	}
	return approvalEntry{Name: e.Name, Kind: kind, Manager: string(e.Manager), Bucket: e.Bucket, ID: e.ID, Elevated: elevated}
}

// approvalsKeys is the shape of packages-approved.json: exact lower-case
// field names; the "files" object is keyed by path (any key, but no two
// equal ignoring case).
func approvalsKeys(path []string) (map[string]bool, bool) {
	switch {
	case len(path) == 0:
		return keySet("version", "files"), false
	case len(path) == 1 && path[0] == "files":
		return nil, true
	case len(path) == 2 && path[0] == "files":
		return keySet("sha256", "approved", "entries"), false
	case len(path) == 4 && path[0] == "files" && path[2] == "entries" && path[3] == "[]":
		return keySet("name", "kind", "manager", "bucket", "id", "elevated"), false
	}
	return nil, false
}

// parseApprovals reads the document strictly: an unknown key, a key that
// matches a field only ignoring case, keys equal ignoring case, another
// version, a duplicate key or any invalid value makes the whole file
// invalid.
func parseApprovals(data []byte) (approvalsDoc, error) {
	var doc approvalsDoc
	if err := decodeStrict(data, &doc, approvalsKeys); err != nil {
		return approvalsDoc{}, err
	}
	if doc.Version != approvalsVersion {
		return approvalsDoc{}, fmt.Errorf("version %d is not %d", doc.Version, approvalsVersion)
	}
	if doc.Files == nil {
		return approvalsDoc{}, errors.New(`no "files"`)
	}
	for path, rec := range doc.Files {
		if !filepath.IsAbs(path) || packages.Safe(path) != path {
			return approvalsDoc{}, fmt.Errorf("the file name %s is not a plain absolute path", packages.Safe(path))
		}
		if !isHex64(rec.SHA256) {
			return approvalsDoc{}, fmt.Errorf("the hash of %s is not a sha256", packages.Safe(path))
		}
		if _, err := time.Parse(time.RFC3339, rec.Approved); err != nil {
			return approvalsDoc{}, fmt.Errorf("the time of %s is not RFC 3339", packages.Safe(path))
		}
		if rec.Entries == nil {
			return approvalsDoc{}, fmt.Errorf("%s has no entries list", packages.Safe(path))
		}
		for _, e := range rec.Entries {
			if err := checkApprovalEntry(e); err != nil {
				return approvalsDoc{}, fmt.Errorf("%s: %w", packages.Safe(path), err)
			}
		}
	}
	return doc, nil
}

func checkApprovalEntry(e approvalEntry) error {
	m := pkgid.Manager(e.Manager)
	switch {
	case !pkgid.ValidName(e.Name):
		return fmt.Errorf("an entry name %s is not valid", packages.Safe(e.Name))
	case e.Kind != string(plan.ActionCommand):
		return fmt.Errorf("entry %s has the kind %s, which this envmgr does not know", e.Name, packages.Safe(e.Kind))
	case !pkgid.Known(m):
		return fmt.Errorf("entry %s names the manager %s", e.Name, packages.Safe(e.Manager))
	}
	if err := pkgid.CheckID(m, e.ID); err != nil {
		return fmt.Errorf("entry %s: %v", e.Name, err)
	}
	if m == pkgid.Scoop {
		if err := pkgid.CheckBucket(e.Bucket); err != nil {
			return fmt.Errorf("entry %s: %v", e.Name, err)
		}
	} else if e.Bucket != "" {
		return fmt.Errorf("entry %s has a bucket but is not scoop", e.Name)
	}
	return nil
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// approvalStore is the approvals file of one envmgr home, as one run may use
// it.
type approvalStore struct {
	path string
	// why is set when no approval may be read or written here (the file is
	// invalid, or lies inside the dotfiles repository); safe for a terminal.
	why string
	doc approvalsDoc
}

// openApprovals reads <home>/packages-approved.json for s. There are no
// approvals (why says so) when the home or the file is inside the dotfiles
// repository or one of its destinations (the repository could approve
// itself), or when the file cannot be read or is invalid. A missing file is
// an empty store.
func openApprovals(s *packages.Service, home string) approvalStore {
	st := approvalStore{path: filepath.Join(home, ApprovalsFile), doc: approvalsDoc{Version: approvalsVersion, Files: map[string]approvalRecord{}}}
	for _, p := range []string{home, st.path} {
		if inside, why := s.InsideDotfiles(p); inside {
			st.why = "approvals are not used: " + why
			return st
		}
	}
	data, err := readState(st.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return st
	case err != nil:
		st.why = "approvals are not used: " + packages.Safe(err.Error())
		return st
	}
	doc, err := parseApprovals(data)
	if err != nil {
		st.why = fmt.Sprintf("approvals are not used: %s is not valid (%s)", packages.Safe(st.path), packages.Safe(err.Error()))
		return st
	}
	st.doc = doc
	return st
}

// approved reports whether the record of path with hash holds key.
func (st approvalStore) approved(path, hash string, key approvalEntry) bool {
	if st.why != "" || path == "" || hash == "" {
		return false
	}
	rec, ok := st.doc.Files[path]
	if !ok || rec.SHA256 != hash {
		return false
	}
	for _, e := range rec.Entries {
		if e == key {
			return true
		}
	}
	return false
}

// record adds keys to the record of path: the same hash adds to it, another
// hash replaces it. It writes the file atomically.
func (st approvalStore) record(path, hash string, keys []approvalEntry, now time.Time) error {
	if st.why != "" {
		return errors.New(st.why)
	}
	rec, ok := st.doc.Files[path]
	if !ok || rec.SHA256 != hash {
		rec = approvalRecord{SHA256: hash, Entries: []approvalEntry{}}
	}
	for _, k := range keys {
		dup := false
		for _, e := range rec.Entries {
			if e == k {
				dup = true
				break
			}
		}
		if !dup {
			rec.Entries = append(rec.Entries, k)
		}
	}
	sort.Slice(rec.Entries, func(i, j int) bool { return lessEntry(rec.Entries[i], rec.Entries[j]) })
	rec.Approved = now.UTC().Format(time.RFC3339)
	files := make(map[string]approvalRecord, len(st.doc.Files)+1)
	for k, v := range st.doc.Files {
		files[k] = v
	}
	files[path] = rec
	data, err := json.MarshalIndent(approvalsDoc{Version: approvalsVersion, Files: files}, "", " ")
	if err != nil {
		return err
	}
	return writeState(st.path, append(data, '\n'))
}

func lessEntry(a, b approvalEntry) bool {
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	if a.Manager != b.Manager {
		return a.Manager < b.Manager
	}
	if a.ID != b.ID {
		return a.ID < b.ID
	}
	if a.Bucket != b.Bucket {
		return a.Bucket < b.Bucket
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return !a.Elevated && b.Elevated
}
