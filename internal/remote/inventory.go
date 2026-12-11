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
}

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
}

// InventoryPackages summarises the package check result.
type InventoryPackages struct {
	PackageFileExists bool `json:"packageFileExists"`
}

// ErrAgentNoInventory means the child was not enrolled with the inventory grant.
var ErrAgentNoInventory = fmt.Errorf("agent was not granted inventory (revoke it and re-invite without --no-inventory)")

// CollectInventory gathers the child's state summary for a parent without
// the hosts grant: CollectInventoryFor with no grants.
func CollectInventory(ctx context.Context, store *profile.Store, hostsFilePath, homeDir string) (InventoryResult, error) {
	return CollectInventoryFor(ctx, store, hostsFilePath, homeDir, nil)
}

// CollectInventoryFor gathers the child's state summary for a parent holding
// the grants caps. It never exposes values or secret references. The entries
// of the managed hosts block are included only when caps holds CapHosts. A
// nil store or missing subsystems produce partial results rather than
// errors. The timeout is enforced by the caller's context.
func CollectInventoryFor(ctx context.Context, store *profile.Store, hostsFilePath, homeDir string, caps []string) (InventoryResult, error) {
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
			for _, name := range names {
				p, err := store.Get(name)
				if err != nil {
					continue // skip unreadable profiles
				}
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
		Profiles: inv.Profiles,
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

// executeInventory handles the inventory operation on the child side.
func executeInventory(ctx context.Context, t Target, homeDir string) Result {
	if !HasCap(t.Caps, CapInventory) {
		return Result{Error: "inventory was not granted to this parent", Code: CodeNotGranted}
	}
	inv, err := CollectInventoryFor(ctx, t.Store, t.HostsFile, homeDir, t.Caps)
	if err != nil {
		return Result{Error: fmt.Sprintf("inventory collection failed: %v", err)}
	}
	return Result{OK: true, Inventory: &inv}
}
