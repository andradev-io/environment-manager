package remote

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// The hub's checks of a child's answer to a dotfiles job (admin panel phase
// E, sections 3 and 5 of the design note). A child is untrusted: its answer
// is checked before anything else reads it, and the hub passes on only what
// it checked (OK, the code, the dotfiles block) with its own fixed text in
// place of the child's error text. The child's text never reaches the API,
// the audit log, a webhook or the hub log; the errors below name fields and
// positions only, never a value the child sent.

// errInvalidDotfilesAnswer is wrapped by every refusal of
// ValidateDotfilesResult and checkDotfilesAnswer.
var errInvalidDotfilesAnswer = errors.New("invalid dotfiles answer")

func invalidAnswer(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errInvalidDotfilesAnswer, fmt.Sprintf(format, args...))
}

// Entry ops per kind of run (all of them in dotfilesOps; a test checks that
// together they are exactly that list).
var (
	// dotfilesPlanOps are the ops of a dry-run link: a plan, and the new plan
	// of a plan_changed refusal.
	dotfilesPlanOps = []string{"would-linked", "would-copied", "would-complete", "ok", "skipped", "failed"}
	// dotfilesLinkOps are the ops of a real link.
	dotfilesLinkOps = []string{"linked", "copied", "completed", "ok", "skipped", "failed"}
	// dotfilesUnlinkOps are the ops of an unlink; "+restored" only in a real
	// run and "+would-restore" only in a dry run (checkDotfilesAnswer).
	dotfilesUnlinkOps = []string{"unlinked", "unlinked+restored", "unlinked+would-restore", "kept", "gone", "gone+restored", "gone+would-restore"}
)

// ValidateDotfilesResult checks a child's answer to a dotfiles job of op on
// the hub, before anything else reads it (admin panel phase E, section 5 of
// the design note). It returns nil only for an answer whose every part is
// known and shaped as the protocol says:
//
//   - op is a dotfiles op; the answer carries no block of another op (no
//     profile, profiles, hosts, inventory, value or notFound)
//   - an OK answer has no code and has a dotfiles block; a failed one carries
//     "" or one of the dotfiles codes (never CodeInvalidAnswer, which is the
//     hub's own) and a block only with plan_changed (required, link only) or
//     stopped (optional)
//   - the limits (CheckLimits) and every string unchanged by
//     dotfiles.Printable (no control or format character, valid UTF-8)
//   - known enums: state, op (per kind of run), reason, mode
//   - planId 64-hex where required; Head, Pulled.From and Pulled.To 12-hex
//     (Head and From may be "": an unborn branch has no commit)
//   - Upstream without ':', '@' or '\' (never a URL); a repository block
//     with git false carries no other repository field
//   - Target "" or starting exactly with "~/" or "~\", with no ".." element
//   - Name and Backup without '/', '\' or ':' and not "." or ".."; Name only
//     when Target is "" (a destination at the root of a drive has no base
//     name, so it cannot be sent)
//   - Src not absolute (no leading '/' or '\', no drive letter, so no \\host
//     form either) and with no ".." element
//   - Dest printable and capped only (the manifest's own text, the documented
//     exception), and "" for unlink
//   - every count not negative; each field only on the ops it belongs to
//
// The block each answer carries, field by field (the executor must send
// exactly this; a field outside its op is refused, not dropped):
//
//   - status, OK: repo optional; entries with a state and no op; no mode,
//     planId, pulled or recorded
//   - plan, OK: mode and planId required; repo optional; entries with a
//     state and a plan op (would-linked, would-copied, would-complete, ok,
//     skipped, failed)
//   - pull, OK: pulled required (to required, from may be ""); repo
//     optional; no entries, mode, planId or recorded
//   - link, OK: mode and planId required; no repo; entries with a link op
//     (linked, copied, completed, ok, skipped, failed), state optional
//   - unlink, OK: recorded (0 or more); entries with an unlink op and no
//     dest ("+restored" only in a real run, "+would-restore" only in a dry
//     run); no mode, planId, repo or pulled; newerBackups on unlink entries
//     only
//   - link, plan_changed: the new plan as a plan answer (mode, planId, entries
//     with a state and a plan op; repo optional)
//   - stopped: the op's own block with what was done, its required fields
//     optional; mode and planId still on plan and link only
//
// A failing answer becomes CodeInvalidAnswer (502). checkDotfilesAnswer adds
// the checks against the job itself (mode, plan id, dry run).
func ValidateDotfilesResult(op string, res Result) error {
	if !slices.Contains(dotfilesOpNames, op) {
		return invalidAnswer("not a dotfiles operation")
	}
	if res.NotFound || res.Profiles != nil || res.Profile != nil || res.Hosts != nil || res.Inventory != nil || res.Value != "" {
		return invalidAnswer("the answer carries the block of another operation")
	}
	if err := checkDotfilesOutcome(op, res); err != nil {
		return err
	}
	d := res.Dotfiles
	if d == nil {
		return nil
	}
	if err := d.CheckLimits(); err != nil {
		return invalidAnswer("%v", err) // counts and limits only
	}
	for _, s := range d.textFields() {
		if dotfiles.Printable(s) != s {
			return invalidAnswer("a field holds a control or format character or invalid UTF-8")
		}
	}
	if err := checkDotfilesBlock(op, res.Code, d); err != nil {
		return err
	}
	for i, e := range d.Entries {
		if err := checkDotfilesEntry(op, res.Code, e); err != nil {
			return invalidAnswer("entry %d: %v", i, err)
		}
	}
	return nil
}

