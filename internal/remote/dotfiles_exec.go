package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
)

// executeDotfiles runs a validated dotfiles job on the child (admin panel
// phase E, section 6 of the design note). Its checks, in order:
//
//  1. j.Validate (ExecuteJobContext ran it: known op, argument allow-list,
//     plan id form);
//  2. the local allowance (t.Allowance, re-reading agent/parent.json and
//     waiting for an `agent allow` under way: allowanceSettled), else
//     CodeNotGranted; a file that cannot be read, or an allow still under
//     way after the wait, answers CodeLocked instead (a not_granted makes
//     the parent drop its mirror of the allowance, and the next reconcile
//     then removes the allowance itself);
//  3. the role: an op that Mutates needs RoleReadWrite, else CodeReadOnly;
//  4. the privilege: t.Privileged answers CodePrivileged;
//  5. the registered repository only (Dir is always ""), re-checked with
//     Service.CheckRepoDir before status, plan, pull and link
//     (CodeRepoRefused);
//  6. the limits of dotfiles_proto.go (CodePlanTooLarge) before anything is
//     done;
//  7. the deadline of the op (dotfilesChildDeadline) under ctx;
//  8. the dotfiles lock: Link and Unlink take it themselves, the executor
//     takes it around Pull (before step 5, so the folder checked is the
//     one git runs in).
//
// Force, NoRestore, Only, Clone, Register and Adopt are never called. The
// answer carries no child free text and no absolute path (dotfiles_proto.go):
// an error text is one of this file's fixed texts, and the causes (paths,
// git's messages) stay on this machine.
func executeDotfiles(ctx context.Context, t Target, j Job) Result {
	if t.Allowance == nil {
		return dotfilesNotGranted()
	}
	ok, err := t.Allowance(CapDotfiles)
	if err != nil {
		// parent.json could not be read (LoadBinding has waited out a
		// replace): refused, but not as not granted; the person at this
		// machine took nothing back. The fixed text of locked speaks of
		// another dotfiles change, so this machine's log says what it was.
		dotfilesLogf(ctx, "dotfiles job answered locked: the allowance could not be read: %s", allowanceProblem(err))
		return dotfilesFail(CodeLocked, dotfilesTexts[CodeLocked])
	}
	if !ok {
		return dotfilesNotGranted()
	}
	if j.Mutates() && t.Role != RoleReadWrite {
		return readOnlyRefusal()
	}
	if t.Privileged {
		return dotfilesFail(CodePrivileged, "this agent runs as root, elevated or as a service, so it refuses dotfiles control (links would land in the wrong home folder)")
	}
	svc, ok := dotfilesServiceFor(t)
	if !ok {
		return Result{Error: "this child has no envmgr home folder for dotfiles"}
	}
	deadline := dotfilesChildDeadline(j.Op)
	if deadline <= 0 {
		return Result{Error: fmt.Sprintf("unknown operation %q", j.Op), Code: CodeUnknownOperation}
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	x := dotfilesRun{b: dotfilesBackendFor(svc), ctx: ctx, job: j, log: dotfilesLogFrom(ctx)}
	switch j.Op {
	case OpDotfilesStatus:
		return x.status()
	case OpDotfilesPlan:
		return x.plan()
	case OpDotfilesPull:
		return x.pull()
	case OpDotfilesLink:
		return x.link()
	case OpDotfilesUnlink:
		return x.unlink()
	}
	return Result{Error: fmt.Sprintf("unknown operation %q", j.Op), Code: CodeUnknownOperation}
}

// dotfilesServiceFor is t.Dotfiles, else the service `envmgr dotfiles`
// builds on the profile store's folder (its Env is nil, so it reads
// os.Getenv). ok is false when there is neither.
func dotfilesServiceFor(t Target) (dotfiles.Service, bool) {
	if t.Dotfiles != nil {
		return *t.Dotfiles, true
	}
	if t.Store == nil || t.Store.Dir == "" {
		return dotfiles.Service{}, false
	}
	return dotfiles.Service{Store: dotfiles.Store{Dir: t.Store.Dir}}, true
}

// dotfilesBackend is what the executor calls on the child's dotfiles service
// (dotfiles.Service with its store). Every call that takes a repository
// folder is given "" (the registered one), CheckRepoDir the folder the record
// names. Tests wrap it to record what it is given.
type dotfilesBackend interface {
	RepoDir(dir string) (string, error)
	HomeDir() (string, error)
	CheckRepoDir(dir string) error
	Plan(dir string) (dotfiles.Plan, error)
	RepoState(ctx context.Context, dir string, opt dotfiles.GitOptions) (dotfiles.RepoState, error)
	Pull(ctx context.Context, dir string, out io.Writer, opt dotfiles.GitOptions) (string, error)
	Link(ctx context.Context, opt dotfiles.LinkOptions) (dotfiles.LinkResult, error)
	Unlink(ctx context.Context, opt dotfiles.UnlinkOptions) (dotfiles.UnlinkResult, error)
	Lock() (unlock func(), err error)
	LoadApplied() (dotfiles.Applied, error)
}

// serviceBackend is dotfilesBackend on a dotfiles.Service.
type serviceBackend struct{ dotfiles.Service }

func (s serviceBackend) Lock() (func(), error)                  { return s.Store.Lock() }
func (s serviceBackend) LoadApplied() (dotfiles.Applied, error) { return s.Store.LoadApplied() }

// dotfilesBackendFor builds the backend of a job (tests replace it to record
// the calls).
var dotfilesBackendFor = func(svc dotfiles.Service) dotfilesBackend { return serviceBackend{svc} }

// remoteGitOptions are the options of every git run a parent starts:
// unattended, hardened (Service checks the empty hooks folder and puts the
// overrides on every git call) and with the scrubbed environment.
func remoteGitOptions() dotfiles.GitOptions {
	return dotfiles.GitOptions{NoPrompt: true, Hardened: true, Env: dotfiles.RemoteGitEnv(os.Environ())}
}

// dotfilesRun is one dotfiles job under its deadline.
type dotfilesRun struct {
	b   dotfilesBackend
	ctx context.Context
	job Job
	log io.Writer // git's output (pull), redacted by internal/dotfiles
}

// Fixed refusal texts. The hub replaces them with its own per code; they
// never carry a path or text from the repository.
func dotfilesNotGranted() Result {
	return dotfilesFail(CodeNotGranted, "dotfiles control is not allowed on this machine (run `envmgr agent allow dotfiles` on it)")
}

func dotfilesFail(code, msg string) Result { return Result{Code: code, Error: msg} }

// dotfilesTexts are the child's fixed texts per code.
var dotfilesTexts = map[string]string{
	CodeNoRepository:     "no dotfiles repository is registered on this machine",
	CodeRepoRefused:      "the registered dotfiles folder breaks a safety rule",
	CodeManifestInvalid:  "the dotfiles manifest is missing or invalid",
	CodePlanChanged:      "the plan changed; review the new plan",
	CodePlanTooLarge:     "the dotfiles answer would be over the limits of remote control",
	CodeLocked:           "another dotfiles change is running on this machine",
	CodeRepoDirty:        "the dotfiles repository has local changes to tracked files",
	CodeNotGit:           "the dotfiles folder is not a git work tree",
	CodeNoUpstream:       "the current branch has no upstream branch",
	CodeGitMissing:       "git is not installed on this machine",
	CodeGitFailed:        "git failed (see the agent log on this machine)",
	CodeGitTimeout:       "git did not finish in time",
	CodeRemoteRefused:    "a remote of the repository would run a command (remote helper or upload-pack)",
	CodeHooksDirNotEmpty: "envmgr's empty git hooks folder is not empty",
	CodeStopped:          "the time limit stopped the run part-way",
}

// dotfilesCodeOf maps an error of internal/dotfiles to its result code; ""
// when it has none.
func dotfilesCodeOf(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, dotfiles.ErrPlanChanged):
		return CodePlanChanged
	case errors.Is(err, dotfiles.ErrLocked):
		return CodeLocked
	case errors.Is(err, dotfiles.ErrNoRepository):
		return CodeNoRepository
	case errors.Is(err, dotfiles.ErrManifestInvalid):
		return CodeManifestInvalid
	case errors.Is(err, ErrDotfilesTooLarge):
		return CodePlanTooLarge
	case errors.Is(err, dotfiles.ErrHooksDirNotEmpty):
		return CodeHooksDirNotEmpty
	case errors.Is(err, dotfiles.ErrGitMissing):
		return CodeGitMissing
	case errors.Is(err, dotfiles.ErrNotGit):
		return CodeNotGit
	case errors.Is(err, dotfiles.ErrNoUpstream):
		return CodeNoUpstream
	case errors.Is(err, dotfiles.ErrRepoDirty):
		return CodeRepoDirty
	case errors.Is(err, dotfiles.ErrRemoteHelperRemote), errors.Is(err, dotfiles.ErrRemoteUploadPack):
		return CodeRemoteRefused
	case errors.Is(err, dotfiles.ErrGitTimeout):
		return CodeGitTimeout
	case errors.Is(err, dotfiles.ErrHookConfigured), errors.Is(err, dotfiles.ErrGitFailed):
		// a hook defined in git's configuration that git cannot be told to
		// skip has no code of its own; the agent log says which
		return CodeGitFailed
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return CodeStopped
	}
	return ""
}

