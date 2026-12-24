package dotfiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/andradev-io/environment-manager/internal/execpath"
)

// State is how one manifest entry looks on this machine.
type State string

const (
	StateOK          State = "ok"          // dest is a link to src
	StateCopied      State = "copied"      // dest is a copy envmgr made
	StateMissing     State = "missing"     // dest does not exist
	StateWrongLink   State = "wrong-link"  // dest is a link to something else
	StateConflict    State = "conflict"    // dest is a real file or directory
	StateSrcGone     State = "src-missing" // src is not in the repository
	StateSkipped     State = "skipped"     // the entry is for another OS, or a command it requires is not installed
	StateRefused     State = "refused"     // dest or src breaks a safety rule; never written
	StateInterrupted State = "interrupted" // an earlier link stopped half way; link completes it, unlink undoes it
)

// tmpSuffix starts the name of the folder or file a copy is written to before
// it is renamed into place: <dest>.envmgr-tmp-<16 hex> (see tmpName).
const tmpSuffix = ".envmgr-tmp"

// Item is one manifest entry resolved for this machine.
type Item struct {
	Link   Link
	Src    string // absolute path inside the repository
	Dest   string // absolute destination
	Real   string // where dest really is (its parent folders resolved); shown when it differs
	State  State
	Detail string
	// Sensitive and Approved are set by Service.Plan (not BuildPlan): the
	// destination is on the sensitive list (it can run code or hold
	// credentials), and the entry is approved exactly as the manifest writes
	// it (dotfiles-approved.json, or linked by envmgr before there was one).
	Sensitive bool
	Approved  bool

	loc     spot // Real, split
	located bool
}

// BuildPlan resolves every manifest entry against the disk and the guard.
// A manifest where one destination is, or lies inside, another is refused.
func BuildPlan(m Manifest, goos string, g Guard, env func(string) string, applied Applied) ([]Item, error) {
	if g.Repo == "" || g.Home == "" {
		return nil, errors.New("dotfiles: the repository and the home folder are required")
	}
	items := make([]Item, 0, len(m.Links))
	for _, l := range m.Links {
		it := Item{Link: l, Src: filepath.Join(g.Repo, filepath.FromSlash(l.Src))}
		if !l.appliesTo(goos) {
			it.State = StateSkipped
			it.Dest = l.Dest
			it.Detail = "only for " + fmt.Sprint(l.OS)
			items = append(items, it)
			continue
		}
		if missing := missingCommand(l.Requires, goos, env); missing != "" {
			it.State = StateSkipped
			it.Dest = l.Dest
			it.Detail = "needs " + missing + ", which is not installed"
			items = append(items, it)
			continue
		}
		d, err := ExpandDest(l.Dest, g.Home, env)
		var refused *refusedDest
		if errors.As(err, &refused) {
			// shown as written: the manifest's text, never a variable's value
			it.State, it.Dest, it.Detail = StateRefused, l.Dest, refused.Error()
			items = append(items, it)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", l.Src, err)
		}
		it.Dest = d
		g.examine(&it, applied)
		items = append(items, it)
	}
	if err := nested(items); err != nil {
		return nil, err
	}
	return items, nil
}

// examine sets the state of one entry: where it really is, the safety rules,
// an interrupted record, then what is on disk.
func (g Guard) examine(it *Item, applied Applied) {
	it.Real, it.located = "", false
	loc, located, err := g.where(it.Dest)
	if located {
		it.loc, it.located, it.Real = loc, true, loc.String()
	}
	if err != nil {
		it.State, it.Detail = StateRefused, err.Error()
		return
	}
	if i := applied.find(it.Dest); i >= 0 && applied.Links[i].Intent != nil {
		it.State, it.Detail = StateInterrupted, interruptedDetail(applied.Links[i])
		return
	}
	// before anything looks the source up: a link in it to the network is
	// not followed
	if err := g.checkLinks(it.Src); err != nil {
		it.State, it.Detail = StateRefused, "src "+err.Error()
		return
	}
	if _, err := lstat(it.Src); err != nil {
		it.State, it.Detail = StateSrcGone, "not in the repository"
		return
	}
	if err := g.checkSrc(it.Src); err != nil {
		it.State, it.Detail = StateRefused, err.Error()
		return
	}
	it.State, it.Detail = inspect(it.Src, it.Dest, applied)
}