// dotfilesOpNames are the five dotfiles ops.
var dotfilesOpNames = []string{OpDotfilesStatus, OpDotfilesPlan, OpDotfilesPull, OpDotfilesLink, OpDotfilesUnlink}

// checkDotfilesOutcome checks OK, the code and whether a block may be there.
func checkDotfilesOutcome(op string, res Result) error {
	if res.OK {
		if res.Code != "" {
			return invalidAnswer("an answer that succeeded carries a code")
		}
		if res.Dotfiles == nil {
			return invalidAnswer("an answer that succeeded carries no dotfiles block")
		}
		return nil
	}
	if res.Code != "" && !isDotfilesCode(res.Code) {
		return invalidAnswer("unknown code")
	}
	switch res.Code {
	case CodePlanChanged:
		if op != OpDotfilesLink {
			return invalidAnswer("plan_changed answers a link only")
		}
		if res.Dotfiles == nil {
			return invalidAnswer("plan_changed carries no new plan")
		}
	case CodeStopped:
		// The entries done before the deadline, if any.
	default:
		if res.Dotfiles != nil {
			return invalidAnswer("a refusal carries a dotfiles block")
		}
	}
	return nil
}

// checkDotfilesBlock checks the fields of the block outside its entries.
func checkDotfilesBlock(op, code string, d *DotfilesResult) error {
	ok := code == ""
	planChanged := code == CodePlanChanged
	switch op {
	case OpDotfilesPlan, OpDotfilesLink:
		required := ok || planChanged
		if d.Mode == "" && required {
			return invalidAnswer("no mode")
		}
		if d.Mode != "" && !isDotfilesMode(d.Mode) {
			return invalidAnswer("unknown mode")
		}
		if d.PlanID == "" && required {
			return invalidAnswer("no plan id")
		}
		if d.PlanID != "" && !dotfiles.ValidPlanID(d.PlanID) {
			return invalidAnswer("invalid plan id")
		}
	default:
		if d.Mode != "" || d.PlanID != "" {
			return invalidAnswer("a mode or plan id on %s", op)
		}
	}
	repoAllowed := op == OpDotfilesStatus || op == OpDotfilesPlan || op == OpDotfilesPull || (op == OpDotfilesLink && planChanged)
	if d.Repo != nil {
		if !repoAllowed {
			return invalidAnswer("a repository block on %s", op)
		}
		if err := checkDotfilesRepo(*d.Repo); err != nil {
			return err
		}
	}
	if op == OpDotfilesPull {
		if d.Pulled == nil && ok {
			return invalidAnswer("a pull answer without pulled")
		}
		if d.Pulled != nil {
			if d.Pulled.From != "" && !isShortHex(d.Pulled.From) {
				return invalidAnswer("pulled.from is not 12 hex digits")
			}
			if !isShortHex(d.Pulled.To) {
				return invalidAnswer("pulled.to is not 12 hex digits")
			}
		}
		if len(d.Entries) != 0 {
			return invalidAnswer("a pull answer with entries")
		}
	} else if d.Pulled != nil {
		return invalidAnswer("pulled on %s", op)
	}
	if d.Recorded < 0 || (d.Recorded != 0 && op != OpDotfilesUnlink) {
		return invalidAnswer("recorded on %s", op)
	}
	return nil
}