// failWith is the answer for err: its code and the fixed text, or the
// generic failure for an error without a code. The cause stays here.
func failWith(err error) Result {
	code := dotfilesCodeOf(err)
	if code == "" {
		return Result{Error: "the dotfiles operation failed on this machine"}
	}
	return dotfilesFail(code, dotfilesTexts[code])
}

// registered returns the registered repository, checked with CheckRepoDir
// (registrations saved before that check existed were never checked), or the
// refusal.
func (x *dotfilesRun) registered() (string, *Result) {
	repo, err := x.b.RepoDir("")
	if err != nil {
		r := failWith(err)
		return "", &r
	}
	if err := x.b.CheckRepoDir(repo); err != nil {
		r := dotfilesFail(CodeRepoRefused, dotfilesTexts[CodeRepoRefused])
		return "", &r
	}
	return repo, nil
}

// tooManyEntries refuses (CodePlanTooLarge) a manifest with more links than
// an answer may carry entries, from the manifest alone: planning every entry
// of a huge manifest would spend the deadline first. A manifest that does not
// load is left to Plan (CodeManifestInvalid).
func tooManyEntries(repo string) *Result {
	m, err := dotfiles.LoadManifest(repo)
	if err != nil || len(m.Links) <= dotfilesMaxEntries {
		return nil
	}
	r := dotfilesFail(CodePlanTooLarge, dotfilesTexts[CodePlanTooLarge])
	return &r
}

