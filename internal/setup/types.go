// Package setup is the core of the setup wizard (`envmgr setup`): the step
// interface the steps implement (internal/setup/steps), the registry that
// orders them, the runner that detects, previews, asks and runs them, the
// askers (a person at a terminal, --yes, --plan), the report and the setup
// lock. The command (commands/envmgr/setup) only parses flags and calls Run.
//
// The contract, in short: Detect reads real state and writes nothing; Prepare
// may ask questions and run read-only queries and returns an Operation (or
// nil when there is nothing to do); the runner prints the Operation's Preview,
// asks its Confirmation and calls Run only after a yes, from a person in an
// attended run. A failed step never stops the others. Plan
// .claude/plans/phase-3-setup-wizard.md, sections 2, 3.6, 4 and 7.
package setup

import (
	"context"
	"errors"
	"io"
	"os"

	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// ID names a step; it is what --step and --skip take.
type ID string

// All ids are declared here. After may name a declared id with no registered
// step (ignored); an undeclared id is a registry error.
const (
	IDCheck    ID = "check"
	IDDotfiles ID = "dotfiles"
	IDPackages ID = "packages" // registered by phase 5
	IDSecrets  ID = "secrets"  // After: dotfiles, packages
	IDLink     ID = "link"     // After: dotfiles, secrets
	IDProfiles ID = "profiles" // After: link
	IDHook     ID = "hook"     // After: profiles
)

// State is what Detect found for a step.
type State int

const (
	StateTodo          State = iota
	StateDone                // in place
	StatePartial             // some of it is in place, or something is damaged
	StateBlocked             // a real obstacle: counts as needs a person
	StateNotApplicable       // nothing to work on
	StateUnknown             // could not tell; never treated as done
)

func (s State) String() string {
	switch s {
	case StateTodo:
		return "to do"
	case StateDone:
		return "done"
	case StatePartial:
		return "partial"
	case StateBlocked:
		return "blocked"
	case StateNotApplicable:
		return "not needed"
	case StateUnknown:
		return "unknown"
	default:
		return "unknown"
	}
}

// Finding is one detected fact of a step.
type Finding struct {
	State  State
	Item   string // a path, shell, profile or tool
	Detail string
	Fix    string // next command or manual instruction
}

// Status is what Detect returns.
type Status struct {
	State    State
	Summary  string
	Findings []Finding
}

// Action is one line of a preview; at most one external process.
type Action struct {
	Summary string
	Command []string // equivalent envmgr command, redacted; nil only for manual text
	// Runs is the argv of the external program that will really run, as it
	// will be executed (a sudo prefix included). Only credentials, and the
	// clone URL given to gopass, are replaced. nil when envmgr does the work
	// itself.
	Runs           []string
	Elevated       bool // runs with admin or root rights, needed or inherited
	NeedsElevation bool // cannot be done without them
	Network        bool
	Backups        []string // what will be moved aside
}

// Leftover is something a person has to do, with the command when there is one.
type Leftover struct{ Text, Command string }

// RestartKind says what has to be restarted to see a change.
type RestartKind int

const (
	RestartShell    RestartKind = iota // a shell profile file changed
	RestartTerminal                    // PATH changed
	RestartReboot
)

// Restart is a reason, from this run, to start something again.
type Restart struct {
	Kind   RestartKind
	Reason string
	Tools  []string // installed in this run and not found on this process's PATH
}

// Outcome is how a step ended in this run.
type Outcome int

const (
	Done Outcome = iota
	AlreadyDone
	Skipped
	Failed
	NeedsPerson
	Interrupted
	// NotNeeded: Detect found nothing to work on (StateNotApplicable). Added
	// by the runner; a step's Run never returns it. Counts as exit code 0.
	NotNeeded
)

func (o Outcome) String() string {
	switch o {
	case Done:
		return "done"
	case AlreadyDone:
		return "already done"
	case Skipped:
		return "skipped"
	case Failed:
		return "failed"
	case NeedsPerson:
		return "needs a person"
	case Interrupted:
		return "interrupted"
	case NotNeeded:
		return "not needed"
	default:
		return "unknown"
	}
}

// Result is what Operation.Run returns. An Outcome that is not declared above
// is a failure. Err with Done or AlreadyDone is a failure; Err with Skipped
// is a failure unless it is ErrSkip, or ErrQuit (which stops the run).
type Result struct {
	Outcome   Outcome
	Changed   []string
	Leftovers []Leftover
	Restarts  []Restart
	Err       error
}

// ErrSkip is returned by Prepare (or an Asker) when the step is skipped: by
// choice, or unattended and not requested. It is not a failure.
var ErrSkip = errors.New("skipped")

// ErrQuit is returned by an Asker when the person chose to quit (q) or input
// ended at a question. The runner stops: this step and the ones left count as
// skipped by choice. Steps return it unchanged (or wrapped with %w).
var ErrQuit = errors.New("quit")

// ErrAlreadyDone is returned by Prepare when its own read-only queries found
// that nothing is left to do although Detect, which may not run them, could
// not tell (a package installed by a manager whose program is not on PATH).
// The runner reports the step "already done". It is not a failure.
var ErrAlreadyDone = errors.New("already done")

// PersonNeeded: Prepare has nothing it may run, and a person must act. An
// Asker returns it for a question it may not answer.
type PersonNeeded struct {
	Reason    string
	Leftovers []Leftover
}

func (e *PersonNeeded) Error() string {
	if e.Reason == "" {
		return "needs a person"
	}
	return "needs a person: " + e.Reason
}

// Step is one part of the wizard.
type Step interface {
	ID() ID
	Title() string
	After() []ID // ordering only; the registry sorts and rejects cycles
	// Detect reads real state. No writes, prompts, network or decryption.
	// When Env.ProgramsNotAllowed is set it runs no program found through
	// PATH or in a user-writable folder and reports those states unknown.
	Detect(ctx context.Context, env *Env) (Status, error)
	// Prepare may ask questions and run read-only queries; it writes nothing.
	// A nil Operation with a nil error means there is nothing to do: the
	// runner reports "already done" when st.State is StateDone and "needs a
	// person" otherwise (return *PersonNeeded with leftovers to say why).
	// ErrSkip, ErrQuit and *PersonNeeded are not failures.
	Prepare(ctx context.Context, env *Env, st Status, ask Asker) (Operation, error)
}

// ProgramUser is implemented by a step whose Detect or Prepare runs programs
// found through PATH or in a user-writable folder (git, gopass). In an
// elevated Windows process the runner asks one question listing them all
// before the first Detect (section 7) and sets Env.ProgramsNotAllowed when
// the answer is no.
type ProgramUser interface {
	Programs() []string
}

// Operation is what Prepare returns: a previewed change.
type Operation interface {
	// Preview lists the actions in the order Run does them, at least one
	// (nothing to do is a nil Operation); an operation with elevated actions
	// puts them first, and each elevated action sets Runs unless the process
	// itself is elevated (Env.ProcessElevated). The runner fails the step,
	// asking and running nothing, otherwise. A typed-nil Operation fails too.
	Preview() []Action
	// Confirmation is the question the runner asks after the preview. Its
	// Unattended field says whether --yes may answer it. In an attended run
	// Run is called only after a person said yes (phase 5 records approvals
	// on that basis).
	Confirmation() Question
	// Run applies the preview and nothing else. It re-checks what the preview
	// relied on and fails, writing nothing for that item, if it changed.
	// Cancelled ctx: start nothing more and return Interrupted. It never
	// kills a running installer.
	Run(ctx context.Context, term IO) Result
}

// Closer is implemented by an Operation that holds something between Prepare
// and Run (the Packages step holds the package install lock, so that what was
// queried for the preview is what runs). The runner calls Close exactly once
// when it is done with the operation: after Run returned, or when Run is not
// called (a "no", --plan, --yes that may not answer, an interrupt, a preview
// the runner refused).
type Closer interface {
	Close() error
}

// IO is the terminal of a running operation.
type IO struct {
	// In is envmgr's own stdin file, so that sudo, git, gopass and package
	// managers can prompt. nil when Unattended: children get the null device.
	In *os.File
	// Out and Err: in production both are the os.Stderr *os.File itself,
	// never wrapped (children see a terminal when it is one) and never
	// envmgr's stdout. Interfaces only so that tests can capture them.
	Out, Err   io.Writer
	Unattended bool
	// Hold marks a child that must not be interrupted. Until release is
	// called, a second Ctrl-C does not end envmgr. The runner releases every
	// hold of an operation when its Run returns.
	Hold func(reason string) (release func())
}

// Question is one thing the wizard may ask.
type Question struct {
	ID   string // stable, e.g. "dotfiles.source"; flags answer by ID
	Text string
	// Unattended says --yes may answer yes: the change was requested by flag
	// and loses nothing.
	Unattended bool
}

// Choice is one menu entry. The keys "q" and "quit" are reserved for quit; a
// menu using them (or a key with a comma, space or tab) is an error from
// every asker.
type Choice struct{ Key, Label string }

// Asker answers questions: a person at the terminal, the flags under --yes,
// or the flags only under --plan. Errors: ErrQuit (stop the run), ErrSkip
// (skip the step), *PersonNeeded (may not be answered here), ctx.Err().
type Asker interface {
	Confirm(ctx context.Context, q Question) (bool, error) // default is always no
	Choose(ctx context.Context, q Question, c []Choice) (string, error)
	ChooseMany(ctx context.Context, q Question, c []Choice) ([]string, error)
	Input(ctx context.Context, q Question, def string, valid func(string) error) (string, error)
	Secret(ctx context.Context, q Question) (string, error)
}

// SecretReader reads hidden input (an API key) at the terminal. The setup
// command wires internal/prompt's hidden reader, built on the same
// prompt.Reader as the questions (Options.Input); a nil SecretReader makes
// every Secret question need a person. An answer it cannot read hidden
// (prompt.ErrCannotHide: not a terminal, mintty) needs a person too.
type SecretReader interface {
	ReadSecret(ctx context.Context, text string) (string, error)
}

// Noter is implemented by an asker that can show the person a line of
// information that is not a question (the terminal asker): why an offer was
// refused, what was already in place. Steps call it through a type assertion
// in Prepare; askers that do not implement it (--yes, --plan) show nothing.
type Noter interface {
	Note(text string)
}

// Env is what every step sees.
type Env struct {
	Machine    platform.Machine
	Home       string // dotfiles "~"
	Store      *profile.Store
	HookEnv    hook.Env // injectable
	Environ    []string
	Inputs     Inputs
	Unattended bool      // --yes; Prepare needs it (phase 5 builds argv from it)
	PlanOnly   bool      // --plan; Run is never called
	Restarts   []Restart // from the steps that already ran in this run
	// NewDotfilesSource: this run registered or cloned the repository.
	NewDotfilesSource bool
	AllowElevated     bool            // --allow-elevated
	Secrets           secretcheck.Env // phase 2; tests inject a fake Gopass
	// ProgramsNotAllowed is set by the runner in an elevated Windows process
	// when nobody allowed programs found through PATH or in user-writable
	// folders to run as administrator (section 7). Steps then run none of
	// them, in Detect and Prepare, and report those states as "unknown: not
	// checked as administrator".
	ProgramsNotAllowed bool
	// Explicit holds the steps the user named with --step, so that a step can
	// offer more on an already-done state when it was asked for by name (the
	// dotfiles step offers pull or change, section 5). The command fills it
	// with one true entry per --step value; nil (no --step, or --skip) means
	// no step was named. Read it with StepExplicit.
	Explicit map[ID]bool
}

// StepExplicit reports whether the user named step id with --step.
func (e *Env) StepExplicit(id ID) bool { return e != nil && e.Explicit[id] }

// Inputs holds the answers given on the command line.
type Inputs struct {
	Answers map[string]string // from command-line flags only, by Question.ID
	// Packages is the request of the Packages step (phase 5): --groups sets
	// Groups, --from sets File with Policy Private and an Origin of kind path
	// (the file's own origin key still lowers it to Public). nil: neither
	// flag was given. A package file's content never reaches Answers,
	// AcceptAgreements, AcceptRepoKeys, AllowElevated or an approval.
	Packages *packages.Request
	// AcceptAgreements is set by --accept-agreements and nothing else.
	AcceptAgreements bool
	// AcceptRepoKeys is set by --accept-repo-keys and nothing else.
	AcceptRepoKeys bool
}

// ElevatedWindows reports whether this is an elevated Windows process, where
// the extra rules of section 7 apply.
func (e *Env) ElevatedWindows() bool {
	return e != nil && e.Machine.OS == "windows" && e.Machine.Privilege.Elevated
}

// ProcessElevated reports whether everything this process does runs with
// administrator or root rights (elevated Windows, or effective uid 0).
func (e *Env) ProcessElevated() bool {
	return e != nil && (e.ElevatedWindows() || e.Machine.Privilege.Root)
}