func interruptedDetail(rec AppliedLink) string {
	d := "an earlier link stopped half way; link completes it, unlink undoes it"
	if b := rec.Intent.Backup; b != "" && ownBackup(rec.Dest, b) && exists(b) {
		d += "; the original is at " + b
	}
	return d
}

func inspect(src, dest string, applied Applied) (State, string) {
	fi, err := lstat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return StateMissing, ""
	}
	if err != nil {
		return StateConflict, err.Error()
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		if linksTo(dest, src) {
			return StateOK, ""
		}
		t, _ := readlink(dest)
		return StateWrongLink, "points to " + t
	}
	if fi.Mode()&os.ModeIrregular != 0 {
		// a junction (or another reparse point): never something envmgr
		// made, also where the record says a copy was (envmgr copies into a
		// new folder); link moves it aside, it is not followed
		d := "exists and was not created by envmgr (a junction or another special file"
		if t, err := readlink(dest); err == nil {
			d += " leading to " + t
		}
		return StateConflict, d + ")"
	}
	if i := applied.find(dest); i >= 0 && applied.Links[i].Mode == "copy" {
		return StateCopied, ""
	}
	return StateConflict, "exists and was not created by envmgr"
}

// linksTo reports whether the symlink at dest resolves to src. Links are
// followed only when none of them leads to a network or device path;
// otherwise the link's target as written is compared.
func linksTo(dest, src string) bool {
	if remoteLink(dest, noRemote) == nil && remoteLink(src, noRemote) == nil {
		// finalPath, not EvalSymlinks: it follows junctions on Windows too
		a, errA := finalPath(dest)
		b, errB := finalPath(src)
		if errA == nil && errB == nil {
			return samePath(a, b)
		}
	}
	t, err := readlink(dest)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(dest), t)
	}
	return samePath(t, src)
}

func exists(p string) bool {
	_, err := lstat(p)
	return err == nil
}

// Options change how Link and Unlink act.
type Options struct {
	DryRun bool
	Copy   bool // copy instead of symlink
	Now    func() time.Time
	Guard  Guard               // required: every write is checked against it again
	Save   func(Applied) error // persists the record; Apply calls it before and after each entry
	// HoldSensitive is LinkOptions.HoldSensitive (Link only).
	HoldSensitive bool

	ctx   context.Context          // Service: once done, no further entry is started (the current one finishes or is undone)
	fault func(stage string) error // tests: fail (or, with errStop, stop dead) at a stage
}

// stopped reports whether the context of a Service call is done, so that no
// further entry may start.
func (o Options) stopped() bool { return o.ctx != nil && o.ctx.Err() != nil }

// errStop, returned by a test fault, ends Apply at once with no clean-up, as
// a killed process would.
var errStop = errors.New("stopped")

func (o Options) at(stage string) error {
	if o.fault == nil {
		return nil
	}
	return o.fault(stage)
}

// Action is what Link or Unlink did (or would do) for one entry.
type Action struct {
	Item   Item
	Op     string // linked, copied, ok, skipped, unlinked, restored, kept ...
	Backup string
	Note   string // why an entry was left alone (not a failure)
	Err    error
	// Reason is a closed code (the Reason* constants) for a failed, refused
	// or kept entry, set beside Err or Note. It adds no message and changes no
	// behaviour; a parent's panel explains an entry only by state, op and
	// reason, never by the Err or Note text, which stays on this machine. ""
	// means no reason was given (sent to a parent as ReasonOther).
	Reason string
}

// Reasons of Action.Reason (admin panel phase E). Every value is one of
// these; a parent refuses an answer with any other (the list a parent
// accepts is in internal/remote/dotfiles_proto.go).
const (
	ReasonSymlinkNotPermitted = "symlink_not_permitted" // the system refused to create a symlink (Windows without Developer Mode)
	ReasonChangedSinceChecked = "changed_since_checked" // the entry changed between the plan and the write
	ReasonParentChanged       = "parent_changed"        // a parent folder now leads somewhere else
	ReasonRefused             = "refused"               // a safety rule refused the destination or the source
	ReasonNeedsApproval       = "needs_approval"        // a sensitive destination nobody approved on this machine (LinkOptions.HoldSensitive)
	ReasonNotInRepository     = "not_in_repository"     // the source is not in the repository
	ReasonNotMadeByEnvmgr     = "not_made_by_envmgr"    // what is at the destination is not something envmgr made
	ReasonChangedSinceLinked  = "changed_since_linked"  // no longer the link or copy envmgr made
	ReasonCopyKept            = "copy_kept"             // a copy is kept (it may have been edited)
	ReasonNothingToUndo       = "nothing_to_undo"       // an interrupted link left nothing to undo
	ReasonOther               = "other"                 // anything else (the cause stays in the log)
)