// repoState is the repository block of status and plan: nil when git cannot
// say (not installed, failing, older than 2.11, a non-empty no-hooks folder,
// the deadline).
func (x *dotfilesRun) repoState() *DotfilesRepo {
	st, err := x.b.RepoState(x.ctx, "", remoteGitOptions())
	if err != nil {
		return nil
	}
	return repoBlock(st)
}

func repoBlock(st dotfiles.RepoState) *DotfilesRepo {
	r := &DotfilesRepo{Git: st.Git, Head: st.Head, Upstream: st.Upstream, Ahead: st.Ahead, Behind: st.Behind, Dirty: st.Dirty}
	if st.Git {
		r.Branch = dotfiles.Printable(st.Branch)
	}
	return r
}

// withRepo puts repo, the repository block of a status, plan or pull answer,
// on out, which is within the limits without it. The block is extra to the
// answer, so it never costs the answer its success: when out breaks the
// limits with it (a branch or upstream name past the field cap, an answer
// near its byte cap), it goes without the branch, and if that is not enough,
// out goes without it.
func withRepo(out *DotfilesResult, repo *DotfilesRepo) {
	if repo == nil {
		return
	}
	if out.Repo = repo; out.CheckLimits() == nil {
		return
	}
	noBranch := *repo
	noBranch.Branch = ""
	if out.Repo = &noBranch; out.CheckLimits() == nil {
		return
	}
	out.Repo = nil
}

