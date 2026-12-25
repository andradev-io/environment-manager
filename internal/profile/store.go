// Package profile stores named profiles on disk. A profile holds environment
// variables, hosts entries, or both; each part is applied separately (see
// .claude/docs/profiles.md).
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"syscall"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
)

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	varRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	ErrNotFound = errors.New("profile not found")
)

// Profile is a named set of environment variables and hosts entries. Either
// part may be empty. Hosts is omitted from the JSON when empty, so files
// written before hosts existed load unchanged.
type Profile struct {
	Name  string            `json:"name"`
	Vars  map[string]string `json:"vars"`
	Hosts []HostEntry       `json:"hosts,omitempty"`
	// Source, when set, makes the profile pull variables from a config server
	// at activation time; Vars then holds local overrides only. The API key is
	// never stored here (see internal/configsrc).
	Source *Source `json:"source,omitempty"`
	// SourceFromParent marks a Source a parent set (config.attach). Such a source
	// uses only a key the person saved for exactly its server, app and env (the
	// login record of configsrc), only in a profile the person accepted (not
	// RemoteWritten; internal/resolve; never $ENVMGR_CONFIG_API_KEY, never a
	// server-wide key), and a parent may replace
	// it in one step; a source the person set (profile add --from-config, the
	// wizard) a parent cannot replace in one step (an accident guard). A local
	// SetSource that writes clears it; SetSource refuses to write over it while
	// the profile is RemoteWritten (ParentValuesError). Omitted when false.
	// The mark rule lives in source_mark.go.
	SourceFromParent bool `json:"sourceFromParent,omitempty"`
	// Secrets maps variable names to references resolved at activation time.
	// A name is in Vars or in Secrets, never both.
	Secrets map[string]SecretRef `json:"secrets,omitempty"`
	// RemoteWritten marks a profile written from another machine: by a
	// parent on this child (put, set, unset), or copied from a child by
	// `parent pull`. Its values were chosen there, so Save refuses it with
	// secret references (see RemoteWrittenError); SetSecretAccepted adds one
	// on purpose and clears the mark. Local edits keep it. Omitted when false,
	// so files without it are written exactly as before.
	RemoteWritten bool `json:"remoteWritten,omitempty"`

	// resolved marks a copy made by Resolved (it holds secret values); Save
	// refuses it.
	resolved bool
	// rev is the Revision of the stored profile a resolved copy was made
	// from (see WithRevision).
	rev string
}

// SourceConfigServer is the only Source.Type.
const SourceConfigServer = "config-server"

// Source says where a profile's remote variables come from.
type Source struct {
	Type   string `json:"type"`
	Server string `json:"server"`
	App    string `json:"app"`
	Env    string `json:"env"`
}

// Validate checks the source (HTTPS-only server URL, app/env names).
func (s Source) Validate() error {
	if s.Type != SourceConfigServer {
		return fmt.Errorf("unknown source type %q", s.Type)
	}
	norm, err := configsrc.NormalizeServer(s.Server)
	if err != nil {
		return err
	}
	if norm != s.Server {
		return fmt.Errorf("source server %q is not in normalized form %q", s.Server, norm)
	}
	if !configsrc.ValidSegment(s.App) || !configsrc.ValidSegment(s.Env) {
		return fmt.Errorf("invalid source target %q/%q", s.App, s.Env)
	}
	return nil
}

// ValidName reports whether s is a valid profile name (safe as a file name).
func ValidName(s string) bool { return nameRe.MatchString(s) }

// ValidVar reports whether s is a valid environment variable name (safe to embed in shell code).
func ValidVar(s string) bool { return varRe.MatchString(s) }

// Validate checks the profile name, every variable name, every secret
// reference and every hosts entry.
func (p Profile) Validate() error {
	if !ValidName(p.Name) {
		return fmt.Errorf("invalid profile name %q", p.Name)
	}
	for k := range p.Vars {
		if !ValidVar(k) {
			return fmt.Errorf("invalid variable name %q", k)
		}
	}
	if err := p.validateSecrets(); err != nil {
		return fmt.Errorf("profile %q: %w", p.Name, err)
	}
	if _, err := NormalizeHosts(p.Hosts); err != nil {
		return fmt.Errorf("profile %q: %w", p.Name, err)
	}
	if p.Source != nil {
		if err := p.Source.Validate(); err != nil {
			return fmt.Errorf("profile %q: %w", p.Name, err)
		}
	}
	if p.SourceFromParent && p.Source == nil {
		return fmt.Errorf("profile %q: marked as set by a parent but has no config-server source", p.Name)
	}
	return nil
}

// Store keeps one JSON file per profile under Dir/profiles.
type Store struct{ Dir string }

// DefaultDir returns $ENVMGR_HOME, or <user config dir>/envmgr.
func DefaultDir() (string, error) {
	if d := os.Getenv("ENVMGR_HOME"); d != "" {
		return d, nil
	}
	c, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(c, "envmgr"), nil
}

// NewStore opens the store at DefaultDir.
func NewStore() (*Store, error) {
	d, err := DefaultDir()
	if err != nil {
		return nil, err
	}
	return &Store{Dir: d}, nil
}

