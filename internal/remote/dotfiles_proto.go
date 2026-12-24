package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// The wire contract of the dotfiles operations (admin panel phase E,
// sections 3 and 4 of the design note): the answer types, the closed lists a
// hub accepts (states, ops, change ops, reasons, codes), the size limits,
// the deadlines, and which answers changed the child. Only the integrator
// edits this file; the child (dotfiles_exec.go) and the hub
// (dotfiles_validate.go, hub.go, hub_events.go) build on it.
//
// What an answer carries: no child free text (the Detail and Note texts and
// the error messages of internal/dotfiles stay in the agent's log; an entry
// is explained only by State, Op and Reason), no absolute path (Target is
// "~"-relative or empty, Name and Backup are base names, Src is
// repository-relative), no remote URL, file contents or git output. The one
// exception is Dest, the manifest's own text as the user wrote it in the
// repository: it may be absolute or name a variable, and it is checked as
// printable, capped text only.

// DotfilesResult is the answer to a dotfiles.* operation (Result.Dotfiles).
// It is also sent with a plan_changed refusal (the new plan) and with a
// stopped one (the entries done before the deadline).
type DotfilesResult struct {
	Registered bool            `json:"registered"`
	Repo       *DotfilesRepo   `json:"repo,omitempty"`     // status, plan, pull (after the pull)
	Mode       string          `json:"mode,omitempty"`     // DotfilesModeLink or DotfilesModeCopy (plan, link)
	PlanID     string          `json:"planId,omitempty"`   // plan, link, plan_changed: 64 lower-case hex
	Entries    []DotfilesEntry `json:"entries,omitempty"`  // within the limits below, in plan or record order
	Recorded   int             `json:"recorded,omitempty"` // unlink: how many destinations the record held
	Pulled     *DotfilesPulled `json:"pulled,omitempty"`   // pull
}

// DotfilesRepo is the repository's git state (dotfiles.RepoState).
type DotfilesRepo struct {
	Git      bool   `json:"git"`      // the folder is a git work tree
	Branch   string `json:"branch"`   // "" when not a work tree
	Head     string `json:"head"`     // the first 12 hex digits of HEAD; "" before the first commit
	Upstream string `json:"upstream"` // a name such as "origin/main", never a URL; "" when none
	// Ahead and Behind compare with the remote-tracking branch as of the last
	// fetch: no fetch runs, and every reader labels them so.
	Ahead  int `json:"ahead"`
	Behind int `json:"behind"`
	Dirty  int `json:"dirty"` // changed tracked entries
}

// DotfilesEntry is one manifest entry (status, plan, link) or one record
// entry (unlink).
type DotfilesEntry struct {
	// Src is the manifest's source, repository-relative; for unlink the
	// recorded source relative to the registered repository, "" outside it.
	Src string `json:"src,omitempty"`
	// Dest is the manifest's destination as written (it may be absolute or
	// name a variable); "" for unlink.
	Dest string `json:"dest,omitempty"`
	// Target is the resolved destination as "~/..." ("~\..." on Windows)
	// when it lies inside the home folder; "" otherwise (then Name is set).
	Target string `json:"target,omitempty"`
	// Name is the base name of the resolved destination, only when Target
	// is "".
	Name   string `json:"name,omitempty"`
	State  string `json:"state,omitempty"`  // a dotfilesStates value (status, plan)
	Op     string `json:"op,omitempty"`     // a dotfilesOps value (plan, link, unlink)
	Backup string `json:"backup,omitempty"` // base name only: plan, would be moved aside; link, was moved aside; unlink, the backup
	// Reason is a dotfilesReasons value for a refused, failed or kept entry
	// (an entry that failed without one is sent as dotfiles.ReasonOther).
	Reason string `json:"reason,omitempty"`
	// Failed is true when the entry's action failed (dotfiles.Action.Err was
	// set; the cause stays in the agent's log). The op still says how far it
	// got: "failed" for a link that wrote nothing, or "linked" with a record
	// that could not be saved, "unlinked" or "gone" with a restore that
	// failed, "kept" for an unlink that was refused.
	Failed bool `json:"failed,omitempty"`
	// NewerBackups counts the later backups an unlink left in place (a count,
	// never their names).
	NewerBackups int `json:"newerBackups,omitempty"`
}

// InPlace reports whether a status or plan entry needs nothing: linked,
// copied, or for another OS (dotfiles.Item.InPlace).
func (e DotfilesEntry) InPlace() bool {
	switch dotfiles.State(e.State) {
	case dotfiles.StateOK, dotfiles.StateCopied, dotfiles.StateSkipped:
		return true
	}
	return false
}

// DotfilesPulled is what a pull moved HEAD from and to (12 hex each; equal
// when the repository was already up to date).
type DotfilesPulled struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// Modes of DotfilesResult.Mode.
const (
	DotfilesModeLink = "link"
	DotfilesModeCopy = "copy"
)