// reasonedError is err with the Action.Reason it gives; its message is err's
// and errors.Is and errors.As see through it.
type reasonedError struct {
	reason string
	err    error
}

func (e *reasonedError) Error() string { return e.err.Error() }
func (e *reasonedError) Unwrap() error { return e.err }

// withReason gives err a reason (nil stays nil).
func withReason(reason string, err error) error {
	if err == nil {
		return nil
	}
	return &reasonedError{reason, err}
}

// reasonOf is the reason err was given, else def.
func reasonOf(err error, def string) string {
	var r *reasonedError
	if errors.As(err, &r) {
		return r.reason
	}
	return def
}

// stateReason is the reason for an entry left in state st.
func stateReason(st State) string {
	switch st {
	case StateRefused:
		return ReasonRefused
	case StateSrcGone:
		return ReasonNotInRepository
	}
	return ReasonOther
}

// symlinkReason is the reason for a failed os.Symlink: the system does not
// let this user make symlinks (Windows without Developer Mode or an
// elevated shell: ERROR_PRIVILEGE_NOT_HELD; elsewhere EPERM, also a file
// system that has no symlinks), else other. A folder the user may not write
// to (EACCES, ERROR_ACCESS_DENIED) is other: a symlink is not what is
// refused there.
func symlinkReason(err error) string { return symlinkReasonOn(runtime.GOOS, err) }

// symlinkReasonOn is symlinkReason for the system goos.
func symlinkReasonOn(goos string, err error) string {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return ReasonOther
	}
	notPermitted := syscall.EPERM
	if goos == "windows" {
		notPermitted = errPrivilegeNotHeld
	}
	if errno == notPermitted {
		return ReasonSymlinkNotPermitted
	}
	return ReasonOther
}

// errPrivilegeNotHeld is ERROR_PRIVILEGE_NOT_HELD, what Windows answers a
// symlink made without the right.
const errPrivilegeNotHeld = syscall.Errno(1314)

// errHeldSensitive is the error of an entry HoldSensitive left alone.
var errHeldSensitive = errors.New("a sensitive destination (it can run code or hold credentials) not approved on this machine; run `envmgr dotfiles link` here to approve it")

// Apply makes every applicable entry point at the repository. Whatever is in
// the way is moved to a timestamped backup first. Errors are per entry; the
// rest go on. Each entry is checked again right before it is written, and the
// record is saved (opt.Save) before and after each write, so an interrupted
// run leaves an intent that the next link completes or unlink undoes.
//
// A dry run writes nothing and leaves applied as it is. It reports each entry
// as planned, with the op, the backup and the reason the real run would give;
// an interrupted entry is settled on a copy of the record and looked at again
// for that, as the real run does, without touching the disk.
func Apply(items []Item, applied *Applied, opt Options) []Action {
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	acts := make([]Action, 0, len(items))
	for _, it := range items {
		if opt.stopped() {
			break
		}
		a := Action{Item: it}
		switch it.State {
		case StateSkipped:
			a.Op = "skipped"
		case StateSrcGone:
			a.Op = "failed"
			a.Err = fmt.Errorf("%s is not in the repository", it.Link.Src)
			a.Reason = ReasonNotInRepository
		case StateRefused:
			a.Op = "failed"
			a.Err = fmt.Errorf("refused: %s", it.Detail)
			a.Reason = ReasonRefused
		case StateOK, StateCopied:
			a.Op = "ok"
		default:
			if opt.HoldSensitive && it.Sensitive && !it.Approved {
				a.Op, a.Err, a.Reason = "failed", errHeldSensitive, ReasonNeedsApproval
				break
			}
			a = (&linker{opt: opt, applied: applied, now: now()}).place(it)
			if opt.DryRun {
				a.Item = it // as planned: an interrupted entry stays shown as interrupted
			}
		}
		acts = append(acts, a)
		if errors.Is(a.Err, errStop) {
			return acts
		}
	}
	return acts
}

