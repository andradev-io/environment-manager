// Package pkgrequest is the shared contract of package requests (admin panel
// phase F, .claude/plans/admin-panel-phase-F.md): what a parent may ask a
// machine for (Spec), the planner the agent is given (Planner), what travels
// back (Options, Plan, RunResult, Answer, Report), the child's request store
// (Record, Store), the closed lists of states, reasons, plan statuses, result
// outcomes and managers, the limits, and the codes with their fixed texts
// (codes.go).
//
// The package is a leaf: it imports only internal/pkgid, internal/filelock
// and the standard library (decisions 24 and 43), so internal/remote, the
// tray, the TUI and the commands use it without reaching any package-manager
// code. Nothing here starts a process or opens a connection.
package pkgrequest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgid"
)

// ---------------------------------------------------------------------------
// What a parent asks for

// Spec is what a request asks for: groups of the machine's own package file,
// or built-in catalog names, never both. The names are the only input a
// parent gives; the machine maps them onto its own file and catalog
// (remoteplan.RequestFor), so no manager, package file, catalog, repository,
// path, URL or command crosses the network.
type Spec struct {
	Groups []string `json:"packageGroups,omitempty"`
	Names  []string `json:"packageNames,omitempty"`
}

// Validate checks s: exactly one of Groups and Names (a non-nil empty list
// counts as given), 1 to MaxRequestGroups groups or 1 to MaxRequestNames
// names, each pkgid.ValidName, no name twice. Its errors name the field and
// the position, never the value.
func (s Spec) Validate() error {
	switch {
	case s.Groups != nil && s.Names != nil:
		return errors.New("a request takes packageGroups or packageNames, not both")
	case s.Groups != nil:
		return checkNames("packageGroups", s.Groups, MaxRequestGroups)
	case s.Names != nil:
		return checkNames("packageNames", s.Names, MaxRequestNames)
	}
	return errors.New("a request needs packageGroups or packageNames")
}

func checkNames(field string, names []string, max int) error {
	if len(names) == 0 || len(names) > max {
		return fmt.Errorf("%s takes 1 to %d names", field, max)
	}
	seen := make(map[string]bool, len(names))
	for i, n := range names {
		if !pkgid.ValidName(n) {
			return fmt.Errorf("%s[%d] is not a valid name: use 1-64 lower-case letters, digits, '.', '_' and '-', starting and ending with a letter or digit", field, i)
		}
		if seen[n] {
			return fmt.Errorf("%s[%d] repeats an earlier name", field, i)
		}
		seen[n] = true
	}
	return nil
}

// ---------------------------------------------------------------------------
// Ids and who asked

// ValidRequestID reports whether s has a request id's form: 32 lower-case hex
// digits (16 random bytes the hub made).
func ValidRequestID(s string) bool { return isLowerHex(s, 32) }

// ValidPlanID reports whether s has a plan id's form: 64 lower-case hex
// digits (the engine's Prepared.ID).
func ValidPlanID(s string) bool { return isLowerHex(s, 64) }

// ValidBindingID reports whether s has a binding id's form: 16 lower-case hex
// digits (BindingIDOf).
func ValidBindingID(s string) bool { return isLowerHex(s, 16) }

// BindingIDOf is the binding id of a binding credential: the first 16 hex
// digits of SHA-256 over it. A record stores it, never the credential, so a
// request is tied to the binding (the parent) it came through.
func BindingIDOf(credential string) string {
	sum := sha256.Sum256([]byte(credential))
	return hex.EncodeToString(sum[:])[:16]
}

