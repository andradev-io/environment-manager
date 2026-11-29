package dotfiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Store keeps envmgr's dotfiles state inside the envmgr home directory.
type Store struct{ Dir string }

// Config is the registered dotfiles repository.
type Config struct {
	Dir    string `json:"dir"`
	Source string `json:"source,omitempty"` // where it was cloned from
}

// AppliedLink records one destination envmgr created. Records written before
// Others, Real and Intent existed load unchanged (those fields stay empty).
type AppliedLink struct {
	Src    string   `json:"src"`
	Dest   string   `json:"dest"`
	Mode   string   `json:"mode"`                    // "symlink" or "copy"
	Backup string   `json:"backup,omitempty"`        // the original, put back by unlink: the oldest backup
	Others []string `json:"newer_backups,omitempty"` // later backups of things found in the way; never restored by envmgr
	Real   string   `json:"real,omitempty"`          // where dest really was when linked (parents resolved)
	Sum    string   `json:"sum,omitempty"`           // copies: fingerprint of what envmgr copied
	Intent *Intent  `json:"intent,omitempty"`        // a link that started and was not confirmed
}

// Intent is saved before envmgr moves or writes anything for an entry and
// cleared once the entry is in place, so an interrupted run leaves a record
// of what it was doing (and where the original went).
type Intent struct {
	Src    string `json:"src"`
	Mode   string `json:"mode"`
	Backup string `json:"backup,omitempty"` // where dest is being moved
	Tmp    string `json:"tmp,omitempty"`    // a copy is written here first
	Real   string `json:"real,omitempty"`
	Sum    string `json:"sum,omitempty"` // fingerprint of the finished temp copy, saved before it is renamed into place
}

// Applied is everything envmgr created; unlink touches nothing else.
type Applied struct {
	Links []AppliedLink `json:"links"`
}

func (s Store) configPath() string  { return filepath.Join(s.Dir, "dotfiles.json") }
func (s Store) appliedPath() string { return filepath.Join(s.Dir, "dotfiles-applied.json") }

// LoadConfig returns the registered repository; ok is false when none is.
func (s Store) LoadConfig() (c Config, ok bool, err error) {
	err = readJSON(s.configPath(), &c)
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, false, nil
	}
	return c, err == nil && c.Dir != "", err
}

// SaveConfig registers the repository.
func (s Store) SaveConfig(c Config) error { return writeJSON(s.configPath(), c) }

// LoadApplied returns the applied record (empty when there is none).
func (s Store) LoadApplied() (Applied, error) {
	var a Applied
	err := readJSON(s.appliedPath(), &a)
	if errors.Is(err, os.ErrNotExist) {
		return Applied{}, nil
	}
	return a, err
}

// SaveApplied replaces the applied record.
func (s Store) SaveApplied(a Applied) error { return writeJSON(s.appliedPath(), a) }

func (a *Applied) find(dest string) int {
	for i, l := range a.Links {
		if samePath(l.Dest, dest) {
			return i
		}
	}
	return -1
}

func (a *Applied) get(dest string) (AppliedLink, bool) {
	if i := a.find(dest); i >= 0 {
		return a.Links[i], true
	}
	return AppliedLink{}, false
}

// put stores l as it is, replacing any record for the same destination.
func (a *Applied) put(l AppliedLink) {
	if i := a.find(l.Dest); i >= 0 {
		a.Links[i] = l
		return
	}
	a.Links = append(a.Links, l)
}

// set stores l, keeping the backups of the record it replaces (mergeRecord).
func (a *Applied) set(l AppliedLink) {
	if old, ok := a.get(l.Dest); ok {
		l = mergeRecord(old, l)
	}
	a.put(l)
}

// mergeRecord is l replacing old without losing a backup: an empty backup
// keeps the old one; when both exist the older stays the restore target and
// the newer is listed in Others.
func mergeRecord(old, l AppliedLink) AppliedLink {
	switch {
	case l.Backup == "":
		l.Backup = old.Backup
		l.Others = appendNew(old.Others, l.Others...)
	case old.Backup == "" || samePath(old.Backup, l.Backup):
		l.Others = appendNew(old.Others, l.Others...)
	default:
		l.Others = appendNew(old.Others, append([]string{l.Backup}, l.Others...)...)
		l.Backup = old.Backup
	}
	if l.Real == "" {
		l.Real = old.Real
	}
	return l
}

func appendNew(list []string, more ...string) []string {
	out := append([]string(nil), list...)
	for _, m := range more {
		dup := false
		for _, o := range out {
			dup = dup || samePath(o, m)
		}
		if !dup && m != "" {
			out = append(out, m)
		}
	}
	return out
}

func (a *Applied) drop(dest string) {
	if i := a.find(dest); i >= 0 {
		a.Links = append(a.Links[:i], a.Links[i+1:]...)
	}
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