// status is `envmgr dotfiles status`: the plan's entries with their state
// and the repository's git state.
func (x *dotfilesRun) status() Result {
	repo, refusal := x.registered()
	if refusal != nil {
		return *refusal
	}
	if refusal := tooManyEntries(repo); refusal != nil {
		return *refusal
	}
	p, err := x.b.Plan("")
	if err != nil {
		return failWith(err)
	}
	sh := shaper{home: p.Home, repo: repo}
	out := &DotfilesResult{Registered: true}
	for _, it := range p.Items {
		out.Entries = append(out.Entries, sh.item(it))
	}
	if err := out.CheckLimits(); err != nil {
		return failWith(err)
	}
	withRepo(out, x.repoState())
	return Result{OK: true, Dotfiles: out}
}

// plan is `envmgr dotfiles link --dry-run [--copy]`: the plan, its dry-run
// actions and its id. It writes nothing; an id is issued only for a plan
// within the limits.
func (x *dotfilesRun) plan() Result {
	repo, refusal := x.registered()
	if refusal != nil {
		return *refusal
	}
	if refusal := x.checkPlanSize(repo); refusal != nil {
		return *refusal
	}
	copyMode := x.job.Args.Copy
	res, err := x.b.Link(x.ctx, dotfiles.LinkOptions{DryRun: true, Copy: copyMode, WantPlanID: true, HoldSensitive: true})
	if err != nil {
		return failWith(err)
	}
	if !dotfiles.ValidPlanID(res.PlanID) {
		return Result{Error: "the dotfiles operation failed on this machine"}
	}
	sh := shaper{home: res.Plan.Home, repo: repo}
	out := &DotfilesResult{Registered: true, Mode: dotfilesModeOf(copyMode), PlanID: res.PlanID, Entries: sh.actions(res.Actions)}
	if err := out.CheckLimits(); err != nil {
		return failWith(err)
	}
	// The link that applies this plan refuses it when its worst case breaks
	// the limits (link): no id is issued for a plan the link would refuse.
	if err := worstCase(out.Entries).CheckLimits(); err != nil {
		return failWith(err)
	}
	withRepo(out, x.repoState())
	return Result{OK: true, Dotfiles: out}
}

// checkPlanSize refuses (CodePlanTooLarge) a manifest whose plan, as status
// shows it, breaks the limits, before any further work.
func (x *dotfilesRun) checkPlanSize(repo string) *Result {
	if refusal := tooManyEntries(repo); refusal != nil {
		return refusal
	}
	p, err := x.b.Plan("")
	if err != nil {
		r := failWith(err)
		return &r
	}
	sh := shaper{home: p.Home, repo: repo}
	probe := &DotfilesResult{Registered: true}
	for _, it := range p.Items {
		probe.Entries = append(probe.Entries, sh.item(it))
	}
	if err := probe.CheckLimits(); err != nil {
		r := failWith(err)
		return &r
	}
	return nil
}

// link is `envmgr dotfiles link --expect-plan <id> [--copy]`: it first makes
// the plan's dry run (no id) and checks it against the limits with the
// longest op and reason on every entry, then applies the plan only when its
// id is still the expected one (Link compares under the dotfiles lock). On a
// mismatch nothing is written and the answer carries the new plan.
func (x *dotfilesRun) link() Result {
	repo, refusal := x.registered()
	if refusal != nil {
		return *refusal
	}
	if refusal := tooManyEntries(repo); refusal != nil {
		return *refusal
	}
	copyMode := x.job.Args.Copy
	dry, err := x.b.Link(x.ctx, dotfiles.LinkOptions{DryRun: true, Copy: copyMode, HoldSensitive: true})
	if err != nil {
		return failWith(err)
	}
	sh := shaper{home: dry.Plan.Home, repo: repo}
	if err := worstCase(sh.actions(dry.Actions)).CheckLimits(); err != nil {
		return failWith(err)
	}
	res, err := x.b.Link(x.ctx, dotfiles.LinkOptions{ExpectPlan: x.job.Args.PlanID, Copy: copyMode, HoldSensitive: true})
	if res.Plan.Home != "" {
		sh.home = res.Plan.Home
	}
	out := &DotfilesResult{Registered: true, Mode: dotfilesModeOf(copyMode), PlanID: res.PlanID, Entries: sh.actions(res.Actions)}
	switch code := dotfilesCodeOf(err); {
	case err == nil:
		if out.CheckLimits() != nil || !dotfiles.ValidPlanID(out.PlanID) {
			return Result{Error: "the dotfiles operation failed on this machine"}
		}
		return Result{OK: true, Dotfiles: out}
	case code == CodePlanChanged:
		if !dotfiles.ValidPlanID(out.PlanID) {
			return failWith(err)
		}
		if err := out.CheckLimits(); err != nil {
			return failWith(err) // the new plan breaks the limits
		}
		return Result{Code: CodePlanChanged, Error: dotfilesTexts[CodePlanChanged], Dotfiles: out}
	case code == CodeStopped:
		return x.stopped(out)
	default:
		return failWith(err)
	}
}

