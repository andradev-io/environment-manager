package steps

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/setup"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// Hook adds the prompt hook to shell profile files through hook.Inspect and
// hook.ApplyChange (re-read before each write, one-time backup), plan section
// 5, "hook". A file envmgr must not edit (damaged block, other encoding,
// unreadable, not writable) is left alone, a line of the user's that already
// runs the hook is left alone, and a profile file inside the dotfiles
// repository is skipped unless a person says otherwise.
type Hook struct{ d *deps }

func (s *Hook) ID() setup.ID      { return setup.IDHook }
func (s *Hook) Title() string     { return "Shell hook" }
func (s *Hook) After() []setup.ID { return []setup.ID{setup.IDProfiles} }

// Programs: on Windows the system's powershell.exe reads the execution
// policy (in Detect and Prepare), also when the check step is not selected.
func (s *Hook) Programs() []string {
	if ps := s.d.sys.powerShell(); ps != "" {
		return []string{ps}
	}
	return nil
}

// hookKinds are the shells with a hook, in menu order.
var hookKinds = []shell.Kind{shell.PowerShell, shell.Bash, shell.Zsh, shell.Fish}

// hookSelection parses --hook.
func hookSelection(env *setup.Env) ([]shell.Kind, bool, error) {
	v, ok := answer(env, AnswerHookShells)
	if !ok {
		return nil, false, nil
	}
	seen := map[shell.Kind]bool{}
	for _, f := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' }) {
		k, err := shell.Parse(f)
		if err != nil {
			return nil, true, fmt.Errorf("%s: %w", AnswerHookShells, err)
		}
		if k == shell.Cmd {
			return nil, true, fmt.Errorf("%s: %w", AnswerHookShells, hook.ErrCmdUnsupported)
		}
		seen[k] = true
	}
	var out []shell.Kind
	for _, k := range hookKinds {
		if seen[k] {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return nil, true, fmt.Errorf("%s: no shell named", AnswerHookShells)
	}
	return out, true, nil
}

func installedKinds(env *setup.Env) map[shell.Kind]bool {
	m := map[shell.Kind]bool{}
	for _, s := range env.Machine.Shells {
		m[s.Kind] = true
	}
	return m
}

func (s *Hook) kindLabel(env *setup.Env, k shell.Kind) string {
	switch {
	case k == shell.PowerShell && env.HookEnv.GOOS == "windows":
		return "PowerShell (5.1 and 7 profiles)"
	case k == shell.PowerShell:
		return "PowerShell"
	case k == shell.Bash && hasShellVariant(env.Machine, shell.Bash, "git-bash"):
		return "Git Bash"
	}
	return string(k)
}

// hookCtx is what one detection read.
type hookCtx struct {
	files        map[shell.Kind][]hook.FileState
	errs         map[shell.Kind]error
	repo         string // the registered dotfiles repository ("" = none)
	policy       string // Windows PowerShell effective policy ("" = unknown or not Windows)
	policyBlocks bool
}

func (s *Hook) read(ctx context.Context, env *setup.Env) hookCtx {
	h := hookCtx{files: map[shell.Kind][]hook.FileState{}, errs: map[shell.Kind]error{}}
	if cfg, ok, err := s.d.service(env).Store.LoadConfig(); err == nil && ok {
		h.repo = cfg.Dir
	}
	if env.Machine.OS == "windows" && env.HookEnv.GOOS == "windows" {
		if p, err := s.d.executionPolicy(ctx, env); err == nil {
			h.policy, h.policyBlocks = p, policyBlocksProfiles(p)
		}
	}
	for _, k := range hookKinds {
		if err := networkLinks(env, k); err != nil {
			h.errs[k] = err // nothing of k is read: reading follows the link
			continue
		}
		fs, err := hook.Inspect(k, env.HookEnv, s.d.o.Hook)
		h.files[k], h.errs[k] = fs, err
	}
	return h
}