type linker struct {
	opt     Options
	applied *Applied
	now     time.Time
	tmpMade bool // this run created the temp copy (exclusive create)
}

func (l *linker) save() error {
	if l.opt.Save == nil || l.opt.DryRun {
		return nil
	}
	return l.opt.Save(*l.applied)
}

// fail is a failed action; its reason is the one err was given (withReason),
// else other.
func fail(it Item, backup string, err error) Action {
	return Action{Item: it, Op: "failed", Backup: backup, Err: err, Reason: reasonOf(err, ReasonOther)}
}

func (l *linker) place(it Item) Action {
	g := l.opt.Guard
	if g.Home == "" {
		return fail(it, "", withReason(ReasonRefused, errors.New("no guard given: refusing to write")))
	}
	mode, op := "symlink", "linked"
	if l.opt.Copy {
		mode, op = "copy", "copied"
	}
	var note string // what settling an interrupted link left alone
	if it.State == StateInterrupted {
		// A dry run does the same on a copy of the record and settles
		// without touching the disk (settle with dry), so that it gives the
		// op, the backup and the reason the real run would give (Apply then
		// shows the entry as planned).
		applied := l.applied
		if l.opt.DryRun {
			c := l.applied.clone()
			applied = &c
		}
		previewed := it.Real
		if i := applied.find(it.Dest); i >= 0 && applied.Links[i].Intent != nil {
			if r := applied.Links[i].Intent.Real; r != "" && !samePath(r, it.Real) {
				return fail(it, "", withReason(ReasonParentChanged, fmt.Errorf("a parent folder now leads to %s, not to %s as when the link started; leaving it alone", it.Real, r)))
			}
			rec, keep, n, err := settle(g, applied.Links[i], l.opt.DryRun)
			if err != nil {
				return fail(it, "", fmt.Errorf("completing the interrupted link: %w", err))
			}
			note = n
			if keep {
				applied.Links[i] = rec
			} else {
				applied.drop(it.Dest)
			}
			if err := l.save(); err != nil {
				return fail(it, "", fmt.Errorf("saving the record: %w", err))
			}
		}
		g.examine(&it, *applied)
		if !samePath(it.Real, previewed) {
			return Action{Item: it, Op: "failed", Note: note, Err: fmt.Errorf("changed since it was checked: now leads to %s", it.Real), Reason: ReasonParentChanged}
		}
		switch it.State {
		case StateOK, StateCopied:
			if l.opt.DryRun {
				return Action{Item: it, Op: "would-complete", Note: note}
			}
			return Action{Item: it, Op: "completed", Note: note}
		case StateMissing, StateConflict, StateWrongLink:
		default:
			return Action{Item: it, Op: "failed", Note: note, Err: fmt.Errorf("after the interrupted link it is %s: %s", it.State, it.Detail), Reason: stateReason(it.State)}
		}
	} else if !l.opt.DryRun {
		cur := it
		g.examine(&cur, *l.applied)
		if cur.State != it.State || !samePath(cur.Real, it.Real) {
			return fail(it, "", withReason(ReasonChangedSinceChecked, fmt.Errorf("changed since it was checked: now %s %s%s", cur.State, cur.Real, paren(cur.Detail))))
		}
	}
	if l.opt.Copy {
		if err := g.checkTree(it.Src); err != nil {
			return fail(it, "", withReason(ReasonRefused, fmt.Errorf("refused: %w", err)))
		}
	}
	var backup string
	if it.State == StateWrongLink || it.State == StateConflict {
		backup = backupName(it.Dest, l.now)
	}
	if l.opt.DryRun {
		return Action{Item: it, Op: "would-" + op, Backup: backup, Note: note}
	}
	tmp := ""
	if l.opt.Copy {
		var err error
		if tmp, err = tmpName(it.Dest); err != nil {
			return fail(it, "", err)
		}
	}

	// intent first: a kill from here on leaves a record that points at everything
	prev, had := l.applied.get(it.Dest)
	rec := prev
	if !had {
		rec = AppliedLink{Dest: it.Dest}
	}
	rec.Intent = &Intent{Src: it.Src, Mode: mode, Backup: backup, Tmp: tmp, Real: it.Real}
	l.applied.put(rec)
	if err := l.save(); err != nil {
		l.revert(it.Dest, prev, had)
		return fail(it, "", fmt.Errorf("saving the record: %w", err))
	}
	if err := l.opt.at("intent"); err != nil {
		return fail(it, backup, err)
	}

	if backup != "" {
		if err := os.Rename(it.Dest, backup); err != nil {
			l.revert(it.Dest, prev, had)
			_ = l.save()
			return fail(it, "", fmt.Errorf("backing up %s: %w", it.Dest, err))
		}
	}
	if err := l.opt.at("backup"); err != nil {
		if errors.Is(err, errStop) {
			return fail(it, backup, err)
		}
		return l.undo(it, prev, had, backup, tmp, err)
	}

	sum, err := l.create(it, tmp)
	if errors.Is(err, errStop) {
		return fail(it, backup, err)
	}
	if err != nil {
		return l.undo(it, prev, had, backup, tmp, err)
	}

	// confirm
	final := AppliedLink{Src: it.Src, Dest: it.Dest, Mode: mode, Backup: backup, Real: it.Real, Sum: sum}
	if had && prev.Backup != "" && !exists(prev.Backup) {
		prev.Backup = "" // the old backup is gone from disk: this one is the original now
	}
	if had {
		prev.Intent = nil
		final = mergeRecord(prev, final)
	}
	l.applied.put(final)
	a := Action{Item: it, Op: op, Backup: backup, Note: note}
	if backup != "" && final.Backup != backup {
		a.Note = joinNotes(a.Note, "unlink restores the older backup "+final.Backup)
	}
	if err := l.save(); err != nil {
		a.Err = fmt.Errorf("%s, but saving the record failed (the next link completes it): %w", op, err)
		a.Reason = ReasonOther
	}
	return a
}