// stopped is the answer to a link or unlink the deadline stopped part-way:
// the entries done before it (the record holds them).
func (x *dotfilesRun) stopped(out *DotfilesResult) Result {
	if out.CheckLimits() != nil {
		out = &DotfilesResult{Registered: out.Registered, Mode: out.Mode}
	}
	return Result{Code: CodeStopped, Error: dotfilesTexts[CodeStopped], Dotfiles: out}
}

// pull is `envmgr dotfiles pull` without its link step: under the dotfiles
// lock, after the repository state's guards, a hardened `git pull --ff-only`
// from the configured upstream. In link mode the linked files show the
// pulled content as soon as git writes it; no link is made or removed. The
// registration is read and checked only once the lock is held (RepoState and
// Pull read it again), so a register that lands while the pull waits for
// the lock is the one checked.
func (x *dotfilesRun) pull() Result {
	unlock, err := x.b.Lock()
	if err != nil {
		return failWith(err)
	}
	defer unlock()
	if _, refusal := x.registered(); refusal != nil {
		return *refusal
	}
	opt := remoteGitOptions()
	before, err := x.b.RepoState(x.ctx, "", opt)
	if err != nil {
		return failWith(err)
	}
	if err := before.CheckPull(); err != nil {
		return failWith(err)
	}
	_, err = x.b.Pull(x.ctx, "", x.log, opt)
	if f, ok := x.log.(interface{ flush() }); ok {
		f.flush() // a last line without a newline
	}
	if err != nil {
		return failWith(err)
	}
	// The pull went through: a failed read of the state after it must not
	// report the pull failed (HEAD may have moved). It is asked once more
	// while the deadline allows; failing again, the answer is stopped with a
	// block and no Pulled (the outcome is not known here), never a failure.
	// resultChangedChild counts that answer as a change, so the hub fires
	// dotfiles.changed and the inventory is uploaded again.
	after, err := x.b.RepoState(x.ctx, "", opt)
	if err != nil && x.ctx.Err() == nil {
		dotfilesLogf(x.ctx, "dotfiles pull: the repository state after the pull could not be read; asking again")
		after, err = x.b.RepoState(x.ctx, "", opt)
	}
	if err != nil {
		dotfilesLogf(x.ctx, "dotfiles pull: the pull ran, but the repository state after it could not be read; answered stopped")
		return Result{Code: CodeStopped, Error: dotfilesTexts[CodeStopped], Dotfiles: &DotfilesResult{Registered: true}}
	}
	// Two 12-hex heads: within the limits whatever the repository block is.
	out := &DotfilesResult{Registered: true, Pulled: &DotfilesPulled{From: pulledHead(before.Head), To: pulledHead(after.Head)}}
	withRepo(out, repoBlock(after))
	return Result{OK: true, Dotfiles: out}
}

// noCommit stands for a HEAD without a commit in Pulled (git's null object id,
// shortened): the answer always carries 12 hex digits.
const noCommit = "000000000000"

func pulledHead(h string) string {
	if h == "" {
		return noCommit
	}
	return h
}

