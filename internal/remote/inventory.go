package remote

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andradev-io/environment-manager/internal/buildinfo"
	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
	"github.com/andradev-io/environment-manager/internal/hostspec"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// InventoryPackagesProbe reports whether the machine's envmgr package file
// exists and parses. The root command package wires it to the read-only
// packages service, because the remote side must not even depend on the
// package code (internal/packages/imports_test.go guards this). When nil,
// the packages summary is omitted from the inventory.
var InventoryPackagesProbe func(ctx context.Context, homeDir string) (bool, error)

// InventoryResult is the child's answer to an inventory op.
// It contains NO values, NO secret references, NO file paths beyond informational hostname.
type InventoryResult struct {
	System      InventorySystem    `json:"system"`
	Profiles    []InventoryProfile `json:"profiles"`
	Hosts       *InventoryHosts    `json:"hosts,omitempty"`
	Dotfiles    *InventoryDotfiles `json:"dotfiles,omitempty"`
	Packages    *InventoryPackages `json:"packages,omitempty"`
	Hash        string             `json:"hash"`
	CollectedAt time.Time          `json:"collectedAt"`
}

// InventorySystem describes the machine and envmgr instance.
type InventorySystem struct {
	OS              string           `json:"os"`
	Arch            string           `json:"arch"`
	DistroID        string           `json:"distroId,omitempty"`
	DistroVer       string           `json:"distroVersion,omitempty"`
	WSL             bool             `json:"wsl,omitempty"`
	Hostname        string           `json:"hostname"`
	EnvmgrVer       string           `json:"envmgrVersion"`
	Shells          []InventoryShell `json:"shells"`
	SelectedProfile string           `json:"selectedProfile,omitempty"`
}

// InventoryShell is one shell found on the machine.
type InventoryShell struct {
	Kind          string `json:"kind"`
	Path          string `json:"path"`
	HookInstalled bool   `json:"hookInstalled"`
}

// InventoryProfile summarises one profile without exposing values.
type InventoryProfile struct {
	Name            string   `json:"name"`
	VarNames        []string `json:"varNames"`
	HostsEntryCount int      `json:"hostsEntryCount"`
	RemoteWritten   bool     `json:"remoteWritten"`
	HasReferences   bool     `json:"hasReferences"`
	// Config is the profile's config-server source summary (phase G), only
	// for a profile with a source. Names, codes and times; never a value or a
	// key.
	Config *InventoryConfig `json:"config,omitempty"`
	// ConfigInvalid is set by the hub only: the child's block failed the
	// hub's checks and was dropped (Config is then nil).
	ConfigInvalid bool `json:"configInvalid,omitempty"`
}

// InventoryConfig is the config-server source of one profile as the child
// reads it from files only (the profile, the status file, the cache): no
// network, no credential store (phase G, section 4.3).
type InventoryConfig struct {
	Type           string     `json:"type"`                   // "config-server"
	Server         string     `json:"server"`                 // normalized URL, as stored; "" with ServerHidden
	ServerHidden   bool       `json:"serverHidden,omitempty"` // a person-set server too long or not ASCII to show (child-side bound)
	App            string     `json:"app"`
	Env            string     `json:"env"`
	SetBy          string     `json:"setBy"`                 // "local" | "parent"
	NeedsAccept    bool       `json:"needsAccept,omitempty"` // setBy parent only: the profile is RemoteWritten, so it does not fetch until `envmgr config accept`
	KeyState       string     `json:"keyState"`              // stored | env | missing | unknown
	KeyScope       string     `json:"keyScope,omitempty"`    // app | server (with stored)
	LastOkAt       *time.Time `json:"lastOkAt,omitempty"`
	CachedAt       *time.Time `json:"cachedAt,omitempty"`  // the cache entry's fetchedAt
	LastError      string     `json:"lastError,omitempty"` // configsrc.ErrorCodes
	LastErrorAt    *time.Time `json:"lastErrorAt,omitempty"`
	RemoteCount    int        `json:"remoteCount"`              // names in the cache entry
	RemoteNames    []string   `json:"remoteNames"`              // sorted, at most MaxRemoteNames
	RemoteNamesCut bool       `json:"remoteNamesCut,omitempty"` // more than fit
	NoCache        bool       `json:"noCache,omitempty"`        // no cache entry for this server/app/env
}