func isLowerHex(s string, n int) bool {
	if len(s) != n {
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

// RequestedByAdmin is the requestedBy of a request a session sent;
// RequestedByTokenPrefix starts that of a request a token drafted
// ("token:<name>").
const (
	RequestedByAdmin       = "admin"
	RequestedByTokenPrefix = "token:"
)

// maxTokenNameLen is the longest API token name (admin.ValidateTokenName).
const maxTokenNameLen = 64

// ValidRequestedBy reports whether s names who asked: "admin", or "token:"
// and a token name under the admin.ValidateTokenName rules (1-64 ASCII
// letters, digits, '.', '_' and '-', starting with a letter or digit; a test
// pins the two rules together). The person at the machine sees it escaped
// (prompt.Printable).
func ValidRequestedBy(s string) bool {
	if s == RequestedByAdmin {
		return true
	}
	name, ok := strings.CutPrefix(s, RequestedByTokenPrefix)
	return ok && validTokenName(name)
}

// RequestedByToken is the requestedBy of a request drafted by the token name.
func RequestedByToken(name string) string { return RequestedByTokenPrefix + name }

func validTokenName(name string) bool {
	if name == "" || len(name) > maxTokenNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if alnum || i > 0 && (c == '.' || c == '_' || c == '-') {
			continue
		}
		return false
	}
	return true
}

// ---------------------------------------------------------------------------
// States and reasons (section 3)

// The child states, a closed list. The child is the authority on them; the
// hub's mirror moves only on the child's reports.
const (
	StatePlanning         = "planning"          // stored; the agent computes the plan
	StateAwaitingApproval = "awaiting_approval" // plan stored; waits for `envmgr packages pending approve`
	StateRunning          = "running"           // a person approved it in a terminal; the install runs
	StateFinished         = "finished"          // final
	StateFailed           = "failed"            // final
	StateRejected         = "rejected"          // final: a person answered no
	StateExpired          = "expired"           // final: 24 hours passed since the child stored it
	StateCancelled        = "cancelled"         // final
	StatePlanChanged      = "plan_changed"      // final: the plan id differed at approval; nothing ran
)

// The hub-only states, before the child has the request: a draft an API
// token made (held), and a request the hub is relaying (requested).
const (
	StateHeld      = "held"
	StateRequested = "requested"
)

// States lists the child states in the order of section 3. internal/webhooks
// keeps a copy (a test there pins it to this list).
var States = []string{
	StatePlanning, StateAwaitingApproval, StateRunning,
	StateFinished, StateFailed, StateRejected, StateExpired, StateCancelled, StatePlanChanged,
}

// HubOnlyStates lists the states only the hub's mirror has.
var HubOnlyStates = []string{StateHeld, StateRequested}

// IsState reports whether s is a child state (States).
func IsState(s string) bool { return slices.Contains(States, s) }

// IsOpen reports whether a child record in state s is open: planning,
// awaiting_approval or running. One open request per machine. (On the hub,
// requested is open too; held is not.)
func IsOpen(s string) bool {
	return s == StatePlanning || s == StateAwaitingApproval || s == StateRunning
}

// IsFinal reports whether s is a final child state: it has no next state.
func IsFinal(s string) bool { return IsState(s) && !IsOpen(s) }

// The reasons, one per final record. Each has one fixed text (ErrorText).
const (
	// finished
	ReasonNeedsPerson      = "needs_person"       // after a run (exit 3), or a plan with no step and an item for a person
	ReasonNothingToInstall = "nothing_to_install" // no run: no step, every item present or skipped

	// failed, with no run
	ReasonPlanTimeout     = "plan_timeout"
	ReasonPlanFailed      = "plan_failed"
	ReasonPlanTooLarge    = "plan_too_large"
	ReasonPlanInterrupted = "plan_interrupted" // a planning record found at agent start
	ReasonNeedsReview     = "needs_review"     // the package file gained an origin line between Check and Plan
	ReasonCheckFailed     = "check_failed"     // no step, and a decided item failed its check

	// failed, after a run
	ReasonInstallFailed  = "install_failed"  // exit 1
	ReasonInterrupted    = "interrupted"     // exit 130
	ReasonStoppedUnknown = "stopped_unknown" // a running record whose run lock is free

	// cancelled
	ReasonByParent       = "by_parent"
	ReasonGrantRemoved   = "grant_removed"
	ReasonBindingChanged = "binding_changed"
	ReasonRevoked        = "revoked"
	ReasonLeft           = "left"

	// hub-final only, never stored on the child: a held draft whose token
	// was revoked, expired or deleted, and a request the machine says it does
	// not have (a cancel answered unknown_request).
	ReasonTokenRevoked = "token_revoked"
	ReasonNotAtMachine = "not_at_machine"
)

// Reasons lists every reason, the hub-only ones (HubOnlyReasons) included.
var Reasons = []string{
	ReasonNeedsPerson, ReasonNothingToInstall,
	ReasonPlanTimeout, ReasonPlanFailed, ReasonPlanTooLarge, ReasonPlanInterrupted, ReasonNeedsReview, ReasonCheckFailed,
	ReasonInstallFailed, ReasonInterrupted, ReasonStoppedUnknown,
	ReasonByParent, ReasonGrantRemoved, ReasonBindingChanged, ReasonRevoked, ReasonLeft,
	ReasonTokenRevoked, ReasonNotAtMachine,
}

// HubOnlyReasons are the reasons only the hub's mirror records.
var HubOnlyReasons = []string{ReasonTokenRevoked, ReasonNotAtMachine}

// ReasonsByState lists the reasons a child record may carry in each state
// ("" is no reason). Open states, rejected, expired and plan_changed carry
// none. Whether a person approved (Report.Approved) further splits finished
// and failed; ValidateReport applies that rule.
var ReasonsByState = map[string][]string{
	StatePlanning:         {""},
	StateAwaitingApproval: {""},
	StateRunning:          {""},
	StateFinished:         {"", ReasonNeedsPerson, ReasonNothingToInstall},
	StateFailed: {
		ReasonPlanTimeout, ReasonPlanFailed, ReasonPlanTooLarge, ReasonPlanInterrupted, ReasonNeedsReview, ReasonCheckFailed,
		ReasonInstallFailed, ReasonInterrupted, ReasonStoppedUnknown,
	},
	StateRejected:    {""},
	StateExpired:     {""},
	StateCancelled:   {ReasonByParent, ReasonGrantRemoved, ReasonBindingChanged, ReasonRevoked, ReasonLeft},
	StatePlanChanged: {""},
}

// ---------------------------------------------------------------------------
// Plan statuses, result outcomes and managers (section 8)

// The status of a plan item, from the engine's decisions after its queries:
// install (the item has an install step), or what Prepare decided.
const (
	StatusInstall     = "install"
	StatusPresent     = "present"
	StatusNeedsPerson = "needs_person"
	StatusFailed      = "failed"
	StatusSkipped     = "skipped"
)

// PlanStatuses lists the plan item statuses. The plan statuses manual,
// blocked and unknown never appear: the engine decides them as needs a
// person or failed.
var PlanStatuses = []string{StatusInstall, StatusPresent, StatusNeedsPerson, StatusFailed, StatusSkipped}

// The outcome of a result item after an approved run.
const (
	OutcomeInstalled   = "installed"
	OutcomePresent     = "present"
	OutcomeFailed      = "failed"
	OutcomeNeedsPerson = "needs_person"
	OutcomeSkipped     = "skipped"
	OutcomeNotRun      = "not_run"
	OutcomeInterrupted = "interrupted"
)

// Outcomes lists the result item outcomes.
var Outcomes = []string{OutcomeInstalled, OutcomePresent, OutcomeFailed, OutcomeNeedsPerson, OutcomeSkipped, OutcomeNotRun, OutcomeInterrupted}

// Managers is the closed list of package managers internal/platform detects
// (pkgid.All, in its order), copied here so a report can be checked without
// the package code; tests pin it to pkgid.All and to the planner's managers.
var Managers = []string{"apt", "dnf", "pacman", "brew", "brew-cask", "winget", "scoop", "choco", "nix", "flatpak"}

// ---------------------------------------------------------------------------
// Limits (sections 3, 4, 7, 8 and 11)

const (
	MaxRequestGroups  = 16        // groups in one request
	MaxRequestNames   = 32        // catalog names in one request
	MaxOptionGroups   = 100       // groups in an options answer (pkgfile.MaxGroups; a remoteplan test pins it)
	MaxCatalogNames   = 500       // catalog names in an options answer
	MaxOptionItems    = 1000      // items of one group in an options answer (pkgfile.MaxItems, the most a valid file holds; a remote test pins it)
	MaxPlanItems      = 500       // items in a plan or a result
	MaxPlanSteps      = 1000      // steps of a plan
	MaxStringBytes    = 256       // any string of an answer or a report
	MaxReportBytes    = 512 << 10 // a report body
	MaxPerDay         = 20        // requests stored by a child, or sent to a machine by the hub, in any RateWindow
	MaxHeldDrafts     = 5         // held drafts per machine on the hub
	MaxDraftsPerToken = 20        // drafts one API token creates in any RateWindow
	MaxFinalRecords   = 50        // final records kept per store (child) or machine (hub mirror)
	MaxListed         = 50        // requests per machine in an API list
)

const (
	Expiry         = 24 * time.Hour      // from the child's receipt; a running record never expires
	OverdueAfter   = 25 * time.Hour      // a hub record with no news this long is overdue (no longer open on the hub)
	RateWindow     = 24 * time.Hour      // the window of MaxPerDay and MaxDraftsPerToken
	FinalRetention = 30 * 24 * time.Hour // final records are kept this long (and at most MaxFinalRecords)
	PlanDeadline   = 3 * time.Minute     // the agent's planning context
	StoreLockWait  = 2 * time.Second     // how long a writer retries the store lock
	RunLockWait    = 2 * time.Second     // how long `pending approve` retries the run lock
	ReportEvery    = 5 * time.Second     // the report loop's scan
)

// ---------------------------------------------------------------------------
// What travels back

// Options is the answer to packages.options: the groups of the machine's
// package file and the names of its built-in catalog. A larger answer than
// the limits (MaxOptionGroups, MaxOptionItems, MaxCatalogNames) is refused
// on the machine with plan_too_large, never cut.
type Options struct {
	File    OptionsFile    `json:"file"`
	Catalog OptionsCatalog `json:"catalog"`
}

// OptionsFile describes the machine's package file: Found is false when it
// has none; Invalid is true for a file that does not parse; NeedsReview is
// true for someone else's file, which no request can use (decision 9).
// Groups are listed only for a valid file.
type OptionsFile struct {
	Found       bool          `json:"found"`
	Invalid     bool          `json:"invalid"`
	NeedsReview bool          `json:"needsReview"`
	Groups      []OptionGroup `json:"groups,omitempty"`
}

// OptionGroup is one group of the package file and how many items it lists.
type OptionGroup struct {
	Name  string `json:"name"`
	Items int    `json:"items"`
}

// OptionsCatalog is the machine's built-in catalog: its id, its revision and
// its package names.
type OptionsCatalog struct {
	ID       string   `json:"id"`
	Revision int64    `json:"revision"`
	Names    []string `json:"names,omitempty"`
}

// Plan is the summary of the plan a machine computed (section 8): the plan
// id, one item per entry in plan order as the engine decided it after its
// queries, and the steps. It never carries a command line, an environment, a
// note, a reason, a path, a URL, the package file's hash or its origin
// (decision 8): the full review is shown only on the machine.
type Plan struct {
	PlanID string     `json:"planId"`
	Items  []PlanItem `json:"items"`
	Steps  PlanSteps  `json:"steps"`
}

// PlanItem is one entry of a plan summary. Manager, ID and Bucket come from
// the item's install step, or, for a decided item (present, needs_person,
// failed, skipped), from the source the plan had chosen for it: a present
// item names that source only when its manager found it installed, and an
// item the plan chose no source for (a binary found on PATH, a manual,
// blocked, skipped or unknown entry) names none. Either all three are empty,
// or Manager is one of Managers with an ID valid for it (pkgid.CheckID) and,
// on a scoop item only, a Bucket (pkgid.CheckBucket). Elevated and Sudo mark
// an install step that runs as root through sudo, both or neither (Unix
// only; a remote plan on Windows never has one), and decided items carry
// neither.
type PlanItem struct {
	Name     string `json:"name"`
	Status   string `json:"status"`
	Manager  string `json:"manager"`
	ID       string `json:"id"`
	Bucket   string `json:"bucket"`
	Elevated bool   `json:"elevated"`
	Sudo     bool   `json:"sudo"`
}

// PlanSteps counts the steps of a plan: the installs, and whether a sudo
// validation, a manager refresh and a sudo drop run.
type PlanSteps struct {
	Install      int  `json:"install"`
	SudoValidate bool `json:"sudoValidate"`
	Refresh      bool `json:"refresh"`
	SudoDrop     bool `json:"sudoDrop"`
}

// Empty reports whether a plan with these steps runs nothing: nobody can
// approve it, so its record is decided at once (ZeroStepDecision).
func (s PlanSteps) Empty() bool {
	return s.Install == 0 && !s.SudoValidate && !s.Refresh && !s.SudoDrop
}

// ZeroStepDecision decides a plan with no step (section 4, "Zero steps") the
// way the engine's Report.ExitCode orders outcomes: any failed item gives
// failed (check_failed); else any item for a person gives finished
// (needs_person); else (every item present or skipped) finished
// (nothing_to_install). ok is false for a plan with a step, or with an item
// that has an install status: it waits for approval.
func (p Plan) ZeroStepDecision() (state, reason string, ok bool) {
	if !p.Steps.Empty() {
		return "", "", false
	}
	failed, person := false, false
	for _, it := range p.Items {
		switch it.Status {
		case StatusInstall:
			return "", "", false
		case StatusFailed:
			failed = true
		case StatusNeedsPerson:
			person = true
		}
	}
	switch {
	case failed:
		return StateFailed, ReasonCheckFailed, true
	case person:
		return StateFinished, ReasonNeedsPerson, true
	}
	return StateFinished, ReasonNothingToInstall, true
}

// RunResult is the summary of an approved run: the report's exit code (0, 1,
// 3 or 130), whether a reboot or a new shell is needed, and one item per
// package.
type RunResult struct {
	ExitCode int          `json:"exitCode"`
	Reboot   bool         `json:"reboot"`
	NewShell bool         `json:"newShell"`
	Items    []ResultItem `json:"items"`
}

// ResultItem is one package's outcome after the run.
type ResultItem struct {
	Name     string `json:"name"`
	Outcome  string `json:"outcome"`
	Manager  string `json:"manager"`
	Elevated bool   `json:"elevated"`
}

// Answer is a machine's answer to a packages job (remote.Result.Packages):
// the options (packages.options); the request's id and state
// (packages.request and packages.cancel, also with the request_final
// refusal); or, with the unknown_package refusal, the first requested name
// the built-in catalog lacks (Name). The code itself is remote.Result.Code.
// The hub checks it before anything reads it and keeps Name only when it is
// one of the request's names.
type Answer struct {
	Options   *Options `json:"options,omitempty"`
	RequestID string   `json:"requestId,omitempty"`
	State     string   `json:"state,omitempty"`
	Name      string   `json:"name,omitempty"`
}

// Report is one POST /v1/agent/packages/report: a record's current state
// (section 8). Approved is true once the record reached running, and on every
// later report of it. A report carries no time: the hub keeps its own.
type Report struct {
	RequestID string     `json:"requestId"`
	Rev       int64      `json:"rev"`
	State     string     `json:"state"`
	Reason    string     `json:"reason"`
	Approved  bool       `json:"approved"`
	Plan      *Plan      `json:"plan,omitempty"`
	Result    *RunResult `json:"result,omitempty"`
}

// Record is one request in the child's store (<agent dir>/
// package-requests.json, section 11). Rev grows with every change;
// ReportedRev is the last rev the hub took (204); PlannedRev is the rev that
// stored the plan, which the hub must have taken before an approval
// (decision 13); ReportRefused stops resending after the hub refused it. The
// times are the child's clock and never leave the machine.
type Record struct {
	ID            string     `json:"id"`
	BindingID     string     `json:"bindingId"`
	Rev           int64      `json:"rev"`
	ReportedRev   int64      `json:"reportedRev"`
	PlannedRev    int64      `json:"plannedRev"`
	ReportRefused bool       `json:"reportRefused"`
	State         string     `json:"state"`
	Reason        string     `json:"reason"`
	Spec          Spec       `json:"spec"`
	RequestedBy   string     `json:"requestedBy"`
	ReceivedAt    time.Time  `json:"receivedAt"`
	ExpiresAt     time.Time  `json:"expiresAt"`
	PlannedAt     time.Time  `json:"plannedAt,omitzero"`
	ApprovedAt    time.Time  `json:"approvedAt,omitzero"`
	FinishedAt    time.Time  `json:"finishedAt,omitzero"`
	Plan          *Plan      `json:"plan,omitempty"`
	Result        *RunResult `json:"result,omitempty"`
}

// Report is what the report loop sends for r: its id, rev, state, reason,
// whether a person approved it (ApprovedAt set), its plan and its result.
// Nothing else of the record leaves the machine (no time, binding id, spec or
// requestedBy).
func (r Record) Report() Report {
	return Report{
		RequestID: r.ID,
		Rev:       r.Rev,
		State:     r.State,
		Reason:    r.Reason,
		Approved:  !r.ApprovedAt.IsZero(),
		Plan:      r.Plan,
		Result:    r.Result,
	}
}

// ---------------------------------------------------------------------------
// The planner

// Planner computes, on the machine, what a request would install, and never
// installs anything. internal/remote holds the one the agent uses
// (remote.PackagesPlanner, set by commands/envmgr/packages_planner.go); the
// implementation is internal/packages/remoteplan.
type Planner interface {
	// Options lists the package file's groups and the built-in catalog. No process.
	Options(ctx context.Context) (Options, error)
	// Check runs PlanBasis for s: no process, no write. It returns a *Refusal with a code.
	Check(ctx context.Context, s Spec) error
	// Plan runs Host.Prepare with PlanOnly for s (the engine then refuses every
	// Attach). A *Refusal carries needs_review or plan_too_large; any other
	// error makes the record failed (plan_failed), and ctx's deadline
	// plan_timeout.
	Plan(ctx context.Context, s Spec) (Plan, error)
}

// Refusal is a planner's refusal of a spec: one of the check codes
// (no_package_file, file_invalid, unknown_group, unknown_package,
// needs_review, plan_too_large) and, for unknown_package, the first
// requested name the built-in catalog lacks. Its text is the code's fixed
// text, never the planner's.
type Refusal struct {
	Code string
	Name string
}

func (r *Refusal) Error() string { return ErrorText(r.Code) }