// unlink is `envmgr dotfiles unlink [--dry-run]`: it acts only on envmgr's
// record (no CheckRepoDir; the guard still protects the repository), never
// forces (copies are kept) and always restores the backups. The record is
// checked against the limits first.
func (x *dotfilesRun) unlink() Result {
	repo, err := x.b.RepoDir("") // unlink works with no repository registered, as Service.Unlink does
	registered := err == nil
	if !registered {
		repo = ""
	}
	home, err := x.b.HomeDir()
	if err != nil {
		return failWith(err)
	}
	rec, err := x.b.LoadApplied()
	if err != nil {
		return failWith(err)
	}
	sh := shaper{home: home, repo: repo}
	newer := map[string]int{}
	var probe []DotfilesEntry
	for _, l := range rec.Links {
		newer[l.Dest] = len(l.Others)
		src := l.Src
		if src == "" && l.Intent != nil {
			src = l.Intent.Src
		}
		e := sh.dest(l.Dest)
		e.Src, e.Backup, e.NewerBackups = sh.repoRel(src), baseName(l.Backup), len(l.Others)
		probe = append(probe, e)
	}
	if err := worstCase(probe).CheckLimits(); err != nil {
		return failWith(err)
	}
	res, err := x.b.Unlink(x.ctx, dotfiles.UnlinkOptions{DryRun: x.job.Args.DryRun})
	out := &DotfilesResult{Registered: registered, Recorded: res.Recorded}
	for _, a := range res.Actions {
		e := sh.action(a)
		e.Dest, e.State = "", ""
		e.Src = sh.repoRel(a.Item.Src)
		e.NewerBackups = newer[a.Item.Dest]
		out.Entries = append(out.Entries, e)
	}
	switch code := dotfilesCodeOf(err); {
	case err == nil:
		if out.CheckLimits() != nil {
			return Result{Error: "the dotfiles operation failed on this machine"}
		}
		return Result{OK: true, Dotfiles: out}
	case code == CodeStopped:
		return x.stopped(out)
	default:
		return failWith(err)
	}
}

// shaper turns plan items and actions into answer entries: manifest text as
// written (escaped), the destination as "~/..." inside the home folder or
// only its base name outside it, base names of backups, a source relative to
// the repository, closed codes; never a Detail, Note or error text.
type shaper struct {
	home string // what ~ means (absolute)
	repo string // the registered repository ("" when none)
}

// item is a status entry.
func (s shaper) item(it dotfiles.Item) DotfilesEntry {
	e := s.dest(it.Dest)
	e.Src = manifestSrc(it.Link.Src)
	e.Dest = dotfiles.Printable(it.Link.Dest)
	if isDotfilesState(string(it.State)) {
		e.State = string(it.State)
	}
	return e
}

// action is a plan, link or unlink entry.
func (s shaper) action(a dotfiles.Action) DotfilesEntry {
	e := s.item(a.Item)
	e.Op = a.Op
	e.Backup = baseName(a.Backup)
	e.Failed = a.Err != nil
	e.Reason = entryReason(a)
	return e
}

func (s shaper) actions(acts []dotfiles.Action) []DotfilesEntry {
	var out []DotfilesEntry
	for _, a := range acts {
		out = append(out, s.action(a))
	}
	return out
}

// dest is an entry with Target (or Name) for the resolved destination d.
func (s shaper) dest(d string) DotfilesEntry {
	if d == "" {
		return DotfilesEntry{}
	}
	if t := s.target(d); t != "" {
		return DotfilesEntry{Target: t}
	}
	return DotfilesEntry{Name: baseName(d)}
}

// target is d as "~/..." ("~\..." on Windows) when it lies inside the home
// folder (not at it), else "".
func (s shaper) target(d string) string {
	if s.home == "" || !filepath.IsAbs(d) || !filepath.IsAbs(s.home) {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(s.home), filepath.Clean(d))
	if err != nil || rel == "." || filepath.IsAbs(rel) || hasDotDot(rel) {
		return ""
	}
	t := dotfiles.Printable("~" + string(filepath.Separator) + rel)
	if hasDotDot(t) {
		return ""
	}
	return t
}