// Config block bounds: MaxRemoteNames names per profile and
// MaxRemoteNamesTotal in one inventory (the profiles in name order take
// names until the total is reached; the rest keep their count only).
const (
	MaxRemoteNames      = 500
	MaxRemoteNamesTotal = 2000
)

// InventoryHosts summarises the hosts file state. Groups (the entries of the
// managed block) are sent only to a parent the child granted CapHosts, the
// grant that lets that parent edit the block; without it the summary keeps
// the flag, the count and the applied profile only. Truncated says a bound
// (maxInventoryHostsGroups and the others) cut the groups.
type InventoryHosts struct {
	HasManagedBlock bool                  `json:"hasManagedBlock"`
	GroupCount      int                   `json:"groupCount"`
	AppliedProfile  string                `json:"appliedProfile,omitempty"`
	Groups          []InventoryHostsGroup `json:"groups,omitempty"`
	Truncated       bool                  `json:"truncated,omitempty"`
}

// InventoryHostsGroup is one group of the managed hosts block.
type InventoryHostsGroup struct {
	Name    string                `json:"name"`
	Enabled bool                  `json:"enabled"`
	Entries []InventoryHostsEntry `json:"entries"`
}

// InventoryHostsEntry is one line of a group: an address and its names.
type InventoryHostsEntry struct {
	IP        string   `json:"ip"`
	Hostnames []string `json:"hostnames"`
}

// Bounds of the hosts groups in an inventory. The child cuts at them (the
// first ones in file order are kept, Truncated is set); the hub refuses an
// upload beyond them.
const (
	maxInventoryHostsGroups       = 64
	maxInventoryHostsGroupEntries = 256
	maxInventoryHostsEntries      = 1024
	maxInventoryHostsNames        = 16
)

// maxInventoryHostsBytes bounds the child's groups by size: about the bytes
// they take in the JSON (inventoryHostsGroupSize, inventoryHostsEntrySize).
// The count bounds alone allow about 4 MiB of names (1024 entries of 16
// names of 253 characters), and the hub refuses a body over MaxBodyBytes
// (1 MiB): the whole inventory would then stop updating. Half of that cap
// leaves room for the rest of the inventory. The hub needs no such check:
// its body cap already bounds what it reads.
const maxInventoryHostsBytes = 512 << 10

// inventoryHostsGroupSize and inventoryHostsEntrySize are generous counts of
// the JSON bytes one group (without its entries) and one entry take.
func inventoryHostsGroupSize(name string) int { return len(name) + 48 }

func inventoryHostsEntrySize(e InventoryHostsEntry) int {
	n := len(e.IP) + 32
	for _, h := range e.Hostnames {
		n += len(h) + 3
	}
	return n
}

// inventoryHostsGroups turns the managed block's groups into the inventory's,
// within the bounds above. Every group name, IP and hostname is checked again
// with the rules the hosts writes use (hosts.ValidGroup, internal/hostspec):
// a group whose name fails is left out with its entries, an entry whose IP or
// any hostname fails is left out, never sent raw. A cut keeps the first ones
// in file order. Once the total bound (entries in all, or bytes) stops an
// entry, no later group is sent either, so the report never shows a group as
// empty that has entries. It reports whether a bound cut something.
func inventoryHostsGroups(groups []hosts.Group) ([]InventoryHostsGroup, bool) {
	var out []InventoryHostsGroup
	truncated := false
	total, size := 0, 0
	for _, g := range groups {
		if !hosts.ValidGroup(g.Name) {
			continue
		}
		if len(out) == maxInventoryHostsGroups || size+inventoryHostsGroupSize(g.Name) > maxInventoryHostsBytes {
			truncated = true
			break
		}
		ig := InventoryHostsGroup{Name: g.Name, Enabled: g.Enabled, Entries: []InventoryHostsEntry{}}
		gsize := inventoryHostsGroupSize(g.Name)
		full := false // the total bound stopped an entry
		for _, e := range g.Entries {
			entry, ok := inventoryHostsEntry(e.IP, e.Hostnames)
			if !ok {
				continue
			}
			if len(entry.Hostnames) > maxInventoryHostsNames {
				entry.Hostnames = entry.Hostnames[:maxInventoryHostsNames]
				truncated = true
			}
			esize := inventoryHostsEntrySize(entry)
			if total == maxInventoryHostsEntries || size+gsize+esize > maxInventoryHostsBytes {
				truncated, full = true, true
				break
			}
			if len(ig.Entries) == maxInventoryHostsGroupEntries {
				truncated = true
				break
			}
			ig.Entries = append(ig.Entries, entry)
			gsize += esize
			total++
		}
		if full && len(ig.Entries) == 0 {
			break // nothing of this group fits: leave it out, do not show it empty
		}
		out = append(out, ig)
		size += gsize
		if full {
			break
		}
	}
	return out, truncated
}