// networkLinks reads the links and junctions in the profile files of k
// without following them (hook.Inspect reads the files, which follows them)
// and returns an error when one leads to the network outside the places
// folders, or a name is a device: reading it could connect to that host and
// send the user's credentials.
func networkLinks(env *setup.Env, k shell.Kind) error {
	paths, err := hook.ProfilePaths(k, env.HookEnv)
	if err != nil {
		return nil // Inspect reports it
	}
	for _, p := range paths {
		_, allowed := places(env, p)
		if err := dotfiles.CheckLinks(absPath(p), allowed); err != nil {
			return fmt.Errorf("%s: %w; envmgr does not read or write it", p, err)
		}
	}
	return nil
}

// required: a file the step must write for its shell to count as done. The
// Windows PowerShell 5.1 profile is not required while its execution policy
// blocks profile scripts (the default is not to write it then).
func (h hookCtx) required(fs hook.FileState) bool {
	return !(fs.Variant == hook.VariantWindowsPowerShell && h.policyBlocks)
}

// inRepo reports whether a write to fs would land inside the dotfiles
// repository (the profile file is linked from it, or a folder above it is a
// link or junction into it). A file whose real place cannot be told is only
// compared by name (it is not written anyway; the finding says why).
func (h hookCtx) inRepo(env *setup.Env, fs hook.FileState) bool {
	real, _ := realWrite(env, fs.Path)
	return inRepoAt(h.repo, fs.Path, real)
}

// inRepoAt reports whether path, or real (where a write to it lands), lies
// inside the repository repo ("" = none registered), the repository taken as
// named and as it really is (links and junctions resolved).
func inRepoAt(repo, path, real string) bool {
	if repo == "" {
		return false
	}
	repos := []string{absPath(repo)}
	if r, err := dotfiles.RealPath(absPath(repo), dotfiles.AllowInside(absPath(repo))); err == nil {
		repos = append(repos, r)
	}
	for _, r := range repos {
		if within(absPath(path), r) || (real != "" && within(real, r)) {
			return true
		}
	}
	return false
}

// homeRoots are the home and Documents folders as named (absolute).
func homeRoots(env *setup.Env) []string {
	var out []string
	for _, d := range []string{env.HookEnv.Home, env.HookEnv.Documents} {
		if d != "" {
			out = append(out, absPath(d))
		}
	}
	return out
}

// allowAll accepts every network path: the user's own home and Documents
// folders (and a folder their shell's settings name) are looked up wherever
// they are, also on a share.
func allowAll(string) bool { return true }

// places are the folders a write to the profile file path may really land in
// without a person, resolved the same way as the file (links and junctions
// followed): the home folder and the Documents folder (PowerShell) and, for a
// file that the shell's own settings place outside them (ZDOTDIR,
// XDG_CONFIG_HOME), that file's folder. allowed is the rule for network paths
// met while resolving the file: only inside one of these folders, as named or
// resolved (a home or Documents folder on a share, or redirected to one).
func places(env *setup.Env, path string) (roots []string, allowed func(string) bool) {
	named := homeRoots(env)
	inside := false
	for _, r := range named {
		if within(absPath(path), r) {
			inside = true
		}
	}
	if !inside {
		named = append(named, filepath.Dir(absPath(path)))
	}
	all := append([]string(nil), named...)
	for _, r := range named {
		real, err := dotfiles.RealPath(r, allowAll)
		if err != nil {
			real = r // cannot be resolved (a link that leads nowhere): its name
		}
		roots = append(roots, real)
		all = append(all, real)
	}
	return roots, dotfiles.AllowInside(all...)
}

// realWrite is where a write to the profile file path lands (hook.Apply
// writes through a symlinked profile file and through linked or junctioned
// folders): the file with every link and junction resolved; for a file that
// does not exist (or a dangling link, which the write replaces), its nearest
// existing folder resolved with the rest of the name joined. Links are read
// before anything follows them: one that leads to the network outside the
// places folders is an error, and so is a part that cannot be resolved.
func realWrite(env *setup.Env, path string) (string, error) {
	return realWriteOf(env, path, path)
}

// realWriteOf resolves p (path, or a folder or file next to it) under the
// network rule of the profile file path.
func realWriteOf(env *setup.Env, path, p string) (string, error) {
	_, allowed := places(env, path)
	return dotfiles.RealPath(absPath(p), allowed)
}