// repoRel is src (absolute) relative to the registered repository with
// forward slashes, "" outside it or with no repository registered.
func (s shaper) repoRel(src string) string {
	if s.repo == "" || src == "" || !filepath.IsAbs(src) {
		return ""
	}
	rel, err := filepath.Rel(filepath.Clean(s.repo), filepath.Clean(src))
	if err != nil || rel == "." || filepath.IsAbs(rel) || hasDotDot(rel) {
		return ""
	}
	out := dotfiles.Printable(filepath.ToSlash(rel))
	if !safeRelative(out) {
		return ""
	}
	return out
}

// manifestSrc is a manifest source in its clean form with forward slashes
// (the manifest keeps it inside the repository), escaped; "" for a form that
// could read as absolute or climbing.
func manifestSrc(src string) string {
	if src == "" {
		return ""
	}
	out := dotfiles.Printable(filepath.ToSlash(filepath.Clean(filepath.FromSlash(src))))
	if !safeRelative(out) {
		return ""
	}
	return out
}

// safeRelative reports whether p reads as a relative path on every system:
// no leading separator, no drive or UNC form, no ".." element.
func safeRelative(p string) bool {
	if p == "" || p == "." || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) || strings.Contains(p, ":") {
		return false
	}
	return !hasDotDot(p) // dotfiles_validate.go: a ".." element, either separator
}

// baseName is the base name of p, escaped; "" when it is empty, "." or "..",
// or holds a separator or a colon (also through escaping).
func baseName(p string) string {
	if p == "" {
		return ""
	}
	b := dotfiles.Printable(filepath.Base(p))
	if b == "." || b == ".." || strings.ContainsAny(b, `/\:`) {
		return ""
	}
	return b
}

// entryReason is the reason an action is sent with: its own when it is one
// of the closed list, else ReasonOther for a failed, refused or kept entry
// (and for an unknown one), else none.
func entryReason(a dotfiles.Action) string {
	r := a.Reason
	if r != "" && !isDotfilesReason(r) {
		return dotfiles.ReasonOther
	}
	if r == "" && (a.Err != nil || a.Op == "kept" || a.Op == "failed") {
		return dotfiles.ReasonOther
	}
	return r
}

// worstCase is entries as they could grow in the real run (the longest op
// and reason, failed, newer backups counted, a backup name of the longest
// base name a common filesystem allows where none is known yet), so a check
// before acting also holds for the answer after it.
func worstCase(entries []DotfilesEntry) *DotfilesResult {
	longOp, longReason := longest(dotfilesOps), longest(dotfilesReasons)
	out := &DotfilesResult{Registered: true, Mode: DotfilesModeLink, PlanID: strings.Repeat("0", dotfiles.PlanIDLen), Recorded: len(entries)}
	for _, e := range entries {
		e.Op, e.Reason, e.Failed = longOp, longReason, true
		if e.State == "" {
			e.State = longest(dotfilesStates)
		}
		if e.Backup == "" {
			e.Backup = strings.Repeat("b", maxBaseName)
		}
		if e.NewerBackups == 0 {
			e.NewerBackups = 1
		}
		out.Entries = append(out.Entries, e)
	}
	return out
}

// maxBaseName is the longest file name (in bytes) of the common filesystems.
const maxBaseName = 255

func longest(list []string) string {
	l := ""
	for _, s := range list {
		if len(s) > len(l) {
			l = s
		}
	}
	return l
}