// dotfilesShortHex is the length of Repo.Head, Pulled.From and Pulled.To.
const dotfilesShortHex = 12

// Limits of one dotfiles answer, all or nothing: the child refuses with
// CodePlanTooLarge before it acts when its plan or record would break them,
// and the hub refuses an answer that breaks them. Nothing is ever truncated.
const (
	dotfilesMaxEntries     = 500
	dotfilesMaxStringBytes = 1024
	// dotfilesMaxResultBytes is half the hub's MaxBodyBytes for
	// POST /v1/agent/result/{id}.
	dotfilesMaxResultBytes = 512 << 10
)

// ErrDotfilesTooLarge is wrapped by CheckLimits.
var ErrDotfilesTooLarge = errors.New("over the size limits of a remote dotfiles answer")

// CheckLimits reports whether r is within the limits: at most 500 entries,
// every string at most 1024 bytes, and at most 512 KiB as JSON. A nil r is
// within them.
func (r *DotfilesResult) CheckLimits() error {
	if r == nil {
		return nil
	}
	if n := len(r.Entries); n > dotfilesMaxEntries {
		return fmt.Errorf("%w: %d entries (at most %d)", ErrDotfilesTooLarge, n, dotfilesMaxEntries)
	}
	for _, s := range r.textFields() {
		if len(s) > dotfilesMaxStringBytes {
			return fmt.Errorf("%w: a field of %d bytes (at most %d)", ErrDotfilesTooLarge, len(s), dotfilesMaxStringBytes)
		}
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(b) > dotfilesMaxResultBytes {
		return fmt.Errorf("%w: %d bytes (at most %d)", ErrDotfilesTooLarge, len(b), dotfilesMaxResultBytes)
	}
	return nil
}

// textFields lists every string field of r, its entries' included.
func (r *DotfilesResult) textFields() []string {
	s := []string{r.Mode, r.PlanID}
	if r.Repo != nil {
		s = append(s, r.Repo.Branch, r.Repo.Head, r.Repo.Upstream)
	}
	if r.Pulled != nil {
		s = append(s, r.Pulled.From, r.Pulled.To)
	}
	for _, e := range r.Entries {
		s = append(s, e.Src, e.Dest, e.Target, e.Name, e.State, e.Op, e.Backup, e.Reason)
	}
	return s
}

// dotfilesStates are the dotfiles.State values an entry may carry.
var dotfilesStates = []string{
	string(dotfiles.StateOK),
	string(dotfiles.StateCopied),
	string(dotfiles.StateMissing),
	string(dotfiles.StateWrongLink),
	string(dotfiles.StateConflict),
	string(dotfiles.StateSrcGone),
	string(dotfiles.StateSkipped),
	string(dotfiles.StateRefused),
	string(dotfiles.StateInterrupted),
}

// dotfilesOps are the dotfiles.Action.Op values Link and Unlink produce
// (internal/dotfiles/link.go): a real link, its dry run ("would-" forms; an
// interrupted entry reports "would-complete" when its link or copy is in
// place, "would-linked" or "would-copied" with the backup it would make when
// it must be made again, or "failed"), the entries left as they are, a real
// or dry-run unlink with its "+restored" / "+would-restore" suffixes.
var dotfilesOps = []string{
	"linked", "copied", "completed",
	"would-linked", "would-copied", "would-complete",
	"ok", "skipped", "failed",
	"unlinked", "unlinked+restored", "unlinked+would-restore",
	"kept",
	"gone", "gone+restored", "gone+would-restore",
}

// dotfilesChangeOps are the ops of a real link or unlink that changed the
// machine: a link or copy made or completed, a link or copy removed, a
// backup put back, a record entry dropped.
var dotfilesChangeOps = []string{
	"linked", "copied", "completed",
	"unlinked", "unlinked+restored",
	"gone", "gone+restored",
}

// dotfilesReasons are the dotfiles.Action.Reason values.
var dotfilesReasons = []string{
	dotfiles.ReasonSymlinkNotPermitted,
	dotfiles.ReasonChangedSinceChecked,
	dotfiles.ReasonParentChanged,
	dotfiles.ReasonRefused,
	dotfiles.ReasonNeedsApproval,
	dotfiles.ReasonNotInRepository,
	dotfiles.ReasonNotMadeByEnvmgr,
	dotfiles.ReasonChangedSinceLinked,
	dotfiles.ReasonCopyKept,
	dotfiles.ReasonNothingToUndo,
	dotfiles.ReasonOther,
}

// dotfilesCodes are the codes a child may answer to a dotfiles job. An OK
// answer carries none. A failed answer carries one of these, or none for a
// failure the child could not classify (the hub then answers with its
// generic text). CodeInvalidAnswer is the hub's own and never accepted from
// a child.
var dotfilesCodes = []string{
	CodeNotGranted, CodeReadOnly, CodeUnknownOperation, CodePrivileged,
	CodeNoRepository, CodeRepoRefused, CodeManifestInvalid,
	CodePlanChanged, CodePlanTooLarge, CodeLocked,
	CodeRepoDirty, CodeNotGit, CodeNoUpstream, CodeGitMissing,
	CodeGitFailed, CodeGitTimeout, CodeRemoteRefused, CodeHooksDirNotEmpty,
	CodeStopped,
}

func isDotfilesState(s string) bool    { return slices.Contains(dotfilesStates, s) }
func isDotfilesOp(s string) bool       { return slices.Contains(dotfilesOps, s) }
func isDotfilesChangeOp(s string) bool { return slices.Contains(dotfilesChangeOps, s) }
func isDotfilesReason(s string) bool   { return slices.Contains(dotfilesReasons, s) }
func isDotfilesCode(code string) bool  { return slices.Contains(dotfilesCodes, code) }
func isDotfilesMode(mode string) bool  { return mode == DotfilesModeLink || mode == DotfilesModeCopy }

// dotfilesModeOf is the mode of a plan or link made with JobArgs.Copy.
func dotfilesModeOf(copyMode bool) string {
	if copyMode {
		return DotfilesModeCopy
	}
	return DotfilesModeLink
}

// Changed reports whether the answer shows a change on the child: a pull
// that moved HEAD (Pulled.From != Pulled.To), or a link or unlink with at
// least one entry whose op is a change op. A nil r changed nothing. It does
// not know whether the job was a dry run: use resultChangedChild.
func (r *DotfilesResult) Changed() bool {
	if r == nil {
		return false
	}
	if r.Pulled != nil && r.Pulled.From != r.Pulled.To {
		return true
	}
	for _, e := range r.Entries {
		if isDotfilesChangeOp(e.Op) {
			return true
		}
	}
	return false
}

// resultChangedChild reports whether res, the answer to job, says the child
// changed: for a dotfiles job, job.changesChild() and res.Dotfiles.Changed(),
// for an OK answer and for a stopped one (a run the deadline cut may have
// changed entries); for any other job, an OK answer to a job that
// changesChild. A stopped pull that carries a block without Pulled also
// counts: git's pull went through but the state after it could not be read,
// so HEAD may have moved (a pull stopped before git ran carries no block).
// The hub's events (emitResultLocked) and the child's dirty flag
// (markDirtyAfter) use it.
func resultChangedChild(job Job, res Result) bool {
	if job.IsConfig() {
		// An equal source or a detach of a profile without one answers OK
		// with changed false: no upload credit, no dirty flag.
		return res.OK && res.Config != nil && res.Config.Changed
	}
	if !job.IsDotfiles() {
		return res.OK && job.changesChild()
	}
	if !job.changesChild() || (!res.OK && res.Code != CodeStopped) {
		return false
	}
	if job.Op == OpDotfilesPull && res.Code == CodeStopped && res.Dotfiles != nil && res.Dotfiles.Pulled == nil {
		return true
	}
	return res.Dotfiles.Changed()
}

// dotfilesTiming is the time budget of one dotfiles op: the child's deadline
// (its context), what may still follow it before the child answers (git's
// wait delay after a cancelled pull), and the hub's run timeout, counted
// from delivery. The hub waits at least dotfilesMargin longer than the
// child's deadline and slack.
type dotfilesTiming struct {
	child time.Duration
	slack time.Duration
	hub   time.Duration
}

// dotfilesMargin is how much longer than the child's deadline and slack the
// hub waits at least. Part of it goes before the deadline starts: the
// executor first checks the allowance (allowanceSettled), which may wait up
// to allowSettleWait for an allow underway, plus two reads of parent.json
// (readStateFile, about half a second each at worst). What is left for the
// network and the answer's post is at least dotfilesMargin minus that
// (TestDotfilesTimings keeps it at 5 s or more).
const dotfilesMargin = 10 * time.Second

var dotfilesTimings = map[string]dotfilesTiming{
	OpDotfilesStatus: {child: 20 * time.Second, hub: 30 * time.Second},
	OpDotfilesPlan:   {child: 20 * time.Second, hub: 30 * time.Second},
	OpDotfilesUnlink: {child: 45 * time.Second, hub: 60 * time.Second},
	OpDotfilesLink:   {child: 60 * time.Second, hub: 75 * time.Second},
	OpDotfilesPull:   {child: 60 * time.Second, slack: dotfiles.GitWaitDelay, hub: 90 * time.Second},
}

// dotfilesChildDeadline is the child's deadline for op; 0 for an op that is
// not a dotfiles op.
func dotfilesChildDeadline(op string) time.Duration { return dotfilesTimings[op].child }

// dotfilesRunTimeout is the hub's run timeout for op, counted from delivery;
// 0 for an op that is not a dotfiles op.
func dotfilesRunTimeout(op string) time.Duration { return dotfilesTimings[op].hub }