// create makes the parents, checks the place again and puts the link or the
// copy there. A copy is written to tmp (created exclusively), its fingerprint
// is saved in the intent, and then it is renamed into place; the fingerprint
// is how a later run tells envmgr's copy from a file someone put there.
func (l *linker) create(it Item, tmp string) (sum string, err error) {
	g := l.opt.Guard
	if err := os.MkdirAll(filepath.Dir(it.Dest), 0o755); err != nil {
		return "", err
	}
	if err := l.opt.at("parents"); err != nil {
		return "", err
	}
	loc, _, err := g.where(it.Dest)
	if err != nil {
		return "", withReason(ReasonRefused, fmt.Errorf("refused: %w", err))
	}
	if !samePath(loc.String(), it.Real) {
		return "", withReason(ReasonParentChanged, fmt.Errorf("refused: %s now leads to %s", it.Dest, loc))
	}
	if exists(it.Dest) {
		return "", withReason(ReasonChangedSinceChecked, fmt.Errorf("%s appeared while linking", it.Dest))
	}
	if tmp == "" {
		err = os.Symlink(it.Src, it.Dest)
		reason := symlinkReason(err)
		if err != nil && reason == ReasonSymlinkNotPermitted && runtime.GOOS == "windows" {
			err = fmt.Errorf("%w (Windows needs Developer Mode or an elevated shell to create symlinks; or use --copy)", err)
		}
		if err != nil {
			return "", withReason(reason, err)
		}
		return "", l.opt.at("place")
	}
	if err := l.copyTree(it.Src, tmp); err != nil {
		return "", err
	}
	if sum, err = fingerprint(tmp); err != nil {
		return "", err
	}
	if i := l.applied.find(it.Dest); i >= 0 && l.applied.Links[i].Intent != nil {
		l.applied.Links[i].Intent.Sum = sum
	}
	if err := l.save(); err != nil {
		return "", fmt.Errorf("saving the record: %w", err)
	}
	if err := l.opt.at("copied"); err != nil {
		return "", err
	}
	if exists(it.Dest) {
		return "", withReason(ReasonChangedSinceChecked, fmt.Errorf("%s appeared while copying", it.Dest))
	}
	if err := os.Rename(tmp, it.Dest); err != nil {
		return "", err
	}
	return sum, l.opt.at("place")
}