// dotfilesJobLine is the agent log's one line for a dotfiles job: the op, the
// plan id's first 12 hex digits, the mode, how many entries changed or
// failed, and the code. No path, no entry name and no text the parent sent
// (the op is one of the known ones, the plan id was validated).
func dotfilesJobLine(job Job, res Result) string {
	op := "unknown"
	if _, known := dotfilesTimings[job.Op]; known {
		op = job.Op
	}
	plan, mode, code := "-", "-", "-"
	changed, failed := 0, 0
	if d := res.Dotfiles; d != nil {
		if dotfiles.ValidPlanID(d.PlanID) {
			plan = d.PlanID[:12]
		}
		if isDotfilesMode(d.Mode) {
			mode = d.Mode
		}
		for _, e := range d.Entries {
			if job.changesChild() && isDotfilesChangeOp(e.Op) {
				changed++
			}
			if e.Failed {
				failed++
			}
		}
		if d.Pulled != nil && d.Pulled.From != d.Pulled.To {
			changed++
		}
	}
	if plan == "-" && dotfiles.ValidPlanID(job.Args.PlanID) {
		plan = job.Args.PlanID[:12]
	}
	if mode == "-" && (job.Op == OpDotfilesPlan || job.Op == OpDotfilesLink) {
		mode = dotfilesModeOf(job.Args.Copy)
	}
	if isDotfilesCode(res.Code) {
		code = res.Code
	}
	return fmt.Sprintf("parent op=%s plan=%s mode=%s changed=%d failed=%d code=%s ok=%v", op, plan, mode, changed, failed, code, res.OK)
}

// The agent's logger travels to a dotfiles job in its context, so git's
// output of a pull reaches the agent log (Target has no logger).
type dotfilesLogKey struct{}

func withDotfilesLog(ctx context.Context, l *log.Logger) context.Context {
	if l == nil {
		return ctx
	}
	return context.WithValue(ctx, dotfilesLogKey{}, l)
}

// dotfilesLogf writes one line to the agent's log the job's context carries
// (nothing without one). The line stays on this machine.
func dotfilesLogf(ctx context.Context, format string, args ...any) {
	if l, _ := ctx.Value(dotfilesLogKey{}).(*log.Logger); l != nil {
		l.Printf(format, args...)
	}
}

// allowanceProblem says why the allowance could not be read, for this
// machine's agent log: an error of the file system or of the allow under way
// as it is (escaped; a path of this machine at most), a decoding error of
// parent.json only by its kind and where it is, so that no value of the file
// (the credential above all) ever reaches the log.
func allowanceProblem(err error) string {
	var syntax *json.SyntaxError
	var kind *json.UnmarshalTypeError
	var when *time.ParseError
	switch {
	case errors.As(err, &syntax):
		return fmt.Sprintf("%s is not valid JSON (at byte %d)", bindingFile, syntax.Offset)
	case errors.As(err, &kind):
		return fmt.Sprintf("a field of %s has the wrong type (%s)", bindingFile, dotfiles.Printable(kind.Field))
	case errors.As(err, &when):
		return fmt.Sprintf("a time in %s cannot be read", bindingFile)
	}
	return dotfiles.Printable(err.Error())
}

// dotfilesLogFrom is the writer for git's output: each line goes to the
// agent's logger escaped and capped, at most maxGitLogLines lines per run;
// io.Discard without a logger.
func dotfilesLogFrom(ctx context.Context) io.Writer {
	l, _ := ctx.Value(dotfilesLogKey{}).(*log.Logger)
	if l == nil {
		return io.Discard
	}
	return &gitLogWriter{log: l}
}

const (
	maxGitLogLines    = 200
	maxGitLogLineSize = 512
)

// gitLogWriter logs what git writes line by line. internal/dotfiles has
// redacted the remote's credentials before it gets here.
type gitLogWriter struct {
	mu    sync.Mutex
	log   *log.Logger
	buf   bytes.Buffer
	lines int
}

func (w *gitLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexAny(p, "\r\n")
		if i < 0 {
			w.keep(p)
			break
		}
		w.keep(p[:i])
		w.logLine()
		p = p[i+1:]
	}
	return n, nil
}

func (w *gitLogWriter) keep(p []byte) {
	if room := maxGitLogLineSize - w.buf.Len(); room > 0 {
		w.buf.Write(p[:min(len(p), room)])
	}
}

// flush logs a last line that ended without a newline.
func (w *gitLogWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.logLine()
}

func (w *gitLogWriter) logLine() {
	line := strings.TrimSpace(w.buf.String())
	w.buf.Reset()
	if line == "" || w.lines > maxGitLogLines {
		return
	}
	w.lines++
	if w.lines > maxGitLogLines {
		w.log.Printf("dotfiles git: (more output not logged)")
		return
	}
	w.log.Printf("dotfiles git: %s", dotfiles.Printable(line))
}