// outsideHome reports whether a write to path lands outside the home folder
// (real is where it lands). A profile file that the shell's own settings
// place outside home (ZDOTDIR, XDG_CONFIG_HOME) may be in that folder, but
// not lead elsewhere.
func outsideHome(env *setup.Env, path, real string) bool {
	roots, _ := places(env, path)
	for _, r := range roots {
		if within(real, r) && !samePath(real, r) {
			return false
		}
	}
	return true
}

// writesNote names the file a write to path really changes, when it is not
// path itself or lies outside home ("" otherwise).
func writesNote(env *setup.Env, path, real string) string {
	out := outsideHome(env, path, real)
	if !out && samePath(real, absPath(path)) {
		return ""
	}
	n := "writes " + real
	if out {
		n += ", outside your home"
	}
	return n
}

// backupLine is the preview of the one-time backup of the profile file c:
// a copy of the file really written, kept next to the name the shell reads
// (really in the folder that name resolves to).
func backupLine(env *setup.Env, c hookChange, now time.Time) string {
	from := c.fs.Path
	if !samePath(c.real, absPath(c.fs.Path)) {
		from = c.real + " (through " + c.fs.Path + ")"
	}
	bak := hook.BackupName(c.fs.Path, now)
	line := from + " -> " + bak
	if dir, err := realWriteOf(env, c.fs.Path, filepath.Dir(absPath(c.fs.Path))); err == nil {
		if real := filepath.Join(dir, filepath.Base(bak)); !samePath(real, absPath(bak)) {
			line += " (really " + real + ")"
		}
	}
	return line
}

type kindState int

const (
	kindMissing kindState = iota // nothing installed
	kindDone                     // every required file loads the hook
	kindPartial                  // some files do, some do not
	kindDefect                   // a stale or damaged block, or a file envmgr must not edit
)

func (h hookCtx) kindState(k shell.Kind) kindState {
	if h.errs[k] != nil {
		return kindDefect
	}
	ok, missing, defect := 0, 0, false
	for _, fs := range h.files[k] {
		switch fs.State {
		case hook.StateCurrent, hook.StateManual:
			ok++
		case hook.StateStale, hook.StateDamaged:
			defect = true
		case hook.StateUnsupportedEncoding, hook.StateUnreadable:
			if h.required(fs) {
				defect = true
			}
		default:
			if fs.Plan(hook.OpInstall).Refused != nil {
				defect = true
			} else if h.required(fs) {
				missing++
			}
		}
	}
	switch {
	case defect:
		return kindDefect
	case missing == 0 && ok > 0:
		return kindDone
	case ok > 0:
		return kindPartial
	}
	return kindMissing
}

// hasBlock: some file of k holds envmgr's block or the user's own hook line.
func (h hookCtx) hasBlock(k shell.Kind) bool {
	for _, fs := range h.files[k] {
		switch fs.State {
		case hook.StateCurrent, hook.StateStale, hook.StateDamaged, hook.StateManual:
			return true
		}
	}
	return false
}

func (s *Hook) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	sel, hasSel, err := hookSelection(env)
	if err != nil {
		return setup.Status{}, err
	}
	h := s.read(ctx, env)
	installed := installedKinds(env)
	shown := map[shell.Kind]bool{}
	for _, k := range sel {
		shown[k] = true
	}
	if !hasSel {
		for _, k := range hookKinds {
			if installed[k] || h.hasBlock(k) {
				shown[k] = true
			}
		}
	}
	st := setup.Status{}
	var notSelected []string
	anyDone, anyDefect, allDone := false, false, true
	for _, k := range hookKinds {
		ks := h.kindState(k)
		if !shown[k] {
			notSelected = append(notSelected, string(k))
			continue
		}
		switch ks {
		case kindDone:
			anyDone = true
		case kindPartial, kindDefect:
			anyDefect = true
			allDone = false
		default:
			allDone = false
		}
		st.Findings = append(st.Findings, s.findings(env, h, k, installed[k])...)
	}
	switch {
	case hasSel && allDone:
		st.State, st.Summary = setup.StateDone, "installed for "+kindNames(sel)
	case !hasSel && anyDone && !anyDefect:
		st.State, st.Summary = setup.StateDone, "installed"
	case anyDefect || anyDone:
		st.State, st.Summary = setup.StatePartial, "partly installed or out of date"
	default:
		st.State, st.Summary = setup.StateTodo, "not installed"
	}
	if len(notSelected) > 0 && !hasSel {
		st.Summary += "; not selected: " + strings.Join(notSelected, ", ")
	}
	if env.Machine.OS == "windows" {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateNotApplicable, Item: "cmd", Detail: "cmd has no prompt hook; it cannot follow the selection"})
	}
	if st.State != setup.StateDone {
		if s.d.o.Hook.Exe == "" {
			st.State, st.Summary = setup.StateBlocked, "cannot tell where this envmgr binary is"
		} else if dir, tmp := temporaryBinary(s.d.o.Hook.Exe, env.Environ, s.d.sys.tempDir()); tmp {
			st.State = setup.StateBlocked
			st.Summary = "this envmgr runs from " + dir + " (a temporary build): the hook would store a path that goes away"
			st.Findings = append(st.Findings, setup.Finding{State: setup.StateBlocked, Item: "envmgr", Detail: s.d.o.Hook.Exe,
				Fix: "install envmgr and run the installed binary: envmgr setup --step hook"})
		}
	}
	return st, ctx.Err()
}