// inventoryHostsEntry checks one entry with internal/hostspec and returns it
// in canonical form (canonical IP, lower-case names), or false when the IP or
// any hostname fails or there is no hostname.
func inventoryHostsEntry(ip string, names []string) (InventoryHostsEntry, bool) {
	cip, err := hostspec.ParseIP(ip)
	if err != nil || len(names) == 0 {
		return InventoryHostsEntry{}, false
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		h, err := hostspec.ValidHostname(n)
		if err != nil {
			return InventoryHostsEntry{}, false
		}
		out = append(out, h)
	}
	return InventoryHostsEntry{IP: cip, Hostnames: out}, true
}

// errInvalidInventoryHosts refuses an uploaded inventory whose hosts groups
// break the rules or the bounds. Its text names no value.
var errInvalidInventoryHosts = errors.New("invalid hosts groups in the inventory")

// checkInventoryHosts checks the hosts groups of an inventory the hub
// received, which is untrusted: the bounds, every group name (hosts.ValidGroup,
// no name twice), every IP and hostname (internal/hostspec), at least one
// hostname per entry. A valid upload is put in canonical form in place (the
// form a child sends). Any failure refuses the whole upload.
func checkInventoryHosts(ih *InventoryHosts) error {
	if ih == nil {
		return nil
	}
	if len(ih.Groups) > maxInventoryHostsGroups {
		return errInvalidInventoryHosts
	}
	seen := make(map[string]bool, len(ih.Groups))
	total := 0
	for i := range ih.Groups {
		g := &ih.Groups[i]
		if !hosts.ValidGroup(g.Name) || seen[g.Name] {
			return errInvalidInventoryHosts
		}
		seen[g.Name] = true
		if len(g.Entries) > maxInventoryHostsGroupEntries {
			return errInvalidInventoryHosts
		}
		if total += len(g.Entries); total > maxInventoryHostsEntries {
			return errInvalidInventoryHosts
		}
		if g.Entries == nil {
			g.Entries = []InventoryHostsEntry{}
		}
		for j, e := range g.Entries {
			if len(e.Hostnames) > maxInventoryHostsNames {
				return errInvalidInventoryHosts
			}
			entry, ok := inventoryHostsEntry(e.IP, e.Hostnames)
			if !ok {
				return errInvalidInventoryHosts
			}
			g.Entries[j] = entry
		}
	}
	if len(ih.Groups) == 0 {
		ih.Groups = nil
	}
	return nil
}

// checkResultInventoryHosts checks the hosts groups of a live inventory
// answer a child posted (the inventory operation), which are as untrusted as
// an upload's, with checkInventoryHosts. A failing groups field is dropped
// (the groups and the Truncated flag), not refused: the rest of the answer
// is good, and a refused answer would leave the relay waiting until it times
// out. A valid field is put in canonical form in place: res is the answer
// the hub has just decoded and owns. It reports whether it dropped something.
func checkResultInventoryHosts(res Result) (Result, bool) {
	if res.Inventory == nil || checkInventoryHosts(res.Inventory.Hosts) == nil {
		return res, false
	}
	inv, _ := withoutHostsGroups(*res.Inventory)
	res.Inventory = &inv
	return res, true
}

// withoutHostsGroups returns inv without the hosts groups (and their
// Truncated flag), for a machine whose record lacks CapHosts. It reports
// whether anything was removed. inv's own Hosts is never modified.
func withoutHostsGroups(inv InventoryResult) (InventoryResult, bool) {
	if inv.Hosts == nil || (inv.Hosts.Groups == nil && !inv.Hosts.Truncated) {
		return inv, false
	}
	ih := *inv.Hosts
	ih.Groups = nil
	ih.Truncated = false
	inv.Hosts = &ih
	return inv, true
}