func (s *Store) path(name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("invalid profile name %q", name)
	}
	return filepath.Join(s.Dir, "profiles", name+".json"), nil
}

// Get loads a profile; returns ErrNotFound when missing. Reading takes no
// lock: Save replaces the file atomically. On Windows the file is open
// without FILE_SHARE_DELETE while it is read, which makes a concurrent Save's
// rename fail for a moment; Save retries it (see Locked.replace).
func (s *Store) Get(name string) (Profile, error) {
	p, err := s.path(name)
	if err != nil {
		return Profile{}, err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return Profile{}, ErrNotFound
	}
	if err != nil {
		return Profile{}, err
	}
	var pr Profile
	if err := json.Unmarshal(b, &pr); err != nil {
		return Profile{}, fmt.Errorf("profile %q: %w", name, err)
	}
	vars, err := withoutSecretsMarker(name, pr.Vars, pr.HasSecrets())
	if err != nil {
		return Profile{}, err
	}
	pr.Vars = vars
	pr.Name = name
	if err := pr.Validate(); err != nil {
		return pr, err
	}
	// Canonical form (Validate already checked it cannot fail).
	pr.Hosts, _ = NormalizeHosts(pr.Hosts)
	return pr, nil
}

// Save validates and writes a profile (file mode 0600: profiles may hold
// secrets). A profile made by Resolved is refused.
func (s *Store) Save(pr Profile) error {
	return s.WithLock(func(l Locked) error { return l.Save(pr) })
}

// List returns profile names, sorted.
func (s *Store) List() ([]string, error) {
	ents, err := os.ReadDir(filepath.Join(s.Dir, "profiles"))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, e := range ents {
		n := e.Name()
		if filepath.Ext(n) == ".json" && ValidName(n[:len(n)-5]) {
			out = append(out, n[:len(n)-5])
		}
	}
	sort.Strings(out)
	return out, nil
}

// Delete removes a profile.
func (s *Store) Delete(name string) error {
	return s.WithLock(func(l Locked) error { return l.Delete(name) })
}

// SetVar sets one literal variable, creating the profile if needed. A secret
// reference of the same name in any case is removed (see SameVariable);
// literals differing only by case are kept.
func (s *Store) SetVar(name, key, value string) error {
	return s.WithLock(func(l Locked) error { return l.SetVar(name, key, value) })
}

// SetSecret points one variable at a secret reference, creating the profile
// if needed. Literals and references of the same name in any case are removed.
// A profile written from another machine is refused with a
// *RemoteWrittenError (errors.Is ErrRemoteWritten); see SetSecretAccepted.
func (s *Store) SetSecret(name, key string, ref SecretRef) error {
	return s.WithLock(func(l Locked) error { return l.SetSecret(name, key, ref) })
}

// SetSecretAccepted is SetSecret for a profile whose values the user has
// reviewed and accepted: it also adds the reference to a profile written from
// another machine, and clears that mark (the profile is local from then on; a
// parent is refused on it anyway because it has references).
func (s *Store) SetSecretAccepted(name, key string, ref SecretRef) error {
	return s.WithLock(func(l Locked) error { return l.SetSecretAccepted(name, key, ref) })
}

// UnsetVar removes one variable, literal or reference, from a profile.
func (s *Store) UnsetVar(name, key string) error {
	return s.WithLock(func(l Locked) error { return l.UnsetVar(name, key) })
}

// SetHost maps hostnames to ip in a profile's hosts entries, creating the
// profile if needed (see Profile.AddHost).
func (s *Store) SetHost(name, ip string, hostnames ...string) error {
	return s.SetHostEntry(name, HostEntry{IP: ip, Names: hostnames})
}

// SetHostEntry is SetHost with an optional comment (an empty comment keeps
// the entry's existing one).
func (s *Store) SetHostEntry(name string, e HostEntry) error {
	return s.WithLock(func(l Locked) error { return l.SetHostEntry(name, e) })
}

// UnsetHost removes hostname from a profile's hosts entries (ErrHostNotFound
// when the profile does not map it).
func (s *Store) UnsetHost(name, hostname string) error {
	return s.WithLock(func(l Locked) error { return l.UnsetHost(name, hostname) })
}

// Get is Store.Get.
func (l Locked) Get(name string) (Profile, error) { return l.s.Get(name) }