func kindNames(ks []shell.Kind) string {
	n := make([]string, len(ks))
	for i, k := range ks {
		n[i] = string(k)
	}
	return strings.Join(n, ", ")
}

// fileWord describes one profile file for the findings and the preview.
func fileWord(fs hook.FileState) (setup.State, string) {
	switch fs.State {
	case hook.StateCurrent:
		return setup.StateDone, "installed"
	case hook.StateManual:
		return setup.StateDone, "loaded by a line of yours (" + linesText(fs.ManualLines) + "); left as it is"
	case hook.StateStale:
		return setup.StatePartial, "an old envmgr block (other binary path or format): it will be replaced"
	case hook.StateDamaged:
		return setup.StatePartial, "damaged envmgr block (" + errText(fs.Err) + "): nothing is written"
	case hook.StateUnsupportedEncoding:
		return setup.StatePartial, "not UTF-8 text (" + errText(fs.Err) + "): nothing is written"
	case hook.StateUnreadable:
		return setup.StatePartial, errText(fs.Err) + ": nothing is written"
	case hook.StateAbsent:
		return setup.StateTodo, "does not exist: it will be created"
	}
	return setup.StateTodo, "no envmgr block: it will be appended"
}

func linesText(ls []int) string {
	s := make([]string, len(ls))
	for i, l := range ls {
		s[i] = strconv.Itoa(l)
	}
	if len(s) == 1 {
		return "line " + s[0]
	}
	return "lines " + strings.Join(s, ", ")
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func variantNote(fs hook.FileState) string {
	switch fs.Variant {
	case hook.VariantWindowsPowerShell:
		return "Windows PowerShell 5.1: "
	case hook.VariantPwsh:
		return "PowerShell 7: "
	}
	return ""
}

func (s *Hook) findings(env *setup.Env, h hookCtx, k shell.Kind, installed bool) []setup.Finding {
	if err := h.errs[k]; err != nil {
		return []setup.Finding{{State: setup.StateUnknown, Item: string(k), Detail: err.Error()}}
	}
	var out []setup.Finding
	for _, fs := range h.files[k] {
		state, word := fileWord(fs)
		f := setup.Finding{State: state, Item: fs.Path, Detail: variantNote(fs) + word}
		if c := fs.Plan(hook.OpInstall); c.Refused != nil && fs.State != hook.StateDamaged && fs.State != hook.StateUnsupportedEncoding && fs.State != hook.StateUnreadable {
			f.State, f.Detail = setup.StatePartial, variantNote(fs)+hook.RefusalWord(c.Refused)+" ("+c.Refused.Error()+"): nothing is written"
		}
		switch {
		case fs.State == hook.StateDamaged:
			f.Fix = "fix or delete that marker line yourself, then: envmgr setup --step hook"
		case f.State == setup.StatePartial && fs.State != hook.StateStale:
			f.Fix = "add this line to it yourself: " + hook.ManualLine(k)
		}
		if !fs.Installed() && !h.required(fs) {
			f.State = setup.StateDone
			f.Detail += fmt.Sprintf(" (left out by default: the execution policy %s blocks profile scripts in Windows PowerShell)", h.policy)
			f.Fix = ""
		}
		if real, err := realWrite(env, fs.Path); err != nil {
			f.State = setup.StatePartial
			f.Detail += " (cannot tell where a write lands: " + err.Error() + "; nothing is written)"
			f.Fix = "add this line to it yourself: " + hook.ManualLine(k)
		} else if n := writesNote(env, fs.Path, real); n != "" {
			f.Detail += " (" + n + ")"
		}
		if h.inRepo(env, fs) {
			f.Detail += " (inside the dotfiles repository " + h.repo + ": a block with this machine's path would change the repository)"
		}
		out = append(out, f)
	}
	if !installed && len(env.Machine.Shells) > 0 {
		out = append(out, setup.Finding{State: setup.StateDone, Item: string(k), Detail: "this shell was not found on this machine"})
	}
	if k == shell.Bash && env.Machine.OS == "darwin" {
		out = append(out, setup.Finding{State: setup.StateDone, Item: "bash", Detail: "macOS terminals start login shells, which read ~/.bash_profile and not ~/.bashrc: source ~/.bashrc from ~/.bash_profile yourself if it does not already"})
	}
	return out
}

// hookChange is one profile file to write.
type hookChange struct {
	kind   shell.Kind
	fs     hook.FileState
	change hook.Change
	// real is where the write lands, as previewed; Run writes nothing when it
	// lands elsewhere then.
	real    string
	outside bool // real is outside home (never under --yes)
	// repoOK: a person chose to write this file although it lies inside the
	// dotfiles repository. Otherwise Run leaves it alone when it does.
	repoOK bool
}

func (s *Hook) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	if st.State == setup.StateDone {
		return nil, nil
	}
	kinds, fromFlag, err := hookSelection(env)
	if err != nil {
		return nil, err
	}
	if !fromFlag {
		if env.Unattended {
			return nil, skipf("no shell was requested (--hook)")
		}
		if kinds, err = s.askKinds(ctx, env, ask); err != nil {
			return nil, err
		}
	}
	h := s.read(ctx, env)
	noAsk := env.Unattended || env.PlanOnly
	var changes []hookChange
	var leftovers []setup.Leftover
	var notes []string
	for _, k := range kinds {
		if err := h.errs[k]; err != nil {
			leftovers = append(leftovers, setup.Leftover{Text: string(k) + ": " + err.Error()})
			continue
		}
		for _, fs := range h.files[k] {
			if fs.Installed() {
				continue
			}
			c := fs.Plan(hook.OpInstall)
			if c.Refused != nil {
				text := fs.Path + ": " + hook.RefusalWord(c.Refused) + " (" + c.Refused.Error() + "); nothing was written"
				cmd := hook.ManualLine(k)
				if errors.Is(c.Refused, hook.ErrDamaged) {
					text += "; fix or delete that marker line, then run envmgr setup --step hook"
					cmd = ""
				} else {
					text += "; add this line to it yourself:"
				}
				leftovers = append(leftovers, setup.Leftover{Text: text, Command: cmd})
				continue
			}
			if !c.Changed {
				continue
			}
			if !h.required(fs) {
				if noAsk {
					notes = append(notes, fs.Path+" left out: the Windows PowerShell policy "+h.policy+" blocks profile scripts")
					continue
				}
				ok, err := ask.Confirm(ctx, setup.Question{ID: qHookPolicy, Text: "Windows PowerShell's execution policy is " + h.policy +
					": with the hook in " + fs.Path + " it prints an error at every start (envmgr never changes the policy). Write that file anyway?"})
				if err != nil {
					return nil, err
				}
				if !ok {
					notes = append(notes, fs.Path+" left out (policy "+h.policy+")")
					continue
				}
			}
			real, rerr := realWrite(env, fs.Path)
			if rerr != nil {
				leftovers = append(leftovers, setup.Leftover{Text: fs.Path + ": cannot tell where a write lands (" + rerr.Error() + "); nothing was written; add this line yourself:", Command: hook.ManualLine(k)})
				continue
			}
			repoOK := false
			if inRepoAt(h.repo, fs.Path, real) {
				left := setup.Leftover{Text: fs.Path + " lies inside the dotfiles repository " + h.repo + ": add a portable line to the repository yourself", Command: hook.ManualLine(k)}
				if noAsk {
					leftovers = append(leftovers, left)
					continue
				}
				k2, err := ask.Choose(ctx, setup.Question{ID: qHookInRepo, Text: fs.Path + " is a file of your dotfiles repository (" + h.repo + "). A block with this machine's path would change the repository and differ between machines."},
					[]setup.Choice{{Key: "s", Label: "skip it (add a portable line to the repository yourself)"}, {Key: "w", Label: "write it anyway"}})
				if err != nil {
					return nil, err
				}
				if k2 != "w" {
					leftovers = append(leftovers, left)
					continue
				}
				repoOK = true
			}
			// A profile file that leads outside home (a link to a file
			// elsewhere) is written only after a person saw the real file in
			// the preview.
			outside := outsideHome(env, fs.Path, real)
			if outside && noAsk {
				leftovers = append(leftovers, setup.Leftover{Text: fs.Path + " leads to " + real + ", outside your home: --yes does not write there; run envmgr setup --step hook in a terminal, or add this line yourself:", Command: hook.ManualLine(k)})
				continue
			}
			changes = append(changes, hookChange{kind: k, fs: fs, change: c, real: real, outside: outside, repoOK: repoOK})
		}
	}
	if len(changes) == 0 {
		if len(leftovers) > 0 {
			return nil, &setup.PersonNeeded{Reason: "no profile file may be written without a person", Leftovers: leftovers}
		}
		return nil, skipf("nothing to change for %s", kindNames(kinds))
	}
	return &hookOp{s: s, env: env, changes: changes, leftovers: leftovers, notes: notes, fromFlag: fromFlag}, nil
}

