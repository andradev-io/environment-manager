package dotfiles

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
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
	StateSkipped     State = "skipped"     // the entry is for another OS
	StateRefused     State = "refused"     // dest or src breaks a safety rule; never written
	StateInterrupted State = "interrupted" // an earlier link stopped half way; link completes it, unlink undoes it
)

// tmpSuffix names the folder or file a copy is written to before it is
// renamed into place.
const tmpSuffix = ".envmgr-tmp"

// Item is one manifest entry resolved for this machine.
type Item struct {
	Link   Link
	Src    string // absolute path inside the repository
	Dest   string // absolute destination
	Real   string // where dest really is (its parent folders resolved); shown when it differs
	State  State
	Detail string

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
		d, err := ExpandDest(l.Dest, g.Home, env)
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
	loc, err := locate(it.Dest)
	if err != nil {
		it.State, it.Detail = StateRefused, err.Error()
		return
	}
	it.loc, it.located, it.Real = loc, true, loc.String()
	if err := g.checkDest(loc); err != nil {
		it.State, it.Detail = StateRefused, "dest "+err.Error()
		return
	}
	if i := applied.find(it.Dest); i >= 0 && applied.Links[i].Intent != nil {
		it.State, it.Detail = StateInterrupted, interruptedDetail(applied.Links[i])
		return
	}
	if _, err := os.Lstat(it.Src); err != nil {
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
	if b := rec.Intent.Backup; b != "" && exists(b) {
		d += "; the original is at " + b
	}
	return d
}

func inspect(src, dest string, applied Applied) (State, string) {
	fi, err := os.Lstat(dest)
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
		t, _ := os.Readlink(dest)
		return StateWrongLink, "points to " + t
	}
	if i := applied.find(dest); i >= 0 && applied.Links[i].Mode == "copy" {
		return StateCopied, ""
	}
	return StateConflict, "exists and was not created by envmgr"
}

// linksTo reports whether the symlink at dest resolves to src.
func linksTo(dest, src string) bool {
	a, errA := filepath.EvalSymlinks(dest)
	b, errB := filepath.EvalSymlinks(src)
	if errA == nil && errB == nil {
		return samePath(a, b)
	}
	t, err := os.Readlink(dest)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(dest), t)
	}
	return samePath(t, src)
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// Options change how Link and Unlink act.
type Options struct {
	DryRun bool
	Copy   bool // copy instead of symlink
	Now    func() time.Time
	Guard  Guard               // required: every write is checked against it again
	Save   func(Applied) error // persists the record; Apply calls it before and after each entry

	fault func(stage string) error // tests: fail (or, with errStop, stop dead) at a stage
}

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
}

