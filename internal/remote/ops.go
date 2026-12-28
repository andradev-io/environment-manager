package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"sort"
	"strings"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/hostsapply"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Role is what the parent may do on a child.
type Role string

const (
	RoleReadWrite Role = "rw"
	RoleReadOnly  Role = "ro"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool { return r == RoleReadWrite || r == RoleReadOnly }

// The complete allow-list of operations a child will ever execute.
const (
	OpList   = "list"
	OpGet    = "get"
	OpPut    = "put"
	OpDelete = "delete"
	OpSet    = "set"
	OpUnset  = "unset"

	// Hosts operations need the CapHosts grant. They act only on the child's
	// own hosts file (resolved locally); the protocol carries no path.
	OpHostsList   = "hosts.list"
	OpHostsAdd    = "hosts.add"
	OpHostsRemove = "hosts.remove"
	OpHostsGroup  = "hosts.group"
	// OpHostsApplyProfile applies the hosts entries of a profile from the
	// child's OWN store (only the profile name travels; no hosts data from
	// the network); OpHostsUnapply removes the applied profile's group.
	OpHostsApplyProfile = "hosts.apply-profile"
	OpHostsUnapply      = "hosts.unapply"

	// OpInventory collects a read-only summary of the child's state. It needs
	// the CapInventory grant and returns an InventoryResult in Result.Inventory.
	OpInventory = "inventory"

	// OpReveal returns the plain value of one variable in a profile that has
	// no secret references. Reference profiles refuse entirely. The value is
	// returned in Result.Value and must never be logged.
	OpReveal = "reveal"

	// Dotfiles operations (admin panel phase E) need the child-local
	// CapDotfiles allowance. They act only on the child's registered
	// repository: the protocol carries no path, URL, repository, branch or
	// entry. Each mirrors one local command; the answer is Result.Dotfiles.
	OpDotfilesStatus = "dotfiles.status" // envmgr dotfiles status
	OpDotfilesPlan   = "dotfiles.plan"   // envmgr dotfiles link --dry-run [--copy]: the plan and its id
	OpDotfilesPull   = "dotfiles.pull"   // envmgr dotfiles pull, without its link step
	OpDotfilesLink   = "dotfiles.link"   // envmgr dotfiles link --expect-plan <id> [--copy]
	OpDotfilesUnlink = "dotfiles.unlink" // envmgr dotfiles unlink [--dry-run]; never --force or --no-restore

	// Package request operations (admin panel phase F) need the child-local
	// CapPackages allowance, except cancel. They carry names only (groups of
	// the child's own package file, or built-in catalog names), never a
	// command, a manager, a package file, a catalog, a repository, a path or
	// a URL. The agent only plans (the engine with PlanOnly); an install runs
	// only in `envmgr packages pending approve`, in a terminal on the child.
	// The answer is Result.Packages.
	OpPackagesOptions = "packages.options" // the package file's groups and the built-in catalog's names
	OpPackagesRequest = "packages.request" // store a request; the agent plans it in the background
	OpPackagesCancel  = "packages.cancel"  // cancel a request that is not running (no grant needed)

	// Config-server source operations (admin panel phase G, G3) need the
	// child-local CapConfig allowance. config.attach carries the one URL any
	// operation carries (JobArgs.Config, the master plan's URL exception);
	// nothing is fetched when it arrives. The answer is Result.Config.
	OpConfigAttach = "config.attach" // envmgr profile add <profile> --from-config <app>/<env> --server <url> --force --no-verify, marked as set by the parent
	OpConfigDetach = "config.detach" // envmgr config detach <profile>
)

// PathPackagesReport is the route a child posts its package request reports
// to (phase F, section 8): POST, one pkgrequest.Report per request, with the
// child's credential. The agent's report loop (packages_report.go) posts
// there; the hub serves it on the child listener only (PublicHandler, behind
// withAgent, no cap check), and the web listener never serves it.
const PathPackagesReport = "/v1/agent/packages/report"

// CapHosts is the explicit, off-by-default grant (`parent invite
// --allow-hosts`) that lets a parent edit the child's hosts file.
const CapHosts = "hosts"

// CapInventory is the grant that allows a parent to request or receive
// inventory from a child. It is on by default for new invites.
const CapInventory = "inventory"

// CapDotfiles lets a parent run the dotfiles operations. It is a child-local
// allowance: only `envmgr agent allow dotfiles`, run by the person at the
// child, gives it (the hub keeps a mirror). It is never in ValidCaps, so no
// invite, enrollment answer or binding's caps can carry it.
const CapDotfiles = "dotfiles"

// CapPackages lets a parent ask for package installs (the packages.*
// operations): a child-local allowance like CapDotfiles, given only by
// `envmgr agent allow packages` on the child and never in ValidCaps. Every
// install still needs a person at the child to approve it in a terminal.
const CapPackages = "packages"

// CapConfig lets a parent set and remove the config-server sources of the
// child's profiles (the config.* operations): a child-local allowance like
// CapDotfiles, given only by `envmgr agent allow config` on the child and
// never in ValidCaps. A source a parent sets fetches only with a key the
// person stored for exactly its server, app and env, in a profile the person
// accepted.
const CapConfig = "config"

// LocalCaps are the capabilities only the child itself can allow (`envmgr
// agent allow <cap>`); a hub, a panel or a token can never add them.
var LocalCaps = []string{CapDotfiles, CapPackages, CapConfig}

// IsLocalCap reports whether c is one of LocalCaps.
func IsLocalCap(c string) bool { return HasCap(LocalCaps, c) }

// Error codes carried in Result.Code.
const (
	CodeNotGranted       = "not_granted"
	CodePermissionDenied = "permission_denied"
	// CodeSecretProfile: the target profile has secret references (or could
	// not be read, so it might), and a parent may not touch it.
	CodeSecretProfile = "secret_profile"
	// CodeUnknownOperation marks a result from an older child that does not
	// recognise the requested operation.
	CodeUnknownOperation = "unknown_operation"
	// CodeReadOnly is the child's role refusal: it is read-only for its
	// parent (every operation that Mutates).
	CodeReadOnly = "read_only"

	// Dotfiles result codes (phase E). The child answers them; the hub
	// replaces the child's error text with its own fixed text per code.
	CodeNoRepository     = "no_repository"       // no repository is registered
	CodeRepoRefused      = "repo_refused"        // the registered folder breaks a safety rule (CheckRepoDir)
	CodeManifestInvalid  = "manifest_invalid"    // .dotfiles.config.json is missing or invalid
	CodePlanChanged      = "plan_changed"        // dotfiles.link: the plan id no longer matches; the new plan is in the result
	CodePlanTooLarge     = "plan_too_large"      // over the result limits (dotfiles_proto.go)
	CodeLocked           = "locked"              // the dotfiles lock is held (dotfiles.ErrLocked)
	CodePrivileged       = "privileged"          // the agent runs as root, elevated or as a service
	CodeRepoDirty        = "repo_dirty"          // pull: tracked files have local changes
	CodeNotGit           = "not_git"             // pull: the folder is not a git work tree
	CodeNoUpstream       = "no_upstream"         // pull: the branch has no upstream
	CodeGitMissing       = "git_missing"         // git is not installed
	CodeGitFailed        = "git_failed"          // git failed (its output stays in the agent log)
	CodeGitTimeout       = "git_timeout"         // git did not finish in time
	CodeRemoteRefused    = "remote_refused"      // a remote uses a git remote helper ("<name>::")
	CodeHooksDirNotEmpty = "hooks_dir_not_empty" // envmgr's empty no-hooks folder is not empty
	CodeStopped          = "stopped"             // the deadline stopped a link or unlink part-way; partial entries in the result

	// CodeInvalidAnswer is set by the hub, never by a child: a dotfiles
	// answer failed ValidateDotfilesResult.
	CodeInvalidAnswer = "invalid_answer"

	// Package request result codes (phase F), defined in internal/pkgrequest,
	// the leaf both sides share; the hub replaces the child's error text
	// with pkgrequest.ErrorText of the code. A packages job also answers
	// CodeNotGranted, CodeUnknownOperation, CodeReadOnly, CodePrivileged and
	// CodePlanTooLarge (the same strings as pkgrequest's).
	CodeRequestOpen         = pkgrequest.CodeRequestOpen
	CodeRateLimited         = pkgrequest.CodeRateLimited
	CodePlannerBusy         = pkgrequest.CodePlannerBusy
	CodeUnknownGroup        = pkgrequest.CodeUnknownGroup
	CodeUnknownPackage      = pkgrequest.CodeUnknownPackage
	CodeNoPackageFile       = pkgrequest.CodeNoPackageFile
	CodeFileInvalid         = pkgrequest.CodeFileInvalid
	CodeNeedsReview         = pkgrequest.CodeNeedsReview
	CodeUnknownRequest      = pkgrequest.CodeUnknownRequest
	CodeRequestFinal        = pkgrequest.CodeRequestFinal
	CodeRunning             = pkgrequest.CodeRunning
	CodePackagesUnavailable = pkgrequest.CodePackagesUnavailable

	// Config-server source result codes (phase G), answered by a child to a
	// config.* job only; the hub replaces the child's error text with
	// ConfigErrorText of the code. A config job also answers CodeNotGranted,
	// CodeReadOnly, CodeSecretProfile and CodeUnknownOperation.
	CodeSourceLocal    = "source_local"    // config.attach: the person set a different source on the machine
	CodeInvalidRequest = "invalid_request" // the child's Validate refused the config job
	CodeConfigFailed   = "config_failed"   // the profile store could not be read or written
)

// ValidCaps reports whether every capability is known.
func ValidCaps(caps []string) bool {
	for _, c := range caps {
		if c != CapHosts && c != CapInventory {
			return false
		}
	}
	return true
}

// HasCap reports whether caps contains c.
func HasCap(caps []string, c string) bool {
	for _, x := range caps {
		if x == c {
			return true
		}
	}
	return false
}

// Job is one operation relayed from the parent to a child.
type Job struct {
	ID   string  `json:"id"`
	Op   string  `json:"op"`
	Args JobArgs `json:"args"`
}

// JobArgs are the operation arguments; which ones are used depends on Op.
// There is deliberately no file path: a child edits only its own hosts file.
// There is deliberately no secrets field either: secret references are only
// ever created by a local command, and a "secrets" key in a job is dropped
// when the job is decoded.
type JobArgs struct {
	Profile string            `json:"profile,omitempty"`
	Var     string            `json:"var,omitempty"`
	Value   *string           `json:"value,omitempty"`
	Vars    map[string]string `json:"vars,omitempty"`
	// Hosts are the hosts entries of a put (a profile edit: no hosts grant
	// needed). Children older than this field ignore it and keep no hosts.
	// A put without entries keeps those of the existing profile (children
	// from phase D on; older ones drop them), see putProfile.
	Hosts []profile.HostEntry `json:"hosts,omitempty"`

	IP        string   `json:"ip,omitempty"`        // hosts.add
	Hostnames []string `json:"hostnames,omitempty"` // hosts.add (1-32), hosts.remove (exactly 1)
	Group     string   `json:"group,omitempty"`     // hosts.add/remove (optional), hosts.group
	Enable    *bool    `json:"enable,omitempty"`    // hosts.group
	DryRun    bool     `json:"dryRun,omitempty"`    // hosts mutations and dotfiles.unlink: report, write nothing
	// hosts.apply-profile uses only Profile (and DryRun).

	// PlanID is the plan id dotfiles.link applies (64 lower-case hex, from a
	// dotfiles.plan answer). Copy picks copy mode for dotfiles.plan and
	// dotfiles.link. There is deliberately no path, URL, repository, branch
	// or entry field: a child works only on its registered repository.
	PlanID string `json:"planId,omitempty"`
	Copy   bool   `json:"copy,omitempty"`

	// Package requests (phase F). RequestID is the request's id (32
	// lower-case hex, made by the hub) of packages.request and
	// packages.cancel. PackageGroups or PackageNames (exactly one) are what
	// packages.request asks for: names only, each pkgid.ValidName.
	// RequestedBy is who asked ("admin", or "token:<name>" for a request an
	// API token drafted), shown escaped to the person who approves. There is
	// deliberately no manager, package file, catalog, repository, path, URL
	// or command field: the child plans from its own file and catalog.
	RequestID     string   `json:"requestId,omitempty"`
	PackageGroups []string `json:"packageGroups,omitempty"`
	PackageNames  []string `json:"packageNames,omitempty"`
	RequestedBy   string   `json:"requestedBy,omitempty"`

	// Config is the target of config.attach: a config-server URL in normalized form
	// (configsrc.NormalizeServer), an app and an env. It is the only place a URL
	// travels to a child; every other op refuses it, and nothing is fetched when it
	// arrives (the child contacts that server only on an activation of the profile
	// and only with a key the person stored for exactly that server, app and env:
	// the exact-account gate). It is the master plan's one URL exception.
	Config *ConfigTarget `json:"config,omitempty"`
}

// ConfigTarget is the config-server source config.attach sets. It has exactly
// these three fields: no key, token, header or credential ever travels.
type ConfigTarget struct {
	Server string `json:"server"`
	App    string `json:"app"`
	Env    string `json:"env"`
}

// argNames lists the JSON names of the fields of a that carry a value, in
// field order. It covers every field (a test checks it), so an op that takes
// no argument can refuse every other one through onlyArgs.
func (a JobArgs) argNames() []string {
	var n []string
	add := func(set bool, name string) {
		if set {
			n = append(n, name)
		}
	}
	add(a.Profile != "", "profile")
	add(a.Var != "", "var")
	add(a.Value != nil, "value")
	add(a.Vars != nil, "vars")
	add(a.Hosts != nil, "hosts")
	add(a.IP != "", "ip")
	add(a.Hostnames != nil, "hostnames")
	add(a.Group != "", "group")
	add(a.Enable != nil, "enable")
	add(a.DryRun, "dryRun")
	add(a.PlanID != "", "planId")
	add(a.Copy, "copy")
	add(a.RequestID != "", "requestId")
	add(a.PackageGroups != nil, "packageGroups")
	add(a.PackageNames != nil, "packageNames")
	add(a.RequestedBy != "", "requestedBy")
	add(a.Config != nil, "config")
	return n
}

// hasPackagesArgs reports whether a carries any package request argument.
func (a JobArgs) hasPackagesArgs() bool {
	return a.RequestID != "" || a.PackageGroups != nil || a.PackageNames != nil || a.RequestedBy != ""
}

// onlyArgs refuses every argument of op that allowed does not name.
func (a JobArgs) onlyArgs(op string, allowed ...string) error {
	for _, name := range a.argNames() {
		if !slices.Contains(allowed, name) {
			return fmt.Errorf("%s takes no %s", op, name)
		}
	}
	return nil
}

// Result is a child's answer to a Job.
type Result struct {
	OK        bool             `json:"ok"`
	Error     string           `json:"error,omitempty"`
	Code      string           `json:"code,omitempty"`
	NotFound  bool             `json:"notFound,omitempty"`
	Profiles  []string         `json:"profiles,omitempty"`
	Profile   *profile.Profile `json:"profile,omitempty"`
	Hosts     *HostsResult     `json:"hosts,omitempty"`
	Inventory *InventoryResult `json:"inventory,omitempty"`
	// Value carries the plain text of a revealed variable (OpReveal only).
	// It must never be logged or cached server-side.
	Value string `json:"value,omitempty"`
	// Dotfiles is the answer to a dotfiles.* operation (dotfiles_proto.go),
	// also on a plan_changed or stopped refusal. The hub validates it
	// (ValidateDotfilesResult) before anything else reads it.
	Dotfiles *DotfilesResult `json:"dotfiles,omitempty"`
	// Packages is the answer to a packages.* operation (phase F): the
	// options, or the request's id and state, or, with the unknown_package
	// refusal, the first requested name the catalog lacks. The hub drops it
	// from the answer to any other job.
	Packages *pkgrequest.Answer `json:"packages,omitempty"`
	// Config is the answer to a config.* operation (phase G). The hub checks
	// it (checkConfigAnswer) and drops it from the answer to any other job.
	Config *ConfigResult `json:"config,omitempty"`
}

// ConfigResult is a child's answer to config.attach or config.detach.
type ConfigResult struct {
	// Changed: the profile was written.
	Changed bool `json:"changed"`
	// SetBy is "local" or "parent" on an attach answer ("local" only for an
	// equal source the person set, left as it was), empty on detach.
	SetBy string `json:"setBy,omitempty"`
	// KeyState is "stored" or "missing" on an attach answer (from the login
	// record, never the credential store), empty on detach.
	KeyState string `json:"keyState,omitempty"`
	// NeedsAccept: the profile is RemoteWritten after the attach, so its
	// parent-set source fetches nothing until `envmgr config accept`.
	NeedsAccept bool `json:"needsAccept,omitempty"`
}

// Config answer values of ConfigResult.SetBy.
const (
	ConfigSetByLocal  = "local"
	ConfigSetByParent = "parent"
)

// HostsResult is the answer to a hosts.* operation.
type HostsResult struct {
	Path    string        `json:"path"` // the child's hosts file (informational)
	Groups  []hosts.Group `json:"groups,omitempty"`
	Changed bool          `json:"changed,omitempty"`
	Diff    string        `json:"diff,omitempty"`
	Backup  string        `json:"backup,omitempty"`
	Warning string        `json:"warning,omitempty"`
	// Applied lists the profiles applied before (hosts.unapply) or now
	// (hosts.apply-profile).
	Applied []string `json:"applied,omitempty"`
}

// IsHosts reports whether the op is a hosts.* operation.
func (j Job) IsHosts() bool { return strings.HasPrefix(j.Op, "hosts.") }

// IsDotfiles reports whether the op is a dotfiles.* operation.
func (j Job) IsDotfiles() bool { return strings.HasPrefix(j.Op, "dotfiles.") }

// IsPackages reports whether the op is a packages.* operation.
func (j Job) IsPackages() bool { return strings.HasPrefix(j.Op, "packages.") }

// IsConfig reports whether the op is a config.* operation.
func (j Job) IsConfig() bool { return strings.HasPrefix(j.Op, "config.") }

// Mutates reports whether the op needs the read-write role: it changes the
// child's store, hosts file or dotfiles, or is the first step of such a
// change. It is the role check only (hub ErrAgentReadOnly, child
// CodeReadOnly); whether a run changed anything is changesChild and
// resultChangedChild. A hosts dry run, an unlink dry run and dotfiles.plan
// still count (the hosts dry-run precedent), and so does packages.request (it
// stores a request that leads to an install); packages.options and
// packages.cancel do not.
func (j Job) Mutates() bool {
	switch j.Op {
	case OpPut, OpDelete, OpSet, OpUnset, OpHostsAdd, OpHostsRemove, OpHostsGroup, OpHostsApplyProfile, OpHostsUnapply,
		OpDotfilesPlan, OpDotfilesPull, OpDotfilesLink, OpDotfilesUnlink,
		OpPackagesRequest,
		OpConfigAttach, OpConfigDetach:
		return true
	}
	return false
}

// CheckVarWrite refuses a variable that a parent may not write on a child,
// beyond the name rules (profile.ValidVar): a name in envmgr's own ENVMGR_
// namespace (shell.Reserved, which every local write path refuses too), and a
// value with a NUL byte, which no shell can carry. Either would be stored and
// then make `envmgr use` and `run` refuse the whole profile on that machine.
// The child applies it in Validate; the hub's web handlers call it first to
// answer 400. The text names the variable, never the value.
func CheckVarWrite(name, value string) error {
	if shell.Reserved(name) {
		return fmt.Errorf("variable %q uses the reserved ENVMGR_ prefix", name)
	}
	if strings.IndexByte(value, 0) >= 0 {
		return fmt.Errorf("value of %q contains a NUL byte", name)
	}
	return nil
}

// checkVarWrites applies CheckVarWrite to every variable of a put, in name
// order so the refusal names the same variable every time.
func checkVarWrites(vars map[string]string) error {
	names := make([]string, 0, len(vars))
	for k := range vars {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		if err := CheckVarWrite(k, vars[k]); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks the op against the allow-list and every name.
func (j Job) Validate() error {
	a := j.Args
	needProfile := func() error {
		if !profile.ValidName(a.Profile) {
			return fmt.Errorf("invalid profile name %q", a.Profile)
		}
		return nil
	}
	needVar := func() error {
		if !profile.ValidVar(a.Var) {
			return fmt.Errorf("invalid variable name %q", a.Var)
		}
		return nil
	}
	needRequestID := func() error {
		if a.RequestID == "" {
			return fmt.Errorf("%s needs a request id", j.Op)
		}
		if !pkgrequest.ValidRequestID(a.RequestID) {
			return errors.New("invalid request id")
		}
		return nil
	}
	if a.Config != nil && takesNoConfig(j.Op) {
		return fmt.Errorf("%s takes no config", j.Op)
	}
	switch j.Op {
	case OpList:
		return nil
	case OpGet, OpDelete:
		return needProfile()
	case OpPut:
		if err := needProfile(); err != nil {
			return err
		}
		if err := (profile.Profile{Name: a.Profile, Vars: a.Vars, Hosts: a.Hosts}).Validate(); err != nil {
			return err
		}
		return checkVarWrites(a.Vars)
	case OpSet:
		if err := needProfile(); err != nil {
			return err
		}
		if a.Value == nil {
			return errors.New("missing value")
		}
		if err := needVar(); err != nil {
			return err
		}
		return CheckVarWrite(a.Var, *a.Value)
	case OpUnset:
		if err := needProfile(); err != nil {
			return err
		}
		return needVar()
	case OpHostsList:
		return nil
	case OpHostsAdd:
		if _, err := hosts.ParseIP(a.IP); err != nil {
			return err
		}
		if _, err := hosts.NormalizeHostnames(a.Hostnames); err != nil {
			return err
		}
		_, err := hosts.CheckGroup(a.Group)
		return err
	case OpHostsRemove:
		if len(a.Hostnames) != 1 {
			return errors.New("hosts.remove takes exactly one hostname")
		}
		if _, err := hosts.ValidHostname(a.Hostnames[0]); err != nil {
			return err
		}
		if a.Group != "" && !hosts.ValidGroup(a.Group) {
			return fmt.Errorf("invalid group name %q", a.Group)
		}
		return nil
	case OpHostsGroup:
		if !hosts.ValidGroup(a.Group) {
			return fmt.Errorf("invalid group name %q", a.Group)
		}
		// A profile group ("profile:<name>") is written only by hosts apply
		// and unapply, which a parent reaches through apply-profile and
		// unapply alone (session-only behind a TOTP re-check in the panel):
		// switching it off or on here would bypass them. The refusal is the
		// one every other edit of such a group gets (hosts.CheckGroup).
		if _, err := hosts.CheckGroup(a.Group); err != nil {
			return err
		}
		if a.Enable == nil {
			return errors.New("missing enable/disable")
		}
		return nil
	case OpHostsApplyProfile, OpHostsUnapply:
		if j.Op == OpHostsApplyProfile {
			if err := needProfile(); err != nil {
				return err
			}
		} else if a.Profile != "" {
			return errors.New("hosts.unapply takes no profile")
		}
		// Only the profile name travels: the child applies the entries of its
		// own profile, never hosts data sent over the network.
		if a.IP != "" || len(a.Hostnames) != 0 || a.Group != "" || a.Enable != nil || len(a.Hosts) != 0 || len(a.Vars) != 0 || a.Var != "" || a.Value != nil || a.PlanID != "" || a.Copy || a.hasPackagesArgs() {
			return fmt.Errorf("%s takes only a profile name and dryRun (the child uses its own profile)", j.Op)
		}
		return nil
	case OpInventory:
		// Inventory takes no arguments; it is read-only.
		if a.Profile != "" || a.IP != "" || len(a.Hostnames) != 0 || a.Group != "" || a.Enable != nil || len(a.Hosts) != 0 || len(a.Vars) != 0 || a.Var != "" || a.Value != nil || a.DryRun || a.PlanID != "" || a.Copy || a.hasPackagesArgs() {
			return fmt.Errorf("%s takes no arguments", j.Op)
		}
		return nil
	case OpReveal:
		if err := needProfile(); err != nil {
			return err
		}
		return needVar()
	// Dotfiles operations take only the arguments listed per op; nothing
	// names a path, a URL, a repository, a branch or an entry.
	case OpDotfilesStatus, OpDotfilesPull:
		return a.onlyArgs(j.Op)
	case OpDotfilesPlan:
		return a.onlyArgs(j.Op, "copy")
	case OpDotfilesLink:
		if err := a.onlyArgs(j.Op, "planId", "copy"); err != nil {
			return err
		}
		if a.PlanID == "" {
			return fmt.Errorf("%s needs a plan id", j.Op)
		}
		if !dotfiles.ValidPlanID(a.PlanID) {
			return errors.New("invalid plan id")
		}
		return nil
	case OpDotfilesUnlink:
		return a.onlyArgs(j.Op, "dryRun")
	// Package request operations take only the arguments listed per op:
	// names, a request id and who asked; nothing names a command, a manager,
	// a package file, a catalog, a repository, a path or a URL.
	case OpPackagesOptions:
		return a.onlyArgs(j.Op)
	case OpPackagesRequest:
		if err := a.onlyArgs(j.Op, "requestId", "packageGroups", "packageNames", "requestedBy"); err != nil {
			return err
		}
		if err := needRequestID(); err != nil {
			return err
		}
		if err := (pkgrequest.Spec{Groups: a.PackageGroups, Names: a.PackageNames}).Validate(); err != nil {
			return err
		}
		if a.RequestedBy == "" {
			return fmt.Errorf("%s needs requestedBy", j.Op)
		}
		if !pkgrequest.ValidRequestedBy(a.RequestedBy) {
			return errors.New("invalid requestedBy")
		}
		return nil
	case OpPackagesCancel:
		if err := a.onlyArgs(j.Op, "requestId"); err != nil {
			return err
		}
		return needRequestID()
	// Config-server source operations (phase G, section 4.7): attach takes a
	// profile and the target, detach a profile only.
	case OpConfigAttach:
		if err := a.onlyArgs(j.Op, "profile", "config"); err != nil {
			return err
		}
		if err := needProfile(); err != nil {
			return err
		}
		return validateConfigTarget(a.Config)
	case OpConfigDetach:
		if err := a.onlyArgs(j.Op, "profile"); err != nil {
			return err
		}
		return needProfile()
	}
	return fmt.Errorf("unknown operation %q", j.Op)
}

// takesNoConfig reports whether op is one of the ops that do not refuse
// JobArgs.Config through onlyArgs: they refuse it by this check.
func takesNoConfig(op string) bool {
	switch op {
	case OpList, OpGet, OpPut, OpDelete, OpSet, OpUnset, OpReveal, OpInventory,
		OpHostsList, OpHostsAdd, OpHostsRemove, OpHostsGroup, OpHostsApplyProfile, OpHostsUnapply:
		return true
	}
	return false
}

// validateConfigTarget is the attach rule for the target of config.attach:
// the strict URL grammar (configsrc.ValidAttachServer), app and env by the
// segment rule, and a valid profile.Source. These limits are the attach
// input's only; a source the person sets keeps the CLI's rules.
func validateConfigTarget(c *ConfigTarget) error {
	if c == nil {
		return errors.New("config.attach needs a config")
	}
	if err := configsrc.ValidAttachServer(c.Server); err != nil {
		return err
	}
	if !configsrc.ValidSegment(c.App) || !configsrc.ValidSegment(c.Env) {
		return errors.New("invalid config app or env")
	}
	return profile.Source{Type: profile.SourceConfigServer, Server: c.Server, App: c.App, Env: c.Env}.Validate()
}

// Target is what a child executes jobs against.
type Target struct {
	Store *profile.Store
	Role  Role
	Caps  []string
	// HostsFile is the child's own hosts file, resolved locally (never from
	// the network).
	HostsFile string
	// HostsHelper, when set, edits the hosts file for this agent, which runs
	// without administrator rights (hosts_helper.go). It is asked only after
	// the checks here, and repeats them.
	HostsHelper *HostsHelper

	// Allowance reports whether the person at this machine allowed the
	// child-local capability cap (one of LocalCaps) for the running binding:
	// it re-reads agent/parent.json for every job that needs one (dotfiles
	// jobs ask for CapDotfiles, packages jobs but cancel for CapPackages) and
	// needs the running credential plus an entry for cap in its allowances,
	// so an allowance for one cap never passes another. nil means not
	// allowed: every such job answers CodeNotGranted.
	Allowance func(cap string) (bool, error)
	// Privileged is true when the agent runs as root (Unix), elevated or as a
	// service (Windows): every dotfiles job, and packages.options and
	// packages.request, then answer CodePrivileged.
	Privileged bool
	// Dotfiles overrides the dotfiles service (tests). nil means
	// dotfiles.Service{Store: dotfiles.Store{Dir: Store.Dir}}, what `envmgr
	// dotfiles` builds; its Env is nil, so it reads os.Getenv.
	Dotfiles *dotfiles.Service
	// Packages is the agent's package request state (phase F): the planner,
	// the request store and the single planning slot. nil answers every
	// packages job CodePackagesUnavailable.
	Packages *PackagesState
	// BindingID is the binding id (pkgrequest.BindingIDOf) of the credential
	// the agent runs with; a stored request records it.
	BindingID string
}

// Execute runs an allow-listed profile job against store. Mutations are
// refused when role is not rw. Hosts jobs are refused (no grant).
func Execute(store *profile.Store, role Role, j Job) Result {
	return ExecuteJob(Target{Store: store, Role: role}, j)
}

// ExecuteJob is ExecuteJobContext with context.Background().
func ExecuteJob(t Target, j Job) Result {
	return ExecuteJobContext(context.Background(), t, j)
}

// ExecuteJobContext runs an allow-listed job against t. Mutations are refused
// when the role is not rw (CodeReadOnly); hosts jobs also need the CapHosts
// grant. Every job that names a profile with secret references (or one that
// exists but cannot be read) is refused with CodeSecretProfile; list still
// lists its name. Dotfiles jobs go to executeDotfiles (dotfiles_exec.go),
// which runs its own checks in order: the local allowance, the role, the
// privilege, the registered repository, the limits, then a deadline under
// ctx. Packages jobs go to executePackages (packages_exec.go), which plans
// at most and never installs. It never touches anything but the profile
// store, t.HostsFile's managed block, for a dotfiles job the registered
// repository and the destinations of its manifest, and for a packages job
// the request store.
func ExecuteJobContext(ctx context.Context, t Target, j Job) Result {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := j.Validate(); err != nil {
		if j.IsConfig() {
			return Result{Code: CodeInvalidRequest, Error: ConfigErrorText(CodeInvalidRequest)}
		}
		return Result{Error: err.Error()}
	}
	if j.IsConfig() {
		return executeConfig(ctx, t, j)
	}
	if j.IsDotfiles() {
		return executeDotfiles(ctx, t, j)
	}
	if j.IsPackages() {
		return executePackages(ctx, t, j)
	}
	if j.IsHosts() && !HasCap(t.Caps, CapHosts) {
		return Result{Error: "hosts editing was not granted to this parent (it needs an invite made with --allow-hosts)", Code: CodeNotGranted}
	}
	if j.Mutates() && t.Role != RoleReadWrite {
		return readOnlyRefusal()
	}
	if t.HostsHelper != nil && j.needsHostsHelper() {
		return t.HostsHelper.do(j)
	}
	if j.Op == OpHostsApplyProfile || j.Op == OpHostsUnapply {
		return executeApplyProfile(t, j)
	}
	if j.IsHosts() {
		return executeHosts(t, j)
	}
	if j.Op == OpInventory {
		homeDir := ""
		if t.Store != nil {
			homeDir = t.Store.Dir
		}
		return executeInventory(ctx, t, homeDir)
	}
	if j.Op == OpReveal {
		return executeReveal(t, j.Args.Profile, j.Args.Var)
	}
	if t.Store == nil {
		return Result{Error: "no profile store"}
	}
	switch j.Op {
	case OpList:
		names, err := t.Store.List()
		if err != nil {
			return profileFail(err)
		}
		return Result{OK: true, Profiles: names}
	case OpGet:
		return executeGet(t.Store, j.Args.Profile)
	}
	return underSecretGuard(t.Store, j.Args.Profile, func(l profile.Locked) Result {
		return executeProfileMutation(l, j)
	})
}

// readOnlyRefusal is the child's role refusal, for every op that Mutates.
func readOnlyRefusal() Result {
	return Result{Error: "this child is read-only for its parent", Code: CodeReadOnly}
}

func profileFail(err error) Result {
	if errors.Is(err, profile.ErrNotFound) {
		return Result{Error: "profile not found", NotFound: true}
	}
	return Result{Error: err.Error()}
}

// secretProfileRefusal is the answer for a profile a parent may not touch.
func secretProfileRefusal(name string) Result {
	return Result{Code: CodeSecretProfile, Error: fmt.Sprintf(
		"profile %q has secret references, so this child refuses to let its parent read or change it (manage it on the child)", name)}
}

// unreadableProfileRefusal fails closed: an existing profile that cannot be
// read might hold secret references. The cause stays on the child (it may
// name a reference).
func unreadableProfileRefusal(name string) Result {
	return Result{Code: CodeSecretProfile, Error: fmt.Sprintf(
		"profile %q exists on this child but cannot be read, so it might have secret references; refused (fix it on the child)", name)}
}

// secretGuard returns the refusal for name, or nil when a parent may act on
// it. A missing profile is allowed (the operation reports it, or creates it).
func secretGuard(l profile.Locked, name string) *Result {
	p, err := l.Get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return nil
	}
	if err != nil {
		r := unreadableProfileRefusal(name)
		return &r
	}
	if p.HasSecrets() {
		r := secretProfileRefusal(name)
		return &r
	}
	return nil
}

// underSecretGuard runs fn under the store lock after the guard, so a
// reference added locally cannot slip in between the check and the change.
func underSecretGuard(store *profile.Store, name string, fn func(l profile.Locked) Result) Result {
	var res Result
	err := store.WithLock(func(l profile.Locked) error {
		if refusal := secretGuard(l, name); refusal != nil {
			res = *refusal
			return nil
		}
		res = fn(l)
		return nil
	})
	if err != nil {
		return Result{Error: err.Error()}
	}
	return res
}

func executeGet(store *profile.Store, name string) Result {
	p, err := store.Get(name)
	if errors.Is(err, profile.ErrNotFound) {
		return profileFail(err)
	}
	if err != nil {
		return unreadableProfileRefusal(name)
	}
	if p.HasSecrets() {
		return secretProfileRefusal(name)
	}
	// The mark stays on this machine: it is not the parent's to know or keep
	// (pull marks its own copy), and a hub older than it would refuse the
	// unknown field.
	p.RemoteWritten = false
	p.SourceFromParent = false
	return Result{OK: true, Profile: &p}
}

// executeProfileMutation runs put, set, unset or delete. Every successful put,
// set and unset marks the profile RemoteWritten (the parent chose its values),
// so a secret reference is later refused there until the user accepts them
// (profile.RemoteWrittenError). Delete removes the file and the mark.
func executeProfileMutation(l profile.Locked, j Job) Result {
	a := j.Args
	var err error
	switch j.Op {
	case OpPut:
		err = putProfile(l, a)
	case OpDelete:
		err = l.Delete(a.Profile)
	case OpSet:
		err = l.SetVarFromRemote(a.Profile, a.Var, *a.Value)
	case OpUnset:
		err = l.UnsetVarFromRemote(a.Profile, a.Var)
	default:
		return Result{Error: fmt.Sprintf("unknown operation %q", j.Op)}
	}
	if err != nil {
		return profileFail(err)
	}
	return Result{OK: true}
}

// putProfile replaces a profile's variables with the job's. The profile is
// built here from the allowed fields, so a job cannot choose RemoteWritten
// (always set) or a config-server source (only config.attach sets one): an
// existing profile keeps its own source, and keeps its hosts entries when the
// job carries none (the panel and template push send variables only; the
// protocol cannot tell an empty list from none). A job with hosts entries
// replaces them, and a new profile is built from the job alone, as before.
// It runs under the store lock after the secret guard, so the profile read
// here has no secret references. The source keeps its SourceFromParent mark
// (only config.attach and config.detach change a source from a parent).
func putProfile(l profile.Locked, a JobArgs) error {
	p := profile.Profile{Name: a.Profile, Vars: copyVars(a.Vars), Hosts: a.Hosts, RemoteWritten: true}
	old, err := l.Get(a.Profile)
	switch {
	case errors.Is(err, profile.ErrNotFound):
	case err != nil:
		return err
	default:
		p.Source = old.Source
		p.SourceFromParent = old.SourceFromParent
		if len(a.Hosts) == 0 {
			p.Hosts = old.Hosts
		}
	}
	return l.Save(p)
}

// executeReveal returns the plain value of one variable in a non-reference
// profile. Reference profiles refuse entirely (defense in depth: the parent
// already checks, but a child must never leak a secret reference value).
func executeReveal(t Target, profileName, varName string) Result {
	if t.Store == nil {
		return Result{Error: "no profile store"}
	}
	p, err := t.Store.Get(profileName)
	if errors.Is(err, profile.ErrNotFound) {
		return Result{Error: "profile not found", NotFound: true}
	}
	if err != nil {
		return unreadableProfileRefusal(profileName)
	}
	if p.HasSecrets() {
		return secretProfileRefusal(profileName)
	}
	v, ok := p.Vars[varName]
	if !ok {
		return Result{Error: fmt.Sprintf("variable %q not found in profile %q", varName, profileName), NotFound: true}
	}
	return Result{OK: true, Value: v}
}

func copyVars(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// hostsFail maps a hosts error to a structured result.
func hostsFail(err error) Result {
	var pe *hosts.PermissionError
	var ce *hosts.CriticalNameError
	switch {
	case errors.As(err, &ce):
		return Result{Error: fmt.Sprintf("refusing to shadow the critical name %q: critical names (localhost, broadcasthost, ip6-*) cannot be set from a parent", ce.Name)}
	case errors.As(err, &pe):
		return Result{Code: CodePermissionDenied, Error: fmt.Sprintf(
			"the child cannot write its hosts file %s: permission denied; on the child run `envmgr agent start` from an administrator terminal (Windows), or `envmgr agent stop` and then `envmgr agent run` with sudo (Linux/macOS)", pe.Path)}
	case errors.Is(err, profile.ErrNotFound):
		return Result{Error: "profile not found on the child", NotFound: true}
	case errors.Is(err, hosts.ErrNotFound), errors.Is(err, hosts.ErrGroupNotFound):
		return Result{Error: err.Error(), NotFound: true}
	}
	return Result{Error: err.Error()}
}

// executeApplyProfile applies (or removes) a profile's hosts on the child
// with internal/hostsapply, the same code as `envmgr hosts apply`: the
// entries come from the child's own profile store, the file is the child's
// own hosts file, and the applied state goes to the child's envmgr home.
//
// Applying a profile with secret references is refused, dry run included:
// the answer would show that profile's hosts entries. Both operations replace
// or remove the applied profile's group, so they are also refused while that
// group (or the recorded applied profile) belongs to a profile with
// references (hostsGuard).
func executeApplyProfile(t Target, j Job) Result {
	if t.HostsFile == "" {
		return Result{Error: "this child has no hosts file configured"}
	}
	if t.Store == nil {
		return Result{Error: "no profile store"}
	}
	a := j.Args
	if j.Op == OpHostsApplyProfile {
		return underSecretGuard(t.Store, a.Profile, func(l profile.Locked) Result {
			// hostsapply only reads the store (Get takes no lock), so calling
			// it while holding the lock cannot deadlock.
			g := newHostsGuard(l, t.Store.Dir, true)
			ch, refusal := g.finish(hostsapply.ApplyGuarded(t.Store, t.HostsFile, a.Profile, a.DryRun, g.wrap))
			if refusal != nil {
				return *refusal
			}
			return Result{OK: true, Hosts: &HostsResult{Path: ch.Path, Changed: ch.Changed, Diff: ch.Diff, Backup: ch.Backup, Warning: ch.Warning, Applied: []string{a.Profile}}}
		})
	}
	var was []string
	ch, refusal := guardedHostsEdit(t, true, func(guard hostsapply.Guard) (hosts.Change, error) {
		ch, applied, err := hostsapply.UnapplyGuarded(t.Store.Dir, t.HostsFile, a.DryRun, guard)
		was = applied
		return ch, err
	})
	if refusal != nil {
		return *refusal
	}
	return Result{OK: true, Hosts: &HostsResult{Path: ch.Path, Changed: ch.Changed, Diff: ch.Diff, Backup: ch.Backup, Warning: ch.Warning, Applied: was}}
}

// executeHosts runs a validated, granted hosts job on the child's own file
// through internal/hosts (the same code as `envmgr hosts`). Critical names
// are always refused remotely (no --force over the network). Edits are
// refused when they would change the group of a profile with secret
// references, and their diff never shows that group's entries (hostsGuard).
// hosts.list shows the file as it is: it is world-readable.
func executeHosts(t Target, j Job) Result {
	path := t.HostsFile
	if path == "" {
		return Result{Error: "this child has no hosts file configured"}
	}
	f := hosts.NewFile(path)
	a := j.Args
	if j.Op == OpHostsList {
		doc, err := f.Read()
		if err != nil {
			return hostsFail(err)
		}
		return Result{OK: true, Hosts: &HostsResult{Path: path, Groups: doc.Groups}}
	}
	var fn func(*hosts.Doc) (bool, error)
	switch j.Op {
	case OpHostsAdd:
		fn = func(d *hosts.Doc) (bool, error) { return d.Add(a.IP, a.Hostnames, a.Group, false) }
	case OpHostsRemove:
		fn = func(d *hosts.Doc) (bool, error) { return d.Remove(a.Hostnames[0], a.Group) }
	case OpHostsGroup:
		fn = func(d *hosts.Doc) (bool, error) { return d.SetGroupEnabled(a.Group, *a.Enable) }
	default:
		return Result{Error: fmt.Sprintf("unknown operation %q", j.Op)}
	}
	ch, refusal := guardedHostsEdit(t, false, func(guard hostsapply.Guard) (hosts.Change, error) {
		if guard == nil {
			return f.Update(a.DryRun, fn)
		}
		return f.Update(a.DryRun, func(d *hosts.Doc) (bool, error) { return guard(d, fn) })
	})
	if refusal != nil {
		return *refusal
	}
	return Result{OK: true, Hosts: &HostsResult{Path: ch.Path, Changed: ch.Changed, Diff: ch.Diff, Backup: ch.Backup, Warning: ch.Warning}}
}

// ErrChildSecrets means a child answered with a profile holding secret
// references. A child is untrusted: accepting them would let it plant
// references (next to its own URL variables) in the parent's store.
var ErrChildSecrets = errors.New("the child answered with secret references; refused (references are only ever created by a local command)")

// CheckChildProfile checks a profile returned by a child before the parent
// shows or stores it: no secret references, and valid like a stored profile
// (which also refuses the secrets marker as a variable name). A remoteWritten
// value in the answer is accepted and means nothing: the parent decides it
// (`parent pull` always marks its copy).
func CheckChildProfile(p profile.Profile) error {
	if p.HasSecrets() {
		return ErrChildSecrets
	}
	return p.Validate()
}

// MaskedValue is shown instead of a secret value. It does not reveal length.
const MaskedValue = profile.MaskedValue

// WriteProfile prints a profile like `envmgr profile show`: sorted KEY=value
// lines (values masked unless reveal) and its hosts entries.
func WriteProfile(w io.Writer, p profile.Profile, reveal bool) error {
	return profile.Write(w, p, reveal, profile.SectionAll)
}

func discardLogger() *log.Logger { return log.New(io.Discard, "", 0) }