func (s *Hook) askKinds(ctx context.Context, env *setup.Env, ask setup.Asker) ([]shell.Kind, error) {
	installed := installedKinds(env)
	var cands []shell.Kind
	for _, k := range hookKinds {
		if installed[k] || len(env.Machine.Shells) == 0 {
			cands = append(cands, k)
		}
	}
	if len(cands) == 0 {
		cands = hookKinds
	}
	choices := make([]setup.Choice, len(cands))
	for i, k := range cands {
		choices[i] = setup.Choice{Key: strconv.Itoa(i + 1), Label: s.kindLabel(env, k)}
	}
	keys, err := ask.ChooseMany(ctx, setup.Question{ID: AnswerHookShells, Text: "Which shells should follow the selection?"}, choices)
	if err != nil {
		return nil, err
	}
	var out []shell.Kind
	for _, key := range keys {
		if i, err := strconv.Atoi(key); err == nil && i >= 1 && i <= len(cands) {
			out = append(out, cands[i-1])
		}
	}
	if len(out) == 0 {
		return nil, setup.ErrSkip
	}
	return out, nil
}

type hookOp struct {
	s         *Hook
	env       *setup.Env
	changes   []hookChange
	leftovers []setup.Leftover
	notes     []string
	fromFlag  bool
}