// InventoryDotfiles summarises the dotfiles repository state.
type InventoryDotfiles struct {
	Registered  bool `json:"registered"`
	LinksOK     int  `json:"linksOk"`
	LinksBroken int  `json:"linksBroken"`
	// Detail is the repository's git state (or that it is not a git work
	// tree) and, when they were counted, how many manifest entries are not
	// in place. It is sent only while the person at this machine allows
	// dotfiles control (`envmgr agent allow dotfiles`), the agent is not
	// privileged and the registered folder passes CheckRepoDir; a parent
	// older than phase E refuses it (the agent then leaves it out).
	Detail *InventoryDotfilesDetail `json:"detail,omitempty"`
}

// InventoryDotfilesDetail is the dotfiles detail of an inventory: names and
// numbers only, never a remote URL or a path. Ahead and Behind compare with
// the remote-tracking branch as of the last fetch (no fetch runs).
type InventoryDotfilesDetail struct {
	// NotGit is true when the registered folder is not a git work tree:
	// Branch, Head, Upstream, Ahead, Behind and Dirty are then all at their
	// zero values and say nothing (a pull there is refused with not_git).
	NotGit   bool   `json:"notGit,omitempty"`
	Branch   string `json:"branch"`   // "" when the folder is not a git work tree
	Head     string `json:"head"`     // the first 12 hex digits of HEAD; "" before the first commit
	Upstream string `json:"upstream"` // a name such as "origin/main", never a URL
	Ahead    int    `json:"ahead"`    // as of the last fetch
	Behind   int    `json:"behind"`   // as of the last fetch
	Dirty    int    `json:"dirty"`    // changed tracked entries
	// NotInPlace counts the manifest entries not linked or copied
	// (dotfiles.Item.InPlace). When this collection's count does not finish
	// within detailTimeout it is the most recent finished count, if that
	// was taken of the same state (notInPlace). It is nil, and left out of
	// the JSON, when nothing applies: a manifest with more entries than a
	// dotfiles answer may carry (dotfilesMaxEntries), a manifest, home or
	// record that cannot be read, a plan that failed, or detailTimeout ran
	// out and the most recent finished count is of another state or failed.
	NotInPlace *int `json:"notInPlace,omitempty"`
}

// detailTimeout bounds the whole dotfiles detail of an inventory: the
// hardened git status and the count of the entries not in place. 5 seconds
// fit the timing table of dotfiles_proto.go: a quarter of the 20-second
// deadline of dotfiles.status and dotfiles.plan, a sixth of the hub's
// 30-second wait for a queued dotfiles job (dotfilesQueueWait), so an upload
// the agent makes before its next poll never costs a queued job its
// delivery, and a third of the 15-second relay timeout of an inventory job,
// which leaves the rest for the other parts of the collection. A variable
// for tests.
var detailTimeout = 5 * time.Second

// detailCounting is set while a count of the entries not in place runs.
// Service.Plan takes no context, so a count the deadline gave up on goes on
// in the background until Plan returns; no other count starts meanwhile.
var detailCounting atomic.Bool

// lastCount is the last count of the entries not in place that finished,
// with the state it describes (countKey); a count the deadline gave up on is
// kept here when it ends. A collection whose own count does not finish in
// time reports it while that state is unchanged: a manifest whose plan takes
// longer than detailTimeout (on Windows a manifest of about a hundred
// entries can) is counted one collection late instead of never, and a count
// near the deadline does not come and go, which would change the
// inventory's hash and force an upload. A change the state does not cover
// (a destination edited by hand) shows once the next count ends.
var lastCount countCache

// countCache holds one count and its state.
type countCache struct {
	mu  sync.Mutex
	key [sha256.Size]byte
	n   *int
}

// put keeps n (nil: none) as the count of the state key.
func (c *countCache) put(key [sha256.Size]byte, n *int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.key, c.n = key, n
}

// get is the kept count of the state key, nil when none is kept for it.
func (c *countCache) get(key [sha256.Size]byte) *int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil || c.key != key {
		return nil
	}
	n := *c.n
	return &n
}

// InventoryPackages summarises the package check result.
type InventoryPackages struct {
	PackageFileExists bool `json:"packageFileExists"`
}

// ErrAgentNoInventory means the child was not enrolled with the inventory grant.
var ErrAgentNoInventory = fmt.Errorf("agent was not granted inventory (revoke it and re-invite without --no-inventory)")

// CollectInventory gathers the child's state summary for a parent without
// the hosts grant: CollectInventoryFor with no grants. It carries no dotfiles
// detail (the agent adds it only while allowed).
func CollectInventory(ctx context.Context, store *profile.Store, hostsFilePath, homeDir string) (InventoryResult, error) {
	return CollectInventoryFor(ctx, store, hostsFilePath, homeDir, nil)
}