// checkDotfilesRepo checks the repository's git state.
func checkDotfilesRepo(r DotfilesRepo) error {
	if r.Ahead < 0 || r.Behind < 0 || r.Dirty < 0 {
		return invalidAnswer("a negative repository count")
	}
	if !r.Git {
		if r.Branch != "" || r.Head != "" || r.Upstream != "" || r.Ahead != 0 || r.Behind != 0 || r.Dirty != 0 {
			return invalidAnswer("git state for a folder that is not a git work tree")
		}
		return nil
	}
	if r.Head != "" && !isShortHex(r.Head) {
		return invalidAnswer("repo.head is not 12 hex digits")
	}
	if strings.ContainsAny(r.Upstream, `:@\`) {
		return invalidAnswer("repo.upstream is not a branch name")
	}
	return nil
}

// checkDotfilesEntry checks one entry of a dotfiles answer to op with code.
func checkDotfilesEntry(op, code string, e DotfilesEntry) error {
	if err := checkRelativeSrc(e.Src); err != nil {
		return err
	}
	if err := checkTarget(e.Target); err != nil {
		return err
	}
	if err := checkBaseName("name", e.Name); err != nil {
		return err
	}
	if err := checkBaseName("backup", e.Backup); err != nil {
		return err
	}
	if e.Name != "" && e.Target != "" {
		return errors.New("a name next to a target")
	}
	if e.State != "" && !isDotfilesState(e.State) {
		return errors.New("unknown state")
	}
	if e.Reason != "" && !isDotfilesReason(e.Reason) {
		return errors.New("unknown reason")
	}
	if e.NewerBackups < 0 || (e.NewerBackups != 0 && op != OpDotfilesUnlink) {
		return errors.New("newerBackups")
	}
	var ops []string // nil: no op
	needState := false
	switch op {
	case OpDotfilesStatus:
		needState = true
	case OpDotfilesPlan:
		ops, needState = dotfilesPlanOps, true
	case OpDotfilesLink:
		if code == CodePlanChanged {
			ops, needState = dotfilesPlanOps, true
		} else {
			ops = dotfilesLinkOps
		}
	case OpDotfilesUnlink:
		ops = dotfilesUnlinkOps
		if e.Dest != "" {
			return errors.New("dest on unlink")
		}
	default:
		return errors.New("no entries on " + op)
	}
	if needState && e.State == "" {
		return errors.New("no state")
	}
	if ops == nil {
		if e.Op != "" {
			return errors.New("an op on " + op)
		}
		return nil
	}
	if !slices.Contains(ops, e.Op) {
		return errors.New("unknown op")
	}
	return nil
}

// checkRelativeSrc refuses a source that is absolute or climbs out.
func checkRelativeSrc(s string) error {
	if s == "" {
		return nil
	}
	if s[0] == '/' || s[0] == '\\' || hasDriveLetter(s) {
		return errors.New("src is absolute")
	}
	if hasDotDot(s) {
		return errors.New("src has a .. element")
	}
	return nil
}

// checkTarget allows "" or a "~"-relative path with no ".." element.
func checkTarget(s string) error {
	if s == "" {
		return nil
	}
	if !strings.HasPrefix(s, "~/") && !strings.HasPrefix(s, `~\`) {
		return errors.New("target is not inside the home folder")
	}
	if hasDotDot(s) {
		return errors.New("target has a .. element")
	}
	return nil
}

// checkBaseName allows "" or one path element.
func checkBaseName(field, s string) error {
	if s == "" {
		return nil
	}
	if strings.ContainsAny(s, `/\:`) || s == "." || s == ".." {
		return errors.New(field + " is not a base name")
	}
	return nil
}

func hasDriveLetter(s string) bool {
	return len(s) >= 2 && s[1] == ':' && ('a' <= s[0] && s[0] <= 'z' || 'A' <= s[0] && s[0] <= 'Z')
}

// hasDotDot reports whether s has a ".." element, with either separator.
func hasDotDot(s string) bool {
	return slices.Contains(strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }), "..")
}

// isShortHex reports whether s is dotfilesShortHex lower-case hex digits.
func isShortHex(s string) bool {
	if len(s) != dotfilesShortHex {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return false
		}
	}
	return true
}

// checkDotfilesAnswer is the hub's whole check of an answer to job:
// ValidateDotfilesResult, then the answer against the job itself. The mode
// of a plan or link is the one the job asked for; a link (or a stopped one)
// names the plan id it was given, and plan_changed names another; a dry-run
// unlink restores nothing and a real one never says "would". It returns the
// result the hub passes on: OK, the code and the block, with the hub's fixed
// text in place of the child's, or, for an answer that fails, only
// CodeInvalidAnswer and its text. The error (nil when valid) names fields and
// positions only and may be logged.
func checkDotfilesAnswer(job Job, res Result) (Result, error) {
	err := ValidateDotfilesResult(job.Op, res)
	if err == nil {
		err = checkDotfilesAgainstJob(job, res)
	}
	if err != nil {
		return Result{Code: CodeInvalidAnswer, Error: DotfilesErrorText(CodeInvalidAnswer)}, err
	}
	out := Result{OK: res.OK, Code: res.Code, Dotfiles: res.Dotfiles}
	if !res.OK {
		out.Error = DotfilesErrorText(res.Code)
	}
	return out, nil
}

func checkDotfilesAgainstJob(job Job, res Result) error {
	d := res.Dotfiles
	if d == nil {
		return nil
	}
	if d.Mode != "" && d.Mode != dotfilesModeOf(job.Args.Copy) {
		return invalidAnswer("the mode is not the one asked for")
	}
	if job.Op == OpDotfilesLink && d.PlanID != "" {
		if res.Code == CodePlanChanged {
			if d.PlanID == job.Args.PlanID {
				return invalidAnswer("plan_changed names the plan id it was given")
			}
		} else if d.PlanID != job.Args.PlanID {
			return invalidAnswer("the link names another plan id")
		}
	}
	if job.Op == OpDotfilesUnlink {
		wrong := "+would-restore"
		if job.Args.DryRun {
			wrong = "+restored"
		}
		for i, e := range d.Entries {
			if strings.HasSuffix(e.Op, wrong) {
				return invalidAnswer("entry %d: an op of the other kind of unlink", i)
			}
		}
	}
	return nil
}

// Relay outcomes the web layer answers with a code of its own; they are not
// child codes (no child sends them), only keys of DotfilesErrorText.
const (
	// dotfilesCodeBusy: ErrDotfilesBusy, another dotfiles job runs there. A
	// full queue (ErrAgentBusy alone) has the same code and the web layer's
	// neutral text, not this one.
	dotfilesCodeBusy = "busy"
	// dotfilesCodeNotDelivered: ErrNotDelivered, no poll took the job.
	dotfilesCodeNotDelivered = "not_delivered"
	// dotfilesCodeTimeout: ErrRelayTimeout after delivery.
	dotfilesCodeTimeout = "timeout"
	// dotfilesCodeOffline: ErrAgentOffline, nothing was queued.
	dotfilesCodeOffline = "offline"
	// dotfilesCodeNotFound: ErrAgentNotFound, an unknown or revoked machine.
	dotfilesCodeNotFound = "not_found"
)

// dotfilesErrorTexts are the hub's fixed texts per code (section 9 of the
// design note). Each is at most maxEventErrorBytes, so operation.failed
// carries it whole.
var dotfilesErrorTexts = map[string]string{
	CodeNotGranted:           "dotfiles control is off for this machine; to turn it on, run `envmgr agent allow dotfiles` on it",
	CodeReadOnly:             "this machine is read-only for this parent",
	CodeUnknownOperation:     "the machine runs an older envmgr; update envmgr on this machine",
	CodePrivileged:           "the agent there runs as root, elevated or as a service, so dotfiles control is off (remote hosts editing needs that mode)",
	CodeNoRepository:         "no dotfiles repository is registered on the machine; register or clone one there with `envmgr dotfiles`",
	CodeRepoRefused:          "the registered dotfiles folder breaks a safety rule; register another there with `envmgr dotfiles register`",
	CodeManifestInvalid:      "the repository's .dotfiles.config.json is missing or invalid",
	CodePlanChanged:          "the plan changed; review the new plan",
	CodePlanTooLarge:         "the manifest is too large for remote control; use `envmgr dotfiles` on that machine",
	CodeLocked:               "another dotfiles change is running on the machine; try again",
	CodeRepoDirty:            "pull refused: the repository has local changes",
	CodeNotGit:               "pull refused: the folder is not a git repository",
	CodeNoUpstream:           "pull refused: the branch has no upstream",
	CodeGitMissing:           "git is not installed on the machine",
	CodeGitFailed:            "git pull failed; see the agent log on that machine",
	CodeGitTimeout:           "git did not finish in time; see the agent log on that machine",
	CodeRemoteRefused:        "a remote of the repository uses a git remote helper; pull it by hand on that machine",
	CodeHooksDirNotEmpty:     "envmgr's empty git hooks folder on the machine is not empty; see the agent log there",
	CodeStopped:              "the time limit was hit; part may be done; check status",
	CodeInvalidAnswer:        "the machine sent an invalid answer",
	dotfilesCodeBusy:         "the machine is busy with a dotfiles change; try again",
	dotfilesCodeNotDelivered: "the machine did not take the job in time; nothing was changed",
	dotfilesCodeTimeout:      "the machine did not answer in time; the change may still have happened, check status",
	dotfilesCodeOffline:      "the machine is offline; nothing was sent",
	dotfilesCodeNotFound:     "machine not found",
}

// dotfilesGenericError is the text of a failure without a known code.
const dotfilesGenericError = "the dotfiles operation failed on the machine; see the agent log there"

// DotfilesErrorText is the hub's fixed text for a dotfiles result code; it
// replaces the child's Error text, which never reaches the API, the audit
// log, a webhook or the hub log. Every dotfiles code, CodeInvalidAnswer and
// the relay outcomes "busy", "not_delivered", "timeout", "offline" and
// "not_found" have their own text, so a dotfiles route can take every error
// text from here; "" and any other code get one generic text.
func DotfilesErrorText(code string) string {
	if t, ok := dotfilesErrorTexts[code]; ok {
		return t
	}
	return dotfilesGenericError
}
