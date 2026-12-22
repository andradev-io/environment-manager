// Package plan is envmgr's package planner (phase 4 plan, sections 3.2 and
// 3.4) and its renderers (section 2).
//
// Build is a pure function: it reads no file, starts no process, looks at no
// clock and no environment. Everything it needs comes in Input: the package
// file already parsed, the catalog, the machine and its managers as detected
// (or simulated), and a Presence that answers whether a binary exists. So
// "envmgr packages plan" installs nothing and writes nothing, and the same
// Input always gives the same Plan.
//
// Every string a renderer prints from a catalog, a package file or the machine
// is shown only when it is safe for a terminal (one line, no control, format
// or bidi characters); anything else is shown quoted with Go escapes.
package plan

import (
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Status is what the plan says about one package.
type Status string

// The statuses of section 2.
const (
	Install Status = "install" // a command would install it
	Present Status = "present" // a binary was found (phase 4: binary found only)
	Manual  Status = "manual"  // envmgr runs nothing; notes say what to do
	Blocked Status = "blocked" // a source exists, but its manager or bucket is missing here
	Skipped Status = "skipped" // the item's os, arch or distro filter does not match
	Unknown Status = "unknown" // the name is in neither the catalog nor the file
)

// Entry is one planned package.
type Entry struct {
	Name    string
	Status  Status
	Manager pkgid.Manager
	ID      string
	Bucket  string
	Source  string  // where the id came from: "catalog", "file"
	Action  *Action // set only when Status is install
	Reason  string
	HowTo   string // official URLs for what to install first, comma separated
	Manual  []catalog.Manual
	FoundAt string
}

// The values of Entry.Source.
const (
	SourceCatalog = "catalog"
	SourceFile    = "file"
	// SourceBootstrap marks the step that installs a package manager the
	// other entries need (bootstrap.go).
	SourceBootstrap = "bootstrap"
)

// ActionKind is the kind of an Action. Version 1 has one kind; phase 8 adds
// "release" with its own payload field. Every consumer switches on Kind and
// treats an unknown kind as an error that runs nothing.
type ActionKind string

// ActionCommand runs one manager command.
const ActionCommand ActionKind = "command"

// Action is what an install entry would do.
type Action struct {
	Kind    ActionKind
	Command *manager.Command
}

// CatalogInfo names the catalog a plan used.
type CatalogInfo struct {
	ID       string
	Revision int64
}

// Plan is the result of Build.
type Plan struct {
	Machine   platform.Machine
	Simulated bool
	Entries   []Entry
	// ThirdParty: a package file was read and its effective policy is
	// Public.
	ThirdParty bool
	// LocalCatalog: the catalog came from --catalog.
	LocalCatalog bool
	FileOrigin   pkgfile.Origin
	// FilePath and FileHash are the resolved path and pkgfile.Hash of the
	// file read; empty when none.
	FilePath, FileHash string
	// RepoFile: the file belongs to the registered dotfiles repository.
	RepoFile bool
	// Managers are the managers considered, as detected (or simulated). Not
	// in the section 3.2 signature: the renderers need them for the header.
	Managers []platform.ManagerInfo
	// Catalog is the catalog's id and revision, for the header.
	Catalog CatalogInfo
}

// NeedsReview reports whether a person must review the plan before anything
// from it is installed: someone else's file, or a --catalog index.
func (p Plan) NeedsReview() bool { return p.ThirdParty || p.LocalCatalog }

// Presence answers whether a package is already there. Phase 4 only looks for
// one of its binaries; path is where it was found.
type Presence interface {
	Find(item string, binaries []string) (path string, ok bool)
}

// Input is everything Build reads.
type Input struct {
	// File is the package file read, or nil when none was. Items must come
	// from it (File.Select), or be bare names when File is nil.
	File  *pkgfile.File
	Items []pkgfile.Item
	// Catalog is required.
	Catalog *catalog.Catalog
	Machine platform.Machine
	// Managers are platform.DetectManagers' result for Machine (or the
	// simulated managers of --target). A manager that is not listed is never
	// used.
	Managers []platform.ManagerInfo
	// Presence is not consulted when Simulated, or when nil.
	Presence Presence
	Mode     manager.Mode
	// Drivers is passed to the manager drivers (SystemRoot for scoop).
	Drivers manager.Config
	// Bootstrap lets the plan install nix first, with apt, when packages
	// need it and it is missing (bootstrap.go). Off, such a package is
	// blocked with the official instructions.
	Bootstrap bool

	// Copied into the Plan as they are.
	Simulated          bool
	LocalCatalog       bool
	FileOrigin         pkgfile.Origin
	FilePath, FileHash string
	RepoFile           bool
}