func changeWord(fs hook.FileState) string {
	switch fs.State {
	case hook.StateAbsent:
		return "create"
	case hook.StateStale:
		return "replace the old block"
	}
	return "append the block"
}

func (o *hookOp) Preview() []setup.Action {
	var acts []setup.Action
	now := o.s.d.now()
	for _, k := range hookKinds {
		var parts, backups []string
		n := 0
		for _, c := range o.changes {
			if c.kind != k {
				continue
			}
			n++
			word := variantNote(c.fs) + changeWord(c.fs)
			if note := writesNote(o.env, c.fs.Path, c.real); note != "" {
				word += "; " + note
			}
			parts = append(parts, c.fs.Path+" ("+word+")")
			if need, err := hook.NeedsBackup(c.change); err == nil && need {
				backups = append(backups, backupLine(o.env, c, now))
			}
		}
		if n == 0 {
			continue
		}
		summary := "add the hook for " + string(k) + ": " + strings.Join(parts, "; ")
		if n < len(o.filesOf(k)) {
			summary += " (only these; the command writes every profile file of the shell)"
		}
		acts = append(acts, setup.Action{
			Summary:  summary,
			Command:  []string{"envmgr", "hook", string(k), "--install"},
			Backups:  backups,
			Elevated: elevated(o.env),
		})
	}
	for _, n := range o.notes {
		acts = append(acts, setup.Action{Summary: n, Elevated: elevated(o.env)})
	}
	return acts
}