// CollectInventoryFor gathers the child's state summary for a parent holding
// the grants caps. It never exposes values or secret references. The entries
// of the managed hosts block are included only when caps holds CapHosts. A
// nil store or missing subsystems produce partial results rather than
// errors. The timeout is enforced by the caller's context. It carries no
// dotfiles detail (the agent adds it only while allowed).
func CollectInventoryFor(ctx context.Context, store *profile.Store, hostsFilePath, homeDir string, caps []string) (InventoryResult, error) {
	return collectInventory(ctx, store, hostsFilePath, homeDir, caps, nil)
}

// collectInventory is CollectInventoryFor with the dotfiles detail from
// detail (nil: none) when a repository is registered.
func collectInventory(ctx context.Context, store *profile.Store, hostsFilePath, homeDir string, caps []string, detail func(context.Context) *InventoryDotfilesDetail) (InventoryResult, error) {
	now := time.Now().UTC()
	inv := InventoryResult{CollectedAt: now}

	// System info
	mach := platform.Detect(ctx)
	hostname, _ := os.Hostname()
	inv.System = InventorySystem{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		DistroID:  mach.Distro.ID,
		DistroVer: mach.Distro.VersionID,
		WSL:       mach.WSL,
		Hostname:  hostname,
		EnvmgrVer: buildinfo.Version,
	}

	// Shells and hook status
	for _, sh := range mach.Shells {
		ish := InventoryShell{Kind: string(sh.Kind), Path: sh.Path}
		states, err := hook.Inspect(sh.Kind, hook.Env{GOOS: runtime.GOOS}, hook.Params{})
		if err == nil {
			for _, fs := range states {
				if fs.Installed() {
					ish.HookInstalled = true
					break
				}
			}
		}
		inv.System.Shells = append(inv.System.Shells, ish)
	}

	// Selected profile
	if homeDir != "" {
		sel := selected.For(&profile.Store{Dir: homeDir})
		if s, err := sel.Get(); err == nil && s.Profile != "" {
			inv.System.SelectedProfile = s.Profile
		}
	}

	// Profiles (names, var names, flags only - NO VALUES)
	if store != nil {
		names, err := store.List()
		if err == nil {
			inv.Profiles = make([]InventoryProfile, 0, len(names))
			read := make(map[string]profile.Profile, len(names))
			for _, name := range names {
				p, err := store.Get(name)
				if err != nil {
					continue // skip unreadable profiles
				}
				read[name] = p
				varNames := make([]string, 0, len(p.Vars)+len(p.Secrets))
				for k := range p.Vars {
					varNames = append(varNames, k)
				}
				for k := range p.Secrets {
					varNames = append(varNames, k)
				}
				sort.Strings(varNames)
				inv.Profiles = append(inv.Profiles, InventoryProfile{
					Name:            name,
					VarNames:        varNames,
					HostsEntryCount: len(p.Hosts),
					RemoteWritten:   p.RemoteWritten,
					HasReferences:   p.HasSecrets(),
				})
			}
			// Config-server sources (phase G): names, codes and times from
			// files only (inventory_config.go).
			addInventoryConfig(store.Dir, inv.Profiles, read, now)
		}
	}

	// Hosts block summary
	if hostsFilePath != "" {
		f := &hosts.File{Path: hostsFilePath}
		if doc, err := f.Read(); err == nil {
			ih := &InventoryHosts{
				HasManagedBlock: len(doc.Groups) > 0,
				GroupCount:      len(doc.Groups),
			}
			if HasCap(caps, CapHosts) {
				ih.Groups, ih.Truncated = inventoryHostsGroups(doc.Groups)
			}
			// Read applied profile from hosts-applied.json in home dir
			if homeDir != "" {
				if st, err := hostsapply.ReadState(homeDir); err == nil && st.Profile != "" {
					ih.AppliedProfile = st.Profile
				}
			}
			inv.Hosts = ih
		}
	}

	// Dotfiles summary
	if homeDir != "" {
		ds := dotfiles.Store{Dir: homeDir}
		di := &InventoryDotfiles{}
		if _, ok, err := ds.LoadConfig(); err == nil && ok {
			di.Registered = true
		}
		if applied, err := ds.LoadApplied(); err == nil {
			for _, l := range applied.Links {
				if _, serr := os.Lstat(l.Dest); serr == nil {
					di.LinksOK++
				} else {
					di.LinksBroken++
				}
			}
		}
		if di.Registered && detail != nil {
			di.Detail = detail(ctx)
		}
		if di.Registered || di.LinksOK > 0 || di.LinksBroken > 0 {
			inv.Dotfiles = di
		}
	}

	// Packages check (read-only), via the probe wired by commands/envmgr.
	if homeDir != "" && InventoryPackagesProbe != nil {
		if exists, err := InventoryPackagesProbe(ctx, homeDir); err == nil {
			inv.Packages = &InventoryPackages{PackageFileExists: exists}
		}
	}

	// Compute hash
	inv.Hash = computeInventoryHash(inv)
	return inv, nil
}