// Apply makes every applicable entry point at the repository. Whatever is in
// the way is moved to a timestamped backup first. Errors are per entry; the
// rest go on. Each entry is checked again right before it is written, and the
// record is saved (opt.Save) before and after each write, so an interrupted
// run leaves an intent that the next link completes or unlink undoes.
func Apply(items []Item, applied *Applied, opt Options) []Action {
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	acts := make([]Action, 0, len(items))
	for _, it := range items {
		a := Action{Item: it}
		switch it.State {
		case StateSkipped:
			a.Op = "skipped"
		case StateSrcGone:
			a.Op = "failed"
			a.Err = fmt.Errorf("%s is not in the repository", it.Link.Src)
		case StateRefused:
			a.Op = "failed"
			a.Err = fmt.Errorf("refused: %s", it.Detail)
		case StateOK, StateCopied:
			a.Op = "ok"
		default:
			a = (&linker{opt: opt, applied: applied, now: now()}).place(it)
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
}

func (l *linker) save() error {
	if l.opt.Save == nil || l.opt.DryRun {
		return nil
	}
	return l.opt.Save(*l.applied)
}

func fail(it Item, backup string, err error) Action {
	return Action{Item: it, Op: "failed", Backup: backup, Err: err}
}

func (l *linker) place(it Item) Action {
	g := l.opt.Guard
	if g.Home == "" {
		return fail(it, "", errors.New("no guard given: refusing to write"))
	}
	mode, op := "symlink", "linked"
	if l.opt.Copy {
		mode, op = "copy", "copied"
	}
	if it.State == StateInterrupted {
		if l.opt.DryRun {
			return Action{Item: it, Op: "would-complete"}
		}
		if i := l.applied.find(it.Dest); i >= 0 && l.applied.Links[i].Intent != nil {
			rec, keep, err := settle(l.applied.Links[i], false)
			if err != nil {
				return fail(it, "", fmt.Errorf("completing the interrupted link: %w", err))
			}
			if keep {
				l.applied.Links[i] = rec
			} else {
				l.applied.drop(it.Dest)
			}
			if err := l.save(); err != nil {
				return fail(it, "", fmt.Errorf("saving the record: %w", err))
			}
		}
		g.examine(&it, *l.applied)
		switch it.State {
		case StateOK, StateCopied:
			return Action{Item: it, Op: "completed"}
		case StateMissing, StateConflict, StateWrongLink:
		default:
			return fail(it, "", fmt.Errorf("after the interrupted link it is %s: %s", it.State, it.Detail))
		}
	} else if !l.opt.DryRun {
		cur := it
		g.examine(&cur, *l.applied)
		if cur.State != it.State || !samePath(cur.Real, it.Real) {
			return fail(it, "", fmt.Errorf("changed since it was checked: now %s %s%s", cur.State, cur.Real, paren(cur.Detail)))
		}
	}
	if l.opt.Copy {
		if err := g.checkTree(it.Src); err != nil {
			return fail(it, "", fmt.Errorf("refused: %w", err))
		}
	}
	var backup string
	if it.State == StateWrongLink || it.State == StateConflict {
		backup = backupName(it.Dest, l.now)
	}
	if l.opt.DryRun {
		return Action{Item: it, Op: "would-" + op, Backup: backup}
	}
	tmp := ""
	if l.opt.Copy {
		tmp = it.Dest + tmpSuffix
		if exists(tmp) {
			return fail(it, "", fmt.Errorf("%s is in the way and envmgr did not make it; move it away", tmp))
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

	err := l.create(it, tmp)
	if errors.Is(err, errStop) {
		return fail(it, backup, err)
	}
	if err != nil {
		return l.undo(it, prev, had, backup, tmp, err)
	}

	// confirm
	final := AppliedLink{Src: it.Src, Dest: it.Dest, Mode: mode, Backup: backup, Real: it.Real}
	if had && prev.Backup != "" && !exists(prev.Backup) {
		prev.Backup = "" // the old backup is gone from disk: this one is the original now
	}
	if had {
		prev.Intent = nil
		final = mergeRecord(prev, final)
	}
	l.applied.put(final)
	a := Action{Item: it, Op: op, Backup: backup}
	if backup != "" && final.Backup != backup {
		a.Note = "unlink restores the older backup " + final.Backup
	}
	if err := l.save(); err != nil {
		a.Err = fmt.Errorf("%s, but saving the record failed (the next link completes it): %w", op, err)
	}
	return a
}

// create makes the parents, checks the place again and puts the link or the
// copy there (a copy is written to tmp first, then renamed into place).
func (l *linker) create(it Item, tmp string) error {
	g := l.opt.Guard
	if err := os.MkdirAll(filepath.Dir(it.Dest), 0o755); err != nil {
		return err
	}
	if err := l.opt.at("parents"); err != nil {
		return err
	}
	loc, err := locate(it.Dest)
	if err != nil {
		return err
	}
	if err := g.checkDest(loc); err != nil {
		return fmt.Errorf("refused: dest %w", err)
	}
	if !samePath(loc.String(), it.Real) {
		return fmt.Errorf("refused: %s now leads to %s", it.Dest, loc)
	}
	if exists(it.Dest) {
		return fmt.Errorf("%s appeared while linking", it.Dest)
	}
	if tmp == "" {
		err = os.Symlink(it.Src, it.Dest)
		if err != nil && runtime.GOOS == "windows" {
			err = fmt.Errorf("%w (Windows needs Developer Mode or an elevated shell to create symlinks; or use --copy)", err)
		}
	} else {
		if err = l.copyTree(it.Src, tmp); err == nil {
			if exists(it.Dest) {
				return fmt.Errorf("%s appeared while copying", it.Dest)
			}
			err = os.Rename(tmp, it.Dest)
		}
	}
	if err != nil {
		return err
	}
	return l.opt.at("place")
}

// undo puts things back after a failed write: removes envmgr's own temp copy
// and, only into an empty place, moves the original back. When that fails the
// intent stays in the record and the action names where the original is.
// Nothing is deleted to force the restore.
func (l *linker) undo(it Item, prev AppliedLink, had bool, backup, tmp string, cause error) Action {
	if tmp != "" {
		_ = os.RemoveAll(tmp) // envmgr made it in this run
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
	return fail(it, backup, fmt.Errorf("%v; putting the original back failed (%v): it is at %s", cause, restoreErr, backup))
}

// restoreInto renames backup to dest when dest is free and still where it was.
func restoreInto(g Guard, backup, dest, real string) error {
	if exists(dest) {
		return fmt.Errorf("%s is in the way", dest)
	}
	loc, err := locate(dest)
	if err != nil {
		return err
	}
	if err := g.checkDest(loc); err != nil {
		return fmt.Errorf("refused: dest %w", err)
	}
	if real != "" && !samePath(loc.String(), real) {
		return fmt.Errorf("%s now leads to %s", dest, loc)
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

// settle turns an unconfirmed intent into what really happened: envmgr's
// leftover temp copy is removed, a link or copy envmgr made is recorded, and a
// backup that was made becomes (or stays behind the older) restore target.
// keep is false when nothing is left to remember. With dry, nothing on disk
// changes.
func settle(rec AppliedLink, dry bool) (out AppliedLink, keep bool, err error) {
	in := rec.Intent
	tmpThere := in.Tmp != "" && exists(in.Tmp)
	if tmpThere && !dry {
		if err := os.RemoveAll(in.Tmp); err != nil { // envmgr's own half-written copy
			return rec, true, err
		}
	}
	out = rec
	out.Intent = nil
	backed := in.Backup != "" && exists(in.Backup)
	present, ours := false, false
	if fi, err := os.Lstat(rec.Dest); err == nil {
		present = true
		isLink := fi.Mode()&os.ModeSymlink != 0
		switch in.Mode {
		case "symlink":
			ours = isLink && linksTo(rec.Dest, in.Src)
		case "copy":
			// the copy was renamed into place: the temp is gone, and the
			// original (if there was one) had been moved away before
			ours = !isLink && !tmpThere && (in.Backup == "" || backed)
		}
	}
	if backed && out.Backup != "" && !exists(out.Backup) {
		out.Backup = "" // the older backup is gone from disk
	}
	switch {
	case ours || (backed && !present):
		next := AppliedLink{Src: in.Src, Dest: rec.Dest, Mode: in.Mode, Real: in.Real}
		if backed {
			next.Backup = in.Backup
		}
		out = mergeRecord(out, next)
	case backed: // something else took the place: only remember where the original is
		out = mergeRecord(out, AppliedLink{Src: out.Src, Dest: rec.Dest, Mode: out.Mode, Real: out.Real, Backup: in.Backup})
	}
	return out, out.Src != "" || out.Backup != "", nil
}

func backupName(dest string, now time.Time) string {
	base := dest + ".envmgr-bak-" + now.Format("20060102-150405")
	name := base
	for i := 2; ; i++ {
		if _, err := os.Lstat(name); err != nil {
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
		if rec.Intent != nil {
			settled, keep, err := settle(rec, opt.DryRun)
			if err != nil {
				acts = append(acts, Action{Item: Item{Src: rec.Intent.Src, Dest: rec.Dest}, Op: "kept", Err: err})
				continue
			}
			if !keep {
				if !opt.DryRun {
					applied.drop(rec.Dest)
				}
				acts = append(acts, Action{Item: Item{Src: rec.Intent.Src, Dest: rec.Dest}, Op: "gone", Note: "an interrupted link left nothing to undo"})
				continue
			}
			rec = settled
			if !opt.DryRun {
				applied.put(rec)
			}
		}
		acts = append(acts, unlinkOne(applied, rec, restore, force, opt))
	}
	return acts
}

func unlinkOne(applied *Applied, rec AppliedLink, restore, force bool, opt Options) Action {
	a := Action{Item: Item{Src: rec.Src, Dest: rec.Dest, Real: rec.Real}, Backup: rec.Backup}
	g := opt.Guard
	if g.Home == "" {
		a.Op, a.Err = "kept", errors.New("no guard given: refusing to remove")
		return a
	}
	loc, err := locate(rec.Dest)
	if err != nil {
		a.Op, a.Err = "kept", err
		return a
	}
	a.Item.Real = loc.String()
	if err := g.checkDest(loc); err != nil {
		a.Op, a.Err = "kept", fmt.Errorf("refused: dest %w; remove it yourself if you want it gone", err)
		return a
	}
	if rec.Real != "" && !samePath(loc.String(), rec.Real) {
		a.Op, a.Note = "kept", "a parent folder now leads to "+loc.String()+"; leaving it alone"
		return a
	}
	fi, err := os.Lstat(rec.Dest)
	isLink := err == nil && fi.Mode()&os.ModeSymlink != 0
	switch {
	case errors.Is(err, os.ErrNotExist):
		a.Op = "gone"
	case err != nil:
		a.Op, a.Err = "kept", err
	case rec.Src == "":
		a.Op, a.Note = "kept", "envmgr did not make what is there; leaving it alone"
	case rec.Mode == "symlink" && !isLink:
		a.Op, a.Note = "kept", "no longer a link; leaving it alone"
	case rec.Mode == "symlink" && !linksTo(rec.Dest, rec.Src):
		a.Op, a.Note = "kept", "now points elsewhere; leaving it alone"
	case rec.Mode == "copy" && isLink:
		a.Op, a.Note = "kept", "is now a link, not the copy envmgr made; leaving it alone"
	case rec.Mode == "copy" && !force:
		a.Op, a.Note = "kept", "is a copy and may have been edited; use --force to remove it"
	default:
		a.Op = "unlinked"
		if !opt.DryRun {
			if isLink {
				err = os.Remove(rec.Dest)
			} else {
				err = os.RemoveAll(rec.Dest)
			}
			if err != nil {
				a.Op, a.Err = "kept", err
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
			a.Err = fmt.Errorf("restoring %s: %w", rec.Backup, err)
		} else if err := restoreInto(g, rec.Backup, rec.Dest, a.Item.Real); err != nil {
			a.Err = fmt.Errorf("restoring %s: %w", rec.Backup, err)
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
			return os.MkdirAll(target, 0o755)
		}
		if err := l.opt.at("copy"); err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			t, err := os.Readlink(p)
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