// Save is Store.Save without taking the lock.
func (l Locked) Save(pr Profile) error {
	if pr.resolved {
		return ErrResolvedSave
	}
	if pr.RemoteWritten && pr.HasSecrets() {
		return &RemoteWrittenError{Profile: pr.Name}
	}
	if err := pr.Validate(); err != nil {
		return err
	}
	p, _ := l.s.path(pr.Name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	hs, err := NormalizeHosts(pr.Hosts)
	if err != nil {
		return err
	}
	onDisk := pr
	onDisk.Hosts = hs
	onDisk.Vars = withSecretsMarker(pr)
	b, err := json.MarshalIndent(onDisk, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := l.replace(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

const (
	renameRetries = 20
	renamePause   = 25 * time.Millisecond
)

// replace renames tmp over path while this holder owns the lock. On Windows
// a reader holding path open (Get from a prompt hook or an agent; Go opens
// files without FILE_SHARE_DELETE) makes the rename fail for a moment, so it
// is retried briefly, re-checking the lock before every attempt.
func (l Locked) replace(tmp, path string) error {
	for i := 0; ; i++ {
		if err := l.owns(); err != nil {
			return err
		}
		err := os.Rename(tmp, path)
		if err == nil || i >= renameRetries || !transientRenameError(err) {
			return err
		}
		time.Sleep(renamePause)
	}
}

// errSharingViolation is Windows' ERROR_SHARING_VIOLATION.
const errSharingViolation = syscall.Errno(32)

func transientRenameError(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	var errno syscall.Errno
	return errors.Is(err, os.ErrPermission) || (errors.As(err, &errno) && errno == errSharingViolation)
}

// Delete is Store.Delete without taking the lock.
func (l Locked) Delete(name string) error {
	p, err := l.s.path(name)
	if err != nil {
		return err
	}
	if err := l.owns(); err != nil {
		return err
	}
	err = os.Remove(p)
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return err
}

// getOrNew loads a profile, or returns an empty one when it does not exist.
func (l Locked) getOrNew(name string) (Profile, error) {
	pr, err := l.Get(name)
	if errors.Is(err, ErrNotFound) {
		return Profile{Name: name, Vars: map[string]string{}}, nil
	}
	return pr, err
}

// SetVar is Store.SetVar without taking the lock. It keeps the profile's
// RemoteWritten mark: other values chosen elsewhere may remain.
func (l Locked) SetVar(name, key, value string) error {
	return l.setVar(name, key, value, false)
}

// SetVarFromRemote is SetVar for a parent's job: it also marks the profile
// (created or not) as RemoteWritten.
func (l Locked) SetVarFromRemote(name, key, value string) error {
	return l.setVar(name, key, value, true)
}

func (l Locked) setVar(name, key, value string, remote bool) error {
	if !ValidVar(key) {
		return fmt.Errorf("invalid variable name %q", key)
	}
	pr, err := l.getOrNew(name)
	if err != nil {
		return err
	}
	_, refs := pr.SameVariable(key)
	for _, k := range refs {
		delete(pr.Secrets, k)
	}
	pr.Vars[key] = value
	pr.RemoteWritten = pr.RemoteWritten || remote
	return l.Save(pr)
}

// SetSecret is Store.SetSecret without taking the lock.
func (l Locked) SetSecret(name, key string, ref SecretRef) error {
	return l.setSecret(name, key, ref, false)
}

// SetSecretAccepted is Store.SetSecretAccepted without taking the lock.
func (l Locked) SetSecretAccepted(name, key string, ref SecretRef) error {
	return l.setSecret(name, key, ref, true)
}

func (l Locked) setSecret(name, key string, ref SecretRef, accepted bool) error {
	if !ValidVar(key) {
		return fmt.Errorf("invalid variable name %q", key)
	}
	if err := ref.Validate(); err != nil {
		return err
	}
	pr, err := l.getOrNew(name)
	if err != nil {
		return err
	}
	if pr.RemoteWritten && !accepted {
		return &RemoteWrittenError{Profile: pr.Name}
	}
	pr.RemoteWritten = false
	literals, refs := pr.SameVariable(key)
	for _, k := range literals {
		delete(pr.Vars, k)
	}
	for _, k := range refs {
		delete(pr.Secrets, k)
	}
	if pr.Secrets == nil {
		pr.Secrets = map[string]SecretRef{}
	}
	pr.Secrets[key] = ref
	return l.Save(pr)
}

// UnsetVar is Store.UnsetVar without taking the lock. It keeps the
// profile's RemoteWritten mark.
func (l Locked) UnsetVar(name, key string) error {
	return l.unsetVar(name, key, false)
}

// UnsetVarFromRemote is UnsetVar for a parent's job: it also marks the
// profile as RemoteWritten.
func (l Locked) UnsetVarFromRemote(name, key string) error {
	return l.unsetVar(name, key, true)
}

func (l Locked) unsetVar(name, key string, remote bool) error {
	pr, err := l.Get(name)
	if err != nil {
		return err
	}
	delete(pr.Vars, key)
	delete(pr.Secrets, key)
	pr.RemoteWritten = pr.RemoteWritten || remote
	return l.Save(pr)
}

// SetHostEntry is Store.SetHostEntry without taking the lock.
func (l Locked) SetHostEntry(name string, e HostEntry) error {
	if !ValidName(name) {
		return fmt.Errorf("invalid profile name %q", name)
	}
	pr, err := l.getOrNew(name)
	if err != nil {
		return err
	}
	if _, err := pr.AddHost(e.IP, e.Names, e.Comment); err != nil {
		return err
	}
	return l.Save(pr)
}

// UnsetHost is Store.UnsetHost without taking the lock.
func (l Locked) UnsetHost(name, hostname string) error {
	pr, err := l.Get(name)
	if err != nil {
		return err
	}
	if err := pr.RemoveHostname(hostname); err != nil {
		return err
	}
	return l.Save(pr)
}