// computeInventoryHash computes SHA-256 of canonical JSON of inventory fields
// excluding Hash itself, so unchanged inventories can be detected cheaply.
func computeInventoryHash(inv InventoryResult) string {
	type hashInput struct {
		System   InventorySystem    `json:"system"`
		Profiles []InventoryProfile `json:"profiles"`
		Hosts    *InventoryHosts    `json:"hosts,omitempty"`
		Dotfiles *InventoryDotfiles `json:"dotfiles,omitempty"`
		Packages *InventoryPackages `json:"packages,omitempty"`
	}
	h := hashInput{
		System:   inv.System,
		Profiles: hourlyConfigTimes(inv.Profiles),
		Hosts:    inv.Hosts,
		Dotfiles: inv.Dotfiles,
		Packages: inv.Packages,
	}
	b, err := json.Marshal(h)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return fmt.Sprintf("%x", sum)
}

// hourlyConfigTimes returns a copy of profiles whose config block times
// (LastOkAt, CachedAt, LastErrorAt) are cut to the hour, for the hash only: a
// profile activated every minute uploads at most once an hour for its times,
// while a changed key state, error code, names or count uploads at once. The
// stored inventory keeps the full times. profiles is not changed.
func hourlyConfigTimes(profiles []InventoryProfile) []InventoryProfile {
	out := make([]InventoryProfile, len(profiles))
	copy(out, profiles)
	for i := range out {
		if out[i].Config == nil {
			continue
		}
		c := *out[i].Config
		c.LastOkAt = truncHour(c.LastOkAt)
		c.CachedAt = truncHour(c.CachedAt)
		c.LastErrorAt = truncHour(c.LastErrorAt)
		out[i].Config = &c
	}
	return out
}

// truncHour returns t cut to the hour in UTC, nil for nil.
func truncHour(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	h := t.UTC().Truncate(time.Hour)
	return &h
}

// executeInventory handles the inventory operation on the child side. The
// dotfiles detail comes with it on the same terms as with an upload
// (inventoryDetailFor).
func executeInventory(ctx context.Context, t Target, homeDir string) Result {
	if !HasCap(t.Caps, CapInventory) {
		return Result{Error: "inventory was not granted to this parent", Code: CodeNotGranted}
	}
	inv, err := collectInventory(ctx, t.Store, t.HostsFile, homeDir, t.Caps, inventoryDetailFor(t))
	if err != nil {
		return Result{Error: fmt.Sprintf("inventory collection failed: %v", err)}
	}
	return Result{OK: true, Inventory: &inv}
}

// inventoryDetailFor returns how the dotfiles detail is collected for t, or
// nil when none may be: without the local allowance check, as a privileged
// agent, or without a dotfiles service. The allowance is read again when the
// detail is collected; a refusal or an error there leaves it out.
func inventoryDetailFor(t Target) func(context.Context) *InventoryDotfilesDetail {
	if t.Allowance == nil || t.Privileged {
		return nil
	}
	svc, ok := dotfilesServiceFor(t)
	if !ok {
		return nil
	}
	return func(ctx context.Context) *InventoryDotfilesDetail {
		if ok, err := t.Allowance(CapDotfiles); err != nil || !ok {
			return nil
		}
		return dotfilesDetail(ctx, svc)
	}
}

