package remote

import (
	"context"
	"crypto/sha256"
	"encoding/json"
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

// InventoryHosts summarises the hosts file state.
type InventoryHosts struct {
	HasManagedBlock bool   `json:"hasManagedBlock"`
	GroupCount      int    `json:"groupCount"`
	AppliedProfile  string `json:"appliedProfile,omitempty"`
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

// CollectInventory gathers the child's state summary. It never exposes values
// or secret references. A nil store or missing subsystems produce partial
// results rather than errors. The timeout is enforced by the caller's context.
func CollectInventory(ctx context.Context, store *profile.Store, hostsFilePath, homeDir string) (InventoryResult, error) {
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
	inv, err := CollectInventory(ctx, t.Store, t.HostsFile, homeDir)
	if err != nil {
		return Result{Error: fmt.Sprintf("inventory collection failed: %v", err)}
	}
	return Result{OK: true, Inventory: &inv}
}