// undo puts things back after a failed write: removes the temp copy envmgr
// made in this run and, only into an empty place, moves the original back.
// When that fails the intent stays in the record and the action names where
// the original is. Nothing is deleted to force the restore.
func (l *linker) undo(it Item, prev AppliedLink, had bool, backup, tmp string, cause error) Action {
	if tmp != "" && l.tmpMade {
		_ = os.RemoveAll(tmp) // created exclusively by this run
	}
	if backup == "" {
		l.revert(it.Dest, prev, had)
		_ = l.save()
		return fail(it, "", cause)
	}
	restoreErr := l.opt.at("restore")
	if restoreErr == nil {
		restoreErr = restoreInto(l.opt.Guard, backup, it.Dest, it.Real)
	}
	if restoreErr == nil {
		l.revert(it.Dest, prev, had)
		_ = l.save()
		return fail(it, "", cause)
	}
	_ = l.save() // the intent keeps the backup path
	a := fail(it, backup, fmt.Errorf("%v; putting the original back failed (%v): it is at %s", cause, restoreErr, backup))
	a.Reason = reasonOf(cause, ReasonOther)
	return a
}

// restoreInto renames backup to dest when backup is a name envmgr gives a
// backup of dest, dest is free, allowed, and still where it was.
func restoreInto(g Guard, backup, dest, real string) error {
	if !ownBackup(dest, backup) {
		return withReason(ReasonRefused, fmt.Errorf("refused: %s is not a backup name envmgr makes for %s", backup, dest))
	}
	if exists(dest) {
		return withReason(ReasonChangedSinceChecked, fmt.Errorf("%s is in the way", dest))
	}
	loc, _, err := g.where(dest)
	if err != nil {
		return withReason(ReasonRefused, fmt.Errorf("refused: %w", err))
	}
	if real != "" && !samePath(loc.String(), real) {
		return withReason(ReasonParentChanged, fmt.Errorf("%s now leads to %s", dest, loc))
	}
	return os.Rename(backup, dest)
}

func (l *linker) revert(dest string, prev AppliedLink, had bool) {
	if had {
		l.applied.put(prev)
	} else {
		l.applied.drop(dest)
	}
}

// settle turns an unconfirmed intent into what can be shown to have happened.
// A temp is removed only when it is one envmgr makes for this destination
// (Guard.ownTmp); a link is envmgr's when it points at the source; a copy is
// envmgr's only when its fingerprint is the one saved before the rename. Any
// other thing at the destination is left alone and named in note, and a backup
// that was made stays recorded as the restore target. keep is false when
// nothing is left to remember. With dry, nothing on disk changes.
func settle(g Guard, rec AppliedLink, dry bool) (out AppliedLink, keep bool, note string, err error) {
	in := rec.Intent
	var notes []string
	tmpThere := false
	if in.Tmp != "" && exists(in.Tmp) {
		if err := g.ownTmp(rec.Dest, in.Tmp, in.Real); err != nil {
			notes = append(notes, "left "+in.Tmp+" alone ("+err.Error()+")")
		} else {
			tmpThere = true
			if !dry {
				if err := os.RemoveAll(in.Tmp); err != nil { // envmgr's own half-written copy
					return rec, true, "", err
				}
			}
		}
	}
	out = rec
	out.Intent = nil
	backed := false
	if in.Backup != "" {
		if ownBackup(rec.Dest, in.Backup) {
			backed = exists(in.Backup)
		} else {
			notes = append(notes, "ignored the backup "+in.Backup+" named in the record (not a name envmgr makes)")
		}
	}
	present, ours := false, false
	if fi, err := lstat(rec.Dest); err == nil {
		present = true
		isLink := fi.Mode()&os.ModeSymlink != 0
		switch in.Mode {
		case "symlink":
			ours = isLink && linksTo(rec.Dest, in.Src)
		case "copy":
			if !isLink && !tmpThere && in.Sum != "" {
				sum, err := fingerprint(rec.Dest)
				ours = err == nil && sum == in.Sum
			}
		}
		if !ours {
			notes = append(notes, "what is at "+rec.Dest+" is not something envmgr can show it made, so it is not treated as envmgr's")
		}
	}
	if backed && out.Backup != "" && !exists(out.Backup) {
		out.Backup = "" // the older backup is gone from disk
	}
	switch {
	case ours || (backed && !present):
		next := AppliedLink{Src: in.Src, Dest: rec.Dest, Mode: in.Mode, Real: in.Real}
		if ours && in.Mode == "copy" {
			next.Sum = in.Sum
		}
		if backed {
			next.Backup = in.Backup
		}
		out = mergeRecord(out, next)
	case backed: // something else took the place: only remember where the original is
		out = mergeRecord(out, AppliedLink{Src: out.Src, Dest: rec.Dest, Mode: out.Mode, Real: out.Real, Sum: out.Sum, Backup: in.Backup})
	}
	if backed && !ours && present {
		notes = append(notes, "the original stays at "+in.Backup)
	}
	return out, out.Src != "" || out.Backup != "", strings.Join(notes, "; "), nil
}