// filesOf counts the profile files of k.
func (o *hookOp) filesOf(k shell.Kind) []string {
	paths, _ := hook.ProfilePaths(k, o.env.HookEnv)
	return paths
}

func (o *hookOp) Confirmation() setup.Question {
	unattended := o.fromFlag
	for _, c := range o.changes {
		if c.outside || c.repoOK {
			unattended = false // only a person may allow these
		}
	}
	return setup.Question{ID: qHookConfirm, Text: "Add the hook to these files?", Unattended: unattended}
}

// moved says why c may no longer be written ("" = it may): the file a write
// lands in is not the previewed one (a link was pointed elsewhere), it now
// lies inside the dotfiles repository without a person's choice, or it now
// leads outside home. hook.ApplyChange then still checks the content.
func (o *hookOp) moved(c hookChange, repo string, unattended bool) string {
	cur, err := realWrite(o.env, c.fs.Path)
	switch {
	case err != nil:
		return "cannot tell where a write lands now (" + err.Error() + ")"
	case !samePath(cur, c.real):
		return "it now leads to " + cur + ", not " + c.real + " as previewed"
	case inRepoAt(repo, c.fs.Path, cur) && !c.repoOK:
		return "it now lies inside the dotfiles repository " + repo
	case outsideHome(o.env, c.fs.Path, cur) != c.outside, unattended && c.outside:
		return "it leads outside your home (" + cur + ")"
	}
	return ""
}

var reloadHint = map[shell.Kind]string{
	shell.PowerShell: ". $PROFILE",
	shell.Bash:       "source ~/.bashrc",
	shell.Zsh:        "source ~/.zshrc",
	shell.Fish:       "source ~/.config/fish/config.fish",
}

func (o *hookOp) Run(ctx context.Context, term setup.IO) setup.Result {
	res := setup.Result{Leftovers: o.leftovers}
	written := map[shell.Kind]bool{}
	failed := 0
	// The registered repository now (an earlier step, or someone else, may
	// have changed it since the preview).
	repo := ""
	if cfg, ok, err := o.s.d.service(o.env).Store.LoadConfig(); err == nil && ok {
		repo = cfg.Dir
	}
	for _, c := range o.changes {
		if ctx.Err() != nil {
			res.Outcome, res.Err = setup.Interrupted, ctx.Err()
			break
		}
		if why := o.moved(c, repo, term.Unattended); why != "" {
			failed++
			fmt.Fprintf(term.Err, "  changed: %s: %s; nothing was written\n", printable(c.fs.Path), printable(why))
			continue
		}
		backup, err := hook.ApplyChange(c.change, hook.ApplyOptions{Now: o.s.d.o.Now})
		if backup != "" {
			fmt.Fprintf(term.Err, "  kept a copy of %s as %s\n", printable(c.fs.Path), printable(backup))
		}
		if err != nil {
			failed++
			fmt.Fprintf(term.Err, "  %s: %s: %s; nothing was written\n", hook.RefusalWord(err), printable(c.fs.Path), printable(err.Error()))
			continue
		}
		written[c.kind] = true
		res.Changed = append(res.Changed, c.fs.Path)
		fmt.Fprintf(term.Err, "  %s: %s\n", hook.DescribeChange(c.change, hook.OpInstall), printable(c.fs.Path))
	}
	for _, k := range hookKinds {
		if written[k] {
			res.Restarts = append(res.Restarts, setup.Restart{Kind: setup.RestartShell,
				Reason: fmt.Sprintf("the hook was added to the %s profile: open a new %s or reload it (%s); envmgr cannot tell whether a running shell already loads it", k, k, reloadHint[k])})
		}
	}
	switch {
	case res.Outcome == setup.Interrupted:
	case failed > 0:
		res.Outcome, res.Err = setup.Failed, fmt.Errorf("%s left unchanged", plural(failed, "profile file", "profile files"))
	case len(o.leftovers) > 0:
		res.Outcome = setup.NeedsPerson
	default:
		res.Outcome = setup.Done
	}
	return res
}
