package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

const (
	agentsFile  = "agents.json"
	invitesFile = "invites.json"
	seenFile    = "agents-seen.json" // written only by the running hub
	lockFile    = "state.lock"

	lockStaleAfter = 30 * time.Second
	lockWait       = 10 * time.Second
)

var (
	// ErrUnauthorized is any failed enrollment or agent authentication. It
	// deliberately carries no detail (unknown, used, expired: all the same).
	ErrUnauthorized = errors.New("unauthorized")
	// ErrNameTaken means the agent name is already enrolled.
	ErrNameTaken = errors.New("agent name already in use")
	// ErrAgentNotFound is returned for an unknown agent name.
	ErrAgentNotFound = errors.New("agent not found")
	// ErrInviteNotFound is returned for an unknown pending invite name.
	ErrInviteNotFound = errors.New("invite not found")
)

// Invite is a pending, single-use enrollment secret. Only its hash is stored.
type Invite struct {
	Name       string    `json:"name"`
	NameFixed  bool      `json:"nameFixed"` // parent chose the name; the child cannot change it
	SecretHash string    `json:"secretHash"`
	Role       Role      `json:"role"`
	Caps       []string  `json:"caps,omitempty"` // extra grants, e.g. CapHosts
	CreatedAt  time.Time `json:"createdAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// AgentRecord is an enrolled child. Only the hash of its credential is stored.
type AgentRecord struct {
	Name           string    `json:"name"`
	CredentialHash string    `json:"credentialHash"`
	Role           Role      `json:"role"`
	Caps           []string  `json:"caps,omitempty"` // copied from the invite; change = revoke + re-invite
	EnrolledAt     time.Time `json:"enrolledAt"`
}

// HubState is the hub's on-disk state under dir (agents.json, invites.json,
// 0600, atomic writes). Every call re-reads the files and every change is made
// under a cross-process lock file, so the `envmgr parent` CLI and a running
// hub see each other's changes immediately.
type HubState struct {
	dir string
	now func() time.Time
}

// NewHubState returns the state stored in dir.
func NewHubState(dir string) *HubState { return &HubState{dir: dir, now: time.Now} }

// Dir returns the state directory.
func (h *HubState) Dir() string { return h.dir }

func (h *HubState) withLock(fn func() error) error {
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return err
	}
	p := filepath.Join(h.dir, lockFile)
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			f.Close()
			break
		}
		// Windows answers "access denied", not "exists", while the previous
		// holder's lock file is still being deleted.
		busy := isWindows() && errors.Is(err, os.ErrPermission)
		if !busy && !errors.Is(err, os.ErrExist) {
			return err
		}
		if st, serr := os.Stat(p); serr == nil && time.Since(st.ModTime()) > lockStaleAfter {
			_ = os.Remove(p) // holder died
			continue
		}
		if time.Now().After(deadline) {
			if busy {
				return err
			}
			return fmt.Errorf("hub state is locked (%s); remove it if no envmgr parent command is running", p)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer os.Remove(p)
	return fn()
}

const (
	// stateReadTries bounds the retries of one state file read; with
	// stateReadPause between them, a read gives up after about half a second.
	stateReadTries = 50
	stateReadPause = 10 * time.Millisecond
)

// readStateFile reads a file that writeFileAtomic replaces. Windows gets in
// the way of a reader at the instant of the rename (MoveFileEx), in two ways,
// and both are retried for a moment:
//
//   - it refuses to open the file (access denied);
//   - it answers that the file does not exist, although the old content was
//     there before the rename and the new one is there after it. Taken as
//     final, that reads as an empty state: no agents, so the hub would answer
//     a healthy child 401, which the child takes as a revocation. This
//     happens only during a replace, so "does not exist" is retried while one
//     of writeFileAtomic's temp files of path is next to it (replaceUnderway).
//
// A file that is really missing stays cheap: with no temp file next to it,
// one more read at once (the rename may have finished between the failed read
// and the look for its temp file) settles it, with no pause. A temp file older
// than lockStaleAfter was left by a writer that died and is not waited for.
func readStateFile(path string) ([]byte, error) {
	return readStateFileWith(path, os.ReadFile, time.Sleep)
}

// readStateFileWith is readStateFile with its read and its pause supplied, so
// tests can replay the instants of a replace.
func readStateFileWith(path string, read func(string) ([]byte, error), sleep func(time.Duration)) ([]byte, error) {
	missing := false // the previous read found neither the file nor a replace under way
	for i := 0; ; i++ {
		b, err := read(path)
		if err == nil || i >= stateReadTries {
			return b, err
		}
		if errors.Is(err, os.ErrNotExist) && !replaceUnderway(path) {
			if missing {
				return b, err
			}
			missing = true
			continue
		}
		missing = false
		sleep(stateReadPause)
	}
}

// replaceUnderway reports whether writeFileAtomic may be replacing path right
// now: one of its temp files of path (same directory, named path's base name,
// a dot, a random part and tempSuffix), changed less than lockStaleAfter ago,
// is there. State files are written under the state lock, whose holder counts
// as dead after lockStaleAfter, so an older temp file is a dead writer's.
func replaceUnderway(path string) bool {
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		return false
	}
	prefix := filepath.Base(path) + "."
	for _, e := range entries {
		name := e.Name()
		if len(name) <= len(prefix)+len(tempSuffix) || !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, tempSuffix) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // renamed into place meanwhile
		}
		if time.Since(info.ModTime()) < lockStaleAfter {
			return true
		}
	}
	return false
}

func readJSONList[T any](path string) ([]T, error) {
	b, err := readStateFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []T{}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []T
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if out == nil {
		out = []T{}
	}
	return out, nil
}

func writeJSONFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b)
}

func (h *HubState) readAgents() ([]AgentRecord, error) {
	return readJSONList[AgentRecord](filepath.Join(h.dir, agentsFile))
}

func (h *HubState) readInvites() ([]Invite, error) {
	return readJSONList[Invite](filepath.Join(h.dir, invitesFile))
}

func (h *HubState) writeAgents(list []AgentRecord) error {
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return writeJSONFile(filepath.Join(h.dir, agentsFile), list)
}

func (h *HubState) writeInvites(list []Invite) error {
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return writeJSONFile(filepath.Join(h.dir, invitesFile), list)
}

func (h *HubState) pending(list []Invite) []Invite {
	now := h.now()
	out := make([]Invite, 0, len(list))
	for _, inv := range list {
		if now.Before(inv.ExpiresAt) {
			out = append(out, inv)
		}
	}
	return out
}

// Agents returns the enrolled agents, sorted by name.
func (h *HubState) Agents() ([]AgentRecord, error) {
	list, err := h.readAgents()
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, err
}

// Agent returns one enrolled agent.
func (h *HubState) Agent(name string) (AgentRecord, error) {
	list, err := h.readAgents()
	if err != nil {
		return AgentRecord{}, err
	}
	for _, a := range list {
		if a.Name == name {
			return a, nil
		}
	}
	return AgentRecord{}, fmt.Errorf("%w: %q", ErrAgentNotFound, name)
}

// Invites returns the pending (unexpired) invites, sorted by name.
func (h *HubState) Invites() ([]Invite, error) {
	list, err := h.readInvites()
	if err != nil {
		return nil, err
	}
	return h.pending(list), nil
}

// CreateInvite stores a new single-use invite and returns its secret (shown
// once, never stored). An empty name gets a generated one the child may
// replace with its own proposal. caps are extra grants (only CapHosts exists).
func (h *HubState) CreateInvite(name string, role Role, ttl time.Duration, caps ...string) (string, Invite, error) {
	if ttl <= 0 {
		return "", Invite{}, errors.New("invite expiry must be positive")
	}
	if !role.Valid() {
		return "", Invite{}, fmt.Errorf("invalid role %q", role)
	}
	if !ValidCaps(caps) {
		return "", Invite{}, fmt.Errorf("invalid capabilities %q", caps)
	}
	fixed := name != ""
	if !fixed {
		name = "agent-" + randomID(3)
	}
	if !profile.ValidName(name) {
		return "", Invite{}, fmt.Errorf("invalid agent name %q", name)
	}
	secret, err := generateSecret()
	if err != nil {
		return "", Invite{}, err
	}
	now := h.now().UTC()
	inv := Invite{Name: name, NameFixed: fixed, SecretHash: HashSecret(secret), Role: role, Caps: caps, CreatedAt: now, ExpiresAt: now.Add(ttl)}
	err = h.withLock(func() error {
		agents, err := h.readAgents()
		if err != nil {
			return err
		}
		for _, a := range agents {
			if a.Name == name {
				return fmt.Errorf("%w: %q (revoke it first)", ErrNameTaken, name)
			}
		}
		invites, err := h.readInvites()
		if err != nil {
			return err
		}
		invites = h.pending(invites)
		for _, i := range invites {
			if i.Name == name {
				return fmt.Errorf("a pending invite named %q already exists (cancel it first)", name)
			}
		}
		return h.writeInvites(append(invites, inv))
	})
	if err != nil {
		return "", Invite{}, err
	}
	return secret, inv, nil
}

// CancelInvite removes a pending invite.
func (h *HubState) CancelInvite(name string) error {
	return h.withLock(func() error {
		invites, err := h.readInvites()
		if err != nil {
			return err
		}
		invites = h.pending(invites)
		out := invites[:0]
		found := false
		for _, i := range invites {
			if i.Name == name {
				found = true
				continue
			}
			out = append(out, i)
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrInviteNotFound, name)
		}
		return h.writeInvites(out)
	})
}

// ErrCleanupIncomplete marks a revoke or a grant removal that took effect
// (agents.json was rewritten, and the hub enforces it from then on) but could
// not remove all of the records that go with it: the machine's tags or its
// stored inventory. The change stands: callers report it as made, with a
// warning, not as a failure.
var ErrCleanupIncomplete = errors.New("the machine's tags or stored inventory could not all be removed")

// Revoke removes an enrolled agent; its credential stops working on its next
// request. Its tags and stored inventory go with it, so a machine enrolled
// later under the same name starts clean. agents.json is written first: a
// failure to clean the other records never keeps a revoked credential
// working; it is reported wrapped in ErrCleanupIncomplete.
func (h *HubState) Revoke(name string) error {
	return h.withLock(func() error {
		agents, err := h.readAgents()
		if err != nil {
			return err
		}
		out := agents[:0]
		found := false
		for _, a := range agents {
			if a.Name == name {
				found = true
				continue
			}
			out = append(out, a)
		}
		if !found {
			return fmt.Errorf("%w: %q", ErrAgentNotFound, name)
		}
		if err := h.writeAgents(out); err != nil {
			return err
		}
		if err := h.dropMachineRecordsLocked(name); err != nil {
			return fmt.Errorf("agent %q was revoked, but %w: %w", name, ErrCleanupIncomplete, err)
		}
		return nil
	})
}

// dropMachineRecordsLocked removes name's entries from tags.json and
// inventory.json, rewriting a file only when it held one. agents-seen.json is
// left alone: only the running hub writes it (it forgets the name when a
// machine enrolls under it), and Status ignores a last-seen time older than
// the enrollment. The caller holds the state lock.
func (h *HubState) dropMachineRecordsLocked(name string) error {
	return errors.Join(h.dropTagsLocked(name), h.dropInventoryLocked(name))
}

func (h *HubState) dropTagsLocked(name string) error {
	all, err := h.readTags()
	if err != nil {
		return err
	}
	if _, ok := all[name]; !ok {
		return nil
	}
	delete(all, name)
	return writeJSONFile(filepath.Join(h.dir, tagsFile), all)
}

func (h *HubState) dropInventoryLocked(name string) error {
	all, err := h.readInventory()
	if err != nil {
		return err
	}
	if _, ok := all[name]; !ok {
		return nil
	}
	delete(all, name)
	return writeJSONFile(filepath.Join(h.dir, inventoryFile), all)
}

// enrolledNames returns the names in agents.json.
func (h *HubState) enrolledNames() (map[string]bool, error) {
	agents, err := h.readAgents()
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(agents))
	for _, a := range agents {
		names[a.Name] = true
	}
	return names, nil
}

// ErrCapNotGranted means the agent record does not hold the requested cap.
var ErrCapNotGranted = errors.New("cap not granted")

// RemoveAgentCap removes one capability grant from an enrolled agent, under
// the hub state lock, writing agents.json atomically. It returns
// ErrAgentNotFound for an unknown agent and ErrCapNotGranted when the agent
// does not hold the cap. The hub enforces the removal from then on: every
// agent request and every relay re-reads agents.json, so the hub refuses the
// capability's jobs (ErrAgentNoHosts, ErrAgentNoInventory, ErrAgentNoDotfiles)
// and inventory uploads (403) at once, and removing the inventory grant also
// removes the stored inventory. When that last step fails, the grant is
// removed all the same and the error wraps ErrCleanupIncomplete. For an
// invite grant (hosts, inventory) the child is not told: it keeps the grant
// recorded in its binding (parent.json) and keeps offering it until it is
// revoked and joins again. Removing the dotfiles mirror (a LocalCaps entry)
// does reach the child: its next ping lists the caps without dotfiles, and
// its reconcile (reconcileAllowances) deletes the person's local allowance
// recorded before that ping, which only `envmgr agent allow dotfiles` on the
// machine records again.
func (h *HubState) RemoveAgentCap(name, capName string) error {
	return h.withLock(func() error {
		agents, err := h.readAgents()
		if err != nil {
			return err
		}
		for i, a := range agents {
			if a.Name != name {
				continue
			}
			if !HasCap(a.Caps, capName) {
				return fmt.Errorf("%w: agent %q does not hold cap %q", ErrCapNotGranted, name, capName)
			}
			out := make([]string, 0, len(a.Caps))
			for _, c := range a.Caps {
				if c != capName {
					out = append(out, c)
				}
			}
			agents[i].Caps = out
			if err := h.writeAgents(agents); err != nil {
				return err
			}
			if capName == CapInventory {
				// The admin stopped the collection: the last report goes
				// too, rather than being shown as current forever.
				if err := h.dropInventoryLocked(name); err != nil {
					return fmt.Errorf("the %s grant of %q was removed, but %w: %w", capName, name, ErrCleanupIncomplete, err)
				}
			}
			if capName == CapHosts {
				// The entries of the machine's hosts block were reported
				// under that grant: they leave the stored inventory with it.
				// Best effort: LoadInventory never shows them without the
				// grant, and an unreadable inventory file shows nothing.
				_ = h.dropInventoryHostsGroupsLocked(name)
			}
			return nil
		}
		return fmt.Errorf("%w: %q", ErrAgentNotFound, name)
	})
}

// errNotLocalCap refuses SetLocalCap for a capability that is not one of
// LocalCaps: invite grants are never changed that way.
var errNotLocalCap = errors.New("not a capability the child allows itself")

// SetLocalCap records in the hub's mirror (agents.json) that the person at
// the machine of a allowed (allowed true) or took back a child-local
// capability (LocalCaps only; dotfiles). It is called for the child's own
// announcement (POST /v1/agent/caps) and, with allowed false, when a
// dotfiles answer says not_granted. Under the state lock the enrollment is
// checked again: ErrUnauthorized when a was revoked, or its name enrolled
// again (another credential), since a was authenticated; nothing changes
// then. Adding a held cap and removing an absent one change nothing and
// succeed. The mirror only lets the hub refuse early: the child checks its
// own record for every job, so a hub that edits agents.json gains nothing.
func (h *HubState) SetLocalCap(a AgentRecord, capName string, allowed bool) error {
	if !IsLocalCap(capName) {
		return fmt.Errorf("%w: %q", errNotLocalCap, capName)
	}
	return h.withLock(func() error {
		agents, err := h.readAgents()
		if err != nil {
			return err
		}
		for i, cur := range agents {
			if cur.Name != a.Name {
				continue
			}
			if cur.CredentialHash != a.CredentialHash {
				return ErrUnauthorized
			}
			if HasCap(cur.Caps, capName) == allowed {
				return nil
			}
			caps := make([]string, 0, len(cur.Caps)+1)
			for _, c := range cur.Caps {
				if c != capName {
					caps = append(caps, c)
				}
			}
			if allowed {
				caps = append(caps, capName)
			}
			agents[i].Caps = caps
			return h.writeAgents(agents)
		}
		return ErrUnauthorized
	})
}

// Enroll consumes the invite matching secret (single use) and enrolls a new
// agent, returning its record and credential (shown once, never stored).
// proposedName is used only when the invite's name was not fixed by the
// parent. Unknown, used or expired secrets all return ErrUnauthorized.
//
// Records a revoked machine left under the name (tags, stored inventory) are
// removed first, and an enrollment that cannot check them fails closed: while
// tags.json or inventory.json cannot be read, no machine enrolls (the invite
// is not spent). Enrolling anyway would hand those records to the new machine
// once the file is repaired. The error names the file to repair.
func (h *HubState) Enroll(secret, proposedName string) (AgentRecord, string, error) {
	var rec AgentRecord
	var cred string
	err := h.withLock(func() error {
		invites, err := h.readInvites()
		if err != nil {
			return err
		}
		invites = h.pending(invites) // expired invites can never match
		hashes := make([]string, len(invites))
		for i, inv := range invites {
			hashes[i] = inv.SecretHash
		}
		idx := -1
		if validSecret(secret) {
			idx = ctLookup(hashes, secret)
		}
		if idx < 0 {
			return ErrUnauthorized
		}
		inv := invites[idx]
		name := inv.Name
		if !inv.NameFixed && proposedName != "" {
			if !profile.ValidName(proposedName) {
				return fmt.Errorf("invalid agent name %q", proposedName)
			}
			name = proposedName
		}
		agents, err := h.readAgents()
		if err != nil {
			return err
		}
		for _, a := range agents {
			if a.Name == name {
				return fmt.Errorf("%w: %q", ErrNameTaken, name)
			}
		}
		// The name is free, so any tags or inventory stored under it belong
		// to a machine revoked earlier (by an envmgr that left them behind):
		// they never pass to the new machine. Refused before the invite is
		// spent if they cannot be removed.
		if err := h.dropMachineRecordsLocked(name); err != nil {
			return fmt.Errorf("cannot clear what a revoked machine left under %q, so no machine can enroll until the file is repaired: %w", name, err)
		}
		if cred, err = generateSecret(); err != nil {
			return err
		}
		rec = AgentRecord{Name: name, CredentialHash: HashSecret(cred), Role: inv.Role, Caps: inv.Caps, EnrolledAt: h.now().UTC()}
		// Consume the invite first: a crash in between leaves an unusable
		// invite rather than a reusable one.
		if err := h.writeInvites(append(invites[:idx:idx], invites[idx+1:]...)); err != nil {
			return err
		}
		return h.writeAgents(append(agents, rec))
	})
	if err != nil {
		return AgentRecord{}, "", err
	}
	return rec, cred, nil
}

// AuthenticateAgent resolves a credential to an enrolled agent (constant-time
// comparison against every entry). It re-reads agents.json on each call.
func (h *HubState) AuthenticateAgent(cred string) (AgentRecord, error) {
	if !validSecret(cred) {
		return AgentRecord{}, ErrUnauthorized
	}
	agents, err := h.readAgents()
	if err != nil {
		return AgentRecord{}, err
	}
	hashes := make([]string, len(agents))
	for i, a := range agents {
		hashes[i] = a.CredentialHash
	}
	idx := ctLookup(hashes, cred)
	if idx < 0 || !profile.ValidName(agents[idx].Name) || !agents[idx].Role.Valid() {
		return AgentRecord{}, ErrUnauthorized
	}
	return agents[idx], nil
}

// LastSeen returns the last time each agent contacted the hub, as recorded by
// the hub in agents-seen.json.
func (h *HubState) LastSeen() map[string]time.Time {
	m := map[string]time.Time{}
	if b, err := readStateFile(filepath.Join(h.dir, seenFile)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

func (h *HubState) writeSeen(m map[string]time.Time) error {
	return writeJSONFile(filepath.Join(h.dir, seenFile), m)
}

const inventoryFile = "inventory.json"

// SaveInventory stores the latest inventory result for an agent, overwriting
// any previous entry. Phase A keeps latest only; no history rotation. The
// hub's own uploads go through saveUploadedInventory.
func (h *HubState) SaveInventory(agent string, inv InventoryResult) error {
	return h.withLock(func() error {
		all, err := h.readInventory()
		if err != nil {
			return err
		}
		all[agent] = inv
		return writeJSONFile(filepath.Join(h.dir, inventoryFile), all)
	})
}

// errInventoryNotGranted refuses an upload of an agent whose inventory grant
// was removed after its request was authenticated.
var errInventoryNotGranted = errors.New("inventory was not granted to this agent")

// saveUploadedInventory stores inv, whose Hash the hub computed, as the
// inventory of the agent a that uploaded it, and reports whether its content
// differs from the stored entry. The stored entry's hash is recomputed for
// the comparison: an entry saved by an older hub holds the hash its child
// sent. The enrollment is checked again under the lock: ErrUnauthorized when
// a was revoked (or its name was enrolled again) since its request was
// authenticated, so a revoked machine never leaves an inventory behind, and
// errInventoryNotGranted when the grant was removed meanwhile.
func (h *HubState) saveUploadedInventory(a AgentRecord, inv InventoryResult) (bool, error) {
	changed := false
	err := h.withLock(func() error {
		agents, err := h.readAgents()
		if err != nil {
			return err
		}
		cur, ok := sameEnrollment(agents, a)
		if !ok {
			return ErrUnauthorized
		}
		if !HasCap(cur.Caps, CapInventory) {
			return errInventoryNotGranted
		}
		// The hosts grant may have been removed since the request was
		// authenticated: its groups are never stored without it.
		if !HasCap(cur.Caps, CapHosts) {
			var stripped bool
			if inv, stripped = withoutHostsGroups(inv); stripped {
				inv.Hash = computeInventoryHash(inv)
			}
		}
		all, err := h.readInventory()
		if err != nil {
			return err
		}
		prev, had := all[a.Name]
		changed = !had || computeInventoryHash(prev) != inv.Hash
		all[a.Name] = inv
		return writeJSONFile(filepath.Join(h.dir, inventoryFile), all)
	})
	return changed, err
}

// sameEnrollment returns the current record of a's enrollment: the same name
// with the same credential.
func sameEnrollment(agents []AgentRecord, a AgentRecord) (AgentRecord, bool) {
	for _, cur := range agents {
		if cur.Name == a.Name {
			return cur, cur.CredentialHash == a.CredentialHash
		}
	}
	return AgentRecord{}, false
}

// LoadInventory returns the stored inventory results of the enrolled agents,
// keyed by agent name. A missing file is not an error; it returns an empty
// map. An entry of a machine that is no longer enrolled is left out (revoke
// removes it; an older envmgr may have left one behind), and so are the
// hosts groups of a machine whose record lacks CapHosts (a grant removed
// after the upload; RemoveAgentCap also strips them from the file).
func (h *HubState) LoadInventory() (map[string]InventoryResult, error) {
	all, err := h.readInventory()
	if err != nil {
		return nil, err
	}
	agents, err := h.readAgents()
	if err != nil {
		return nil, err
	}
	caps := make(map[string][]string, len(agents))
	for _, a := range agents {
		caps[a.Name] = a.Caps
	}
	for name, inv := range all {
		c, ok := caps[name]
		switch {
		case !ok:
			delete(all, name)
		case !HasCap(c, CapHosts):
			if inv, stripped := withoutHostsGroups(inv); stripped {
				inv.Hash = computeInventoryHash(inv)
				all[name] = inv
			}
		}
	}
	return all, nil
}

// dropInventoryHostsGroupsLocked removes the hosts groups from name's stored
// inventory, if any. The caller holds the state lock.
func (h *HubState) dropInventoryHostsGroupsLocked(name string) error {
	all, err := h.readInventory()
	if err != nil {
		return err
	}
	inv, ok := all[name]
	if !ok {
		return nil
	}
	inv, stripped := withoutHostsGroups(inv)
	if !stripped {
		return nil
	}
	inv.Hash = computeInventoryHash(inv)
	all[name] = inv
	return writeJSONFile(filepath.Join(h.dir, inventoryFile), all)
}

func (h *HubState) readInventory() (map[string]InventoryResult, error) {
	b, err := readStateFile(filepath.Join(h.dir, inventoryFile))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]InventoryResult{}, nil
	}
	if err != nil {
		return nil, err
	}
	var m map[string]InventoryResult
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", inventoryFile, err)
	}
	if m == nil {
		m = map[string]InventoryResult{}
	}
	return m, nil
}