// dotfilesDetail reads the detail of the registered repository within
// detailTimeout: nil when none is registered, CheckRepoDir refuses its
// folder, or the hardened RepoState fails (git missing or failing, a
// non-empty no-hooks folder, the deadline). The entries not in place are
// counted within the same deadline, or come from an earlier count of the
// same state (notInPlace).
func dotfilesDetail(ctx context.Context, svc dotfiles.Service) *InventoryDotfilesDetail {
	ctx, cancel := context.WithTimeout(ctx, detailTimeout)
	defer cancel()
	b := dotfilesBackendFor(svc)
	repo, err := b.RepoDir("")
	if err != nil || b.CheckRepoDir(repo) != nil {
		return nil
	}
	st, err := b.RepoState(ctx, "", remoteGitOptions())
	if err != nil {
		return nil
	}
	d := &InventoryDotfilesDetail{NotGit: !st.Git}
	if st.Git {
		d.Branch, d.Head, d.Upstream = dotfiles.Printable(st.Branch), st.Head, st.Upstream
		d.Ahead, d.Behind, d.Dirty = st.Ahead, st.Behind, st.Dirty
	}
	d.NotInPlace = notInPlace(ctx, b, repo, st)
	return d
}

// notInPlace counts the manifest entries of repo that are not in place.
//
// Its own count is the answer when it finishes before ctx ends (nil when
// its plan failed). The last count is reused only when this collection's
// count did not finish before ctx ended (detailTimeout), or could not start
// because a count of an earlier collection still runs (one at a time): it
// returns lastCount when the most recent count that finished succeeded and
// was taken of the same state, that is when its countKey (the registered
// folder, what ~ means, the manifest, envmgr's record of applied links, HEAD
// and the number of changed entries) equals this one. A count still running
// is kept in lastCount when it ends, for the next collection.
//
// It returns nil, and the field is left out, when: the manifest has more
// entries than a dotfiles answer may carry (planning them would take far
// too long, and the executor refuses such a manifest too); the manifest,
// what ~ means or envmgr's record cannot be read; its own count finished
// with a failed plan; or the deadline came and the most recent finished
// count is of another state or failed (none finished yet included). The key
// does not follow a destination changed by hand outside envmgr: a reused
// count misses it until the next count finishes.
func notInPlace(ctx context.Context, b dotfilesBackend, repo string, st dotfiles.RepoState) *int {
	key, ok := countKey(b, repo, st)
	if !ok {
		return nil
	}
	if detailCounting.CompareAndSwap(false, true) {
		done := make(chan *int, 1)
		go func() {
			n := countNotInPlace(b)
			lastCount.put(key, n)
			detailCounting.Store(false) // before the answer: the next collection may count again
			done <- n
		}()
		select {
		case n := <-done:
			return n
		case <-ctx.Done():
		}
	}
	return lastCount.get(key)
}

// countNotInPlace plans the registered repository and counts the entries
// not in place; nil when the plan fails.
func countNotInPlace(b dotfilesBackend) *int {
	p, err := b.Plan("")
	if err != nil {
		return nil
	}
	n := 0
	for _, it := range p.Items {
		if !it.InPlace() {
			n++
		}
	}
	return &n
}

// countKey is the state a count of the entries not in place describes, as
// far as envmgr follows it: the registered folder, what ~ means, the
// manifest, envmgr's record of the links it applied (a link or unlink, from
// here or from the parent, changes it) and the repository's HEAD and number
// of changed entries (a pull or a commit). ok is false when the manifest
// cannot be loaded, has more entries than a dotfiles answer may carry, or
// the record cannot be read: there is nothing to count then.
func countKey(b dotfilesBackend, repo string, st dotfiles.RepoState) (key [sha256.Size]byte, ok bool) {
	m, err := dotfiles.LoadManifest(repo)
	if err != nil || len(m.Links) > dotfilesMaxEntries {
		return key, false
	}
	home, err := b.HomeDir()
	if err != nil {
		return key, false
	}
	rec, err := b.LoadApplied()
	if err != nil {
		return key, false
	}
	raw, err := json.Marshal(struct {
		Repo, Home, Head string
		Dirty            int
		Manifest         dotfiles.Manifest
		Applied          dotfiles.Applied
	}{repo, home, st.Head, st.Dirty, m, rec})
	if err != nil {
		return key, false
	}
	return sha256.Sum256(raw), true
}

// withoutDetail removes the dotfiles detail from inv (and sets its hash
// again); it reports whether there was one.
func withoutDetail(inv *InventoryResult) bool {
	if inv == nil || inv.Dotfiles == nil || inv.Dotfiles.Detail == nil {
		return false
	}
	inv.Dotfiles.Detail = nil
	inv.Hash = computeInventoryHash(*inv)
	return true
}