// fingerprint hashes a file or a tree (names, kinds, link targets, sizes and
// contents; links are not followed).
func fingerprint(p string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p, q)
		rel = filepath.ToSlash(rel)
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			t, err := readlink(q)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "L %q %q\n", rel, t)
		case d.IsDir():
			fmt.Fprintf(h, "D %q\n", rel)
		case d.Type().IsRegular():
			f, err := os.Open(q)
			if err != nil {
				return err
			}
			defer f.Close()
			fi, err := f.Stat()
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "F %q %d\n", rel, fi.Size())
			if _, err := io.Copy(h, f); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s is not a file, folder or link", q)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func joinNotes(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "; " + b
}

func backupName(dest string, now time.Time) string {
	base := dest + ".envmgr-bak-" + now.Format("20060102-150405")
	name := base
	for i := 2; ; i++ {
		if _, err := lstat(name); err != nil {
			return name // free (or unreadable: the rename then reports it)
		}
		name = fmt.Sprintf("%s-%d", base, i)
	}
}

// Unlink removes what envmgr created (and still matches the record) and puts
// back the backup unless restore is false. Copies are kept unless force is set,
// since they may have been edited. Each entry is checked against opt.Guard
// right before it is removed or restored.
func Unlink(applied *Applied, restore, force bool, opt Options) []Action {
	var acts []Action
	for _, rec := range append([]AppliedLink(nil), applied.Links...) {
		if opt.stopped() {
			break
		}
		if rec.Intent != nil {
			settled, keep, note, err := settle(opt.Guard, rec, opt.DryRun)
			if err != nil {
				acts = append(acts, Action{Item: Item{Src: rec.Intent.Src, Dest: rec.Dest}, Op: "kept", Err: err, Reason: ReasonOther})
				continue
			}
			if !keep {
				if !opt.DryRun {
					applied.drop(rec.Dest)
				}
				acts = append(acts, Action{Item: Item{Src: rec.Intent.Src, Dest: rec.Dest}, Op: "gone", Note: joinNotes("an interrupted link left nothing to undo", note), Reason: ReasonNothingToUndo})
				continue
			}
			rec = settled
			if !opt.DryRun {
				applied.put(rec)
			}
			a := unlinkOne(applied, rec, restore, force, opt)
			a.Note = joinNotes(a.Note, note)
			acts = append(acts, a)
			continue
		}
		acts = append(acts, unlinkOne(applied, rec, restore, force, opt))
	}
	return acts
}

func unlinkOne(applied *Applied, rec AppliedLink, restore, force bool, opt Options) Action {
	a := Action{Item: Item{Src: rec.Src, Dest: rec.Dest, Real: rec.Real}, Backup: rec.Backup}
	g := opt.Guard
	if g.Home == "" {
		a.Op, a.Err, a.Reason = "kept", errors.New("no guard given: refusing to remove"), ReasonRefused
		return a
	}
	loc, located, err := g.where(rec.Dest)
	if located {
		a.Item.Real = loc.String()
	}
	if err != nil {
		a.Op, a.Err, a.Reason = "kept", fmt.Errorf("refused: %w; remove it yourself if you want it gone", err), ReasonRefused
		return a
	}
	if restore && rec.Backup != "" && !ownBackup(rec.Dest, rec.Backup) {
		a.Op, a.Err, a.Reason = "kept", fmt.Errorf("refused: the record names %s as the backup, which is not a name envmgr makes for this destination", rec.Backup), ReasonRefused
		return a
	}
	if rec.Real != "" && !samePath(loc.String(), rec.Real) {
		a.Op, a.Note, a.Reason = "kept", "a parent folder now leads to "+loc.String()+"; leaving it alone", ReasonParentChanged
		return a
	}
	fi, err := lstat(rec.Dest)
	isLink := err == nil && fi.Mode()&os.ModeSymlink != 0
	isJunction := err == nil && fi.Mode()&os.ModeIrregular != 0 // or another reparse point
	switch {
	case errors.Is(err, os.ErrNotExist):
		a.Op = "gone"
	case err != nil:
		a.Op, a.Err, a.Reason = "kept", err, ReasonOther
	case rec.Src == "":
		a.Op, a.Note, a.Reason = "kept", "envmgr did not make what is there; leaving it alone", ReasonNotMadeByEnvmgr
	case rec.Mode == "symlink" && !isLink:
		a.Op, a.Note, a.Reason = "kept", "no longer a link; leaving it alone", ReasonChangedSinceLinked
	case rec.Mode == "symlink" && !linksTo(rec.Dest, rec.Src):
		a.Op, a.Note, a.Reason = "kept", "now points elsewhere; leaving it alone", ReasonChangedSinceLinked
	case rec.Mode == "copy" && (isLink || isJunction):
		a.Op, a.Note, a.Reason = "kept", "is now a link or junction, not the copy envmgr made; leaving it alone", ReasonChangedSinceLinked
	case rec.Mode == "copy" && !force:
		a.Op, a.Note, a.Reason = "kept", "is a copy and may have been edited; use --force to remove it", ReasonCopyKept
	default:
		a.Op = "unlinked"
		if !opt.DryRun {
			if isLink {
				err = os.Remove(rec.Dest)
			} else {
				err = os.RemoveAll(rec.Dest)
			}
			if err != nil {
				a.Op, a.Err, a.Reason = "kept", err, ReasonOther
			}
		}
	}
	if a.Err != nil || a.Op == "kept" {
		return a
	}
	if restore && rec.Backup != "" && exists(rec.Backup) {
		if opt.DryRun {
			a.Op += "+would-restore"
		} else if err := opt.at("unlink-restore"); err != nil {
			a.Err, a.Reason = fmt.Errorf("restoring %s: %w", rec.Backup, err), ReasonOther
		} else if err := restoreInto(g, rec.Backup, rec.Dest, a.Item.Real); err != nil {
			a.Err, a.Reason = fmt.Errorf("restoring %s: %w", rec.Backup, err), reasonOf(err, ReasonOther)
		} else {
			a.Op += "+restored"
		}
	}
	if len(rec.Others) > 0 && a.Err == nil {
		a.Note = "newer backups left in place: " + strings.Join(rec.Others, ", ")
	}
	if !opt.DryRun && a.Err == nil {
		applied.drop(rec.Dest)
	}
	return a
}

// copyTree copies a file or a directory tree from src (links resolved at the
// top) to dest. Links inside are recreated as written (Guard.checkTree has
// checked them).
func (l *linker) copyTree(src, dest string) error {
	root, err := finalPath(src)
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			if err := os.Mkdir(target, 0o755); err != nil { // exclusive: never into an existing folder
				return err
			}
			l.tmpMade = l.tmpMade || rel == "."
			return nil
		}
		if err := l.opt.at("copy"); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			t, err := readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(t, target)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		fi, err := in.Stat()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, fi.Mode().Perm())
		if err != nil {
			return err
		}
		l.tmpMade = l.tmpMade || rel == "."
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

func paren(s string) string {
	if s == "" {
		return ""
	}
	return " (" + s + ")"
}

// missingCommand returns the first command of names that is not on PATH, or
// "". It only looks the names up (execpath never runs anything, never takes
// the current directory or a batch file).
func missingCommand(names []string, goos string, env func(string) string) string {
	if len(names) == 0 {
		return ""
	}
	if env == nil {
		env = os.Getenv
	}
	list := []string{"PATH=" + env("PATH")}
	if goos == "windows" {
		list = append(list, "PATHEXT="+env("PATHEXT"))
	}
	sys := execpath.System{GOOS: goos, Stat: os.Stat}
	for _, n := range names {
		if _, ok := sys.Find(list, n); !ok {
			return n
		}
	}
	return ""
}
