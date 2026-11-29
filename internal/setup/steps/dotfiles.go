package steps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// cloneTimeout bounds an unattended clone (git may not prompt then, but a
// slow or silent server must not hang the run).
const cloneTimeout = 15 * time.Minute

// Dotfiles registers or clones the dotfiles repository (plan section 5,
// "dotfiles"). It never deletes a folder and never pulls.
type Dotfiles struct{ d *deps }

func (s *Dotfiles) ID() setup.ID      { return setup.IDDotfiles }
func (s *Dotfiles) Title() string     { return "Dotfiles" }
func (s *Dotfiles) After() []setup.ID { return nil }

// Programs: a clone runs git (found on PATH).
func (s *Dotfiles) Programs() []string { return []string{"git"} }

// destKind is what is at a clone destination.
type destKind int

const (
	destFree     destKind = iota // missing, or an empty folder
	destMatch                    // a complete checkout of the requested source
	destFound                    // a complete checkout with a manifest (no source requested)
	destOccupied                 // anything else: never touched
)

// dotfilesFacts is what Detect and Prepare read from disk.
type dotfilesFacts struct {
	cfgPath    string
	cfg        dotfiles.Config
	registered bool
	cfgErr     error

	folderGone  bool  // registered folder does not exist
	manifestErr error // registered repository's manifest does not load

	source    string // --dotfiles ("" = none)
	register  bool   // source is an existing folder
	sourceErr error  // the folder given does not load (no manifest...)

	dest     string // clone destination (--dotfiles-dir or ~/dotfiles)
	destErr  error
	destKind destKind
	destNote string
	checkout checkout

	git        string // git on PATH ("" = not found)
	gitBlocked string // why git may not run ("" = it may)
}

func (s *Dotfiles) facts(env *setup.Env) dotfilesFacts {
	svc := s.d.service(env)
	f := dotfilesFacts{cfgPath: filepath.Join(svc.Store.Dir, "dotfiles.json")}
	f.cfg, f.registered, f.cfgErr = svc.Store.LoadConfig()
	if f.registered {
		if fi, err := os.Stat(f.cfg.Dir); err != nil || !fi.IsDir() {
			f.folderGone = true
		} else if _, err := dotfiles.LoadManifest(f.cfg.Dir); err != nil {
			f.manifestErr = err
		}
	}
	if p, err := s.d.sys.lookPath("git"); err == nil {
		f.git = p
	}
	switch {
	case f.git == "":
		f.gitBlocked = "git is not installed or not on PATH"
	case env.ProgramsNotAllowed:
		f.gitBlocked = "git may not run as administrator in this run"
	}
	f.source, _ = answer(env, AnswerDotfilesSource)
	if f.source != "" {
		if fi, err := os.Stat(expandHome(f.source, env.Home)); err == nil && fi.IsDir() {
			f.register = true
			f.source = absPath(expandHome(f.source, env.Home))
			_, f.sourceErr = dotfiles.LoadManifest(f.source)
		}
	}
	if d, ok := answer(env, AnswerDotfilesDir); ok {
		f.dest = absPath(expandHome(d, env.Home))
	} else {
		f.dest, f.destErr = svc.DefaultCloneDest()
	}
	if f.destErr == nil {
		f.destKind, f.destNote, f.checkout = inspectDest(f.dest, f.source)
	}
	return f
}

// expandHome expands a leading ~ to home (what a person types at a prompt).
func expandHome(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(home, p[2:])
	}
	return p
}

// inspectDest classifies a clone destination for source ("" = no source
// requested).
func inspectDest(dest, source string) (destKind, string, checkout) {
	fi, err := os.Stat(dest)
	if errors.Is(err, os.ErrNotExist) {
		return destFree, "", checkout{}
	}
	if err != nil {
		return destOccupied, err.Error(), checkout{}
	}
	if !fi.IsDir() {
		return destOccupied, "it is a file", checkout{}
	}
	ents, err := os.ReadDir(dest)
	if err != nil {
		return destOccupied, err.Error(), checkout{}
	}
	if len(ents) == 0 {
		return destFree, "", checkout{}
	}
	co := readCheckout(dest)
	complete := co.IsRepo && co.HasHEAD
	if complete {
		if _, err := dotfiles.LoadManifest(dest); err != nil {
			complete = false
		}
	}
	switch {
	case source != "" && complete && sameSource(co.Origin, source):
		return destMatch, "a finished clone of it that is not registered", co
	case source == "" && complete:
		return destFound, "a dotfiles checkout that is not registered", co
	case co.IsRepo && !co.HasHEAD:
		return destOccupied, "a git folder without a commit (a clone that did not finish?)", co
	case co.IsRepo && source != "" && !sameSource(co.Origin, source):
		return destOccupied, "a checkout of another repository", co
	}
	return destOccupied, "not empty", co
}

func (s *Dotfiles) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	f := s.facts(env)
	st := s.status(env, f)
	if env.Machine.WSL && f.registered && strings.HasPrefix(filepath.ToSlash(f.cfg.Dir), "/mnt/") {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateDone, Item: "WSL", Detail: "the repository is on a Windows drive (" + f.cfg.Dir + "): links there are slow and may not behave like Linux files"})
	}
	return st, ctx.Err()
}

func (s *Dotfiles) status(env *setup.Env, f dotfilesFacts) setup.Status {
	home := env.Home
	switch {
	case f.cfgErr != nil:
		return setup.Status{State: setup.StateUnknown, Summary: "dotfiles.json cannot be read",
			Findings: []setup.Finding{{State: setup.StateUnknown, Item: f.cfgPath, Detail: f.cfgErr.Error(),
				Fix: "look at that file and fix or remove it yourself; envmgr does not overwrite it"}}}
	case f.registered && f.folderGone:
		fix := "register another folder: envmgr dotfiles register <dir>"
		if f.cfg.Source != "" {
			fix = "clone it again: envmgr dotfiles clone " + redact(f.cfg.Source) + " " + f.cfg.Dir + "; or " + fix
		}
		return setup.Status{State: setup.StatePartial, Summary: "the registered folder is gone",
			Findings: []setup.Finding{{State: setup.StatePartial, Item: homeShort(f.cfg.Dir, home), Detail: "registered, but the folder does not exist", Fix: fix}}}
	case f.registered && f.manifestErr != nil:
		return setup.Status{State: setup.StatePartial, Summary: "the manifest of the registered repository cannot be used",
			Findings: []setup.Finding{{State: setup.StatePartial, Item: homeShort(f.cfg.Dir, home), Detail: f.manifestErr.Error(),
				Fix: `add a "links" section to ` + dotfiles.ManifestFile + `, e.g. {"links": [{"src": ".gitconfig", "dest": "~/.gitconfig"}]}; see envmgr dotfiles --help`}}}
	case f.registered:
		st := setup.Status{State: setup.StateDone, Summary: "registered: " + homeShort(f.cfg.Dir, home)}
		detail := "registered"
		if f.cfg.Source != "" {
			detail += ", cloned from " + redact(f.cfg.Source)
		}
		st.Findings = []setup.Finding{{State: setup.StateDone, Item: homeShort(f.cfg.Dir, home), Detail: detail}}
		if f.source != "" && !s.sameAsRegistered(f) {
			st.Findings = append(st.Findings, setup.Finding{State: setup.StateBlocked, Item: "--dotfiles", Detail: "asks for " + s.requested(f) + ", but another repository is registered",
				Fix: "to change it, run envmgr dotfiles register <dir> (or clone) yourself"})
		}
		return st
	}

	// Not registered.
	if f.source != "" && f.register {
		if f.sourceErr != nil {
			return setup.Status{State: setup.StateBlocked, Summary: "the folder given cannot be registered",
				Findings: []setup.Finding{{State: setup.StateBlocked, Item: homeShort(f.source, home), Detail: f.sourceErr.Error(),
					Fix: `add a "links" section to its ` + dotfiles.ManifestFile + `, or name another folder`}}}
		}
		return setup.Status{State: setup.StateTodo, Summary: "no repository registered; will register " + homeShort(f.source, home)}
	}
	if f.source != "" {
		if f.destErr != nil {
			return setup.Status{State: setup.StateUnknown, Summary: "no clone destination: " + f.destErr.Error()}
		}
		switch f.destKind {
		case destMatch:
			return setup.Status{State: setup.StatePartial, Summary: "cloned but not registered",
				Findings: []setup.Finding{{State: setup.StatePartial, Item: homeShort(f.dest, home), Detail: f.destNote, Fix: "envmgr dotfiles register " + f.dest}}}
		case destOccupied:
			return setup.Status{State: setup.StateBlocked, Summary: "the clone destination is not empty",
				Findings: []setup.Finding{{State: setup.StateBlocked, Item: homeShort(f.dest, home), Detail: f.destNote,
					Fix: "choose another folder (--dotfiles-dir), or remove it yourself; envmgr never deletes it"}}}
		}
		if f.gitBlocked != "" {
			return setup.Status{State: setup.StateBlocked, Summary: "cannot clone: " + f.gitBlocked,
				Findings: []setup.Finding{{State: setup.StateBlocked, Item: "git", Detail: f.gitBlocked, Fix: s.gitFix(env, f)}}}
		}
		return setup.Status{State: setup.StateTodo, Summary: "no repository registered; will clone " + redact(f.source)}
	}
	st := setup.Status{State: setup.StateTodo, Summary: "no repository registered"}
	switch {
	case f.destErr != nil:
	case f.destKind == destFound:
		st.State = setup.StatePartial
		st.Summary = "a checkout at " + homeShort(f.dest, home) + " is not registered"
		st.Findings = append(st.Findings, setup.Finding{State: setup.StatePartial, Item: homeShort(f.dest, home), Detail: f.destNote + originNote(f.checkout), Fix: "envmgr dotfiles register " + f.dest})
	case f.destKind == destOccupied:
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateDone, Item: homeShort(f.dest, home), Detail: f.destNote + ": a clone needs another folder"})
	}
	if f.gitBlocked != "" {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateDone, Item: "git", Detail: f.gitBlocked + ": cloning is not possible, registering a folder works"})
	}
	return st
}

func originNote(c checkout) string {
	if c.Origin == "" {
		return ""
	}
	return " (origin " + redact(c.Origin) + ")"
}

func (s *Dotfiles) gitFix(env *setup.Env, f dotfilesFacts) string {
	if f.git == "" {
		return gitInstallHint
	}
	return "run envmgr setup in a normal (not elevated) terminal, or allow it to run git"
}

// requested shows what --dotfiles asks for.
func (s *Dotfiles) requested(f dotfilesFacts) string {
	if f.register {
		return f.source
	}
	return redact(f.source)
}

// sameAsRegistered: --dotfiles names the registered repository (its folder,
// or the source it was cloned from).
func (s *Dotfiles) sameAsRegistered(f dotfilesFacts) bool {
	if f.register {
		return samePath(f.source, f.cfg.Dir)
	}
	return sameSource(f.cfg.Source, f.source)
}

func (s *Dotfiles) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	f := s.facts(env)
	switch {
	case f.cfgErr != nil:
		return nil, &setup.PersonNeeded{Reason: "dotfiles.json cannot be read: " + f.cfgErr.Error(),
			Leftovers: []setup.Leftover{{Text: "fix or remove " + f.cfgPath + " yourself (envmgr does not overwrite it)"}}}
	case f.registered && f.folderGone:
		return s.prepareGone(ctx, env, f, ask)
	case f.registered && f.manifestErr != nil:
		return nil, nil // needs a person: the fix is in the repository
	case f.registered:
		if f.source != "" && !s.sameAsRegistered(f) {
			return nil, &setup.PersonNeeded{Reason: "another dotfiles repository is registered (" + f.cfg.Dir + "); --dotfiles " + s.requested(f) + " was not used",
				Leftovers: []setup.Leftover{{Text: "to use the new one, register or clone it yourself", Command: s.equivalent(env, f)}}}
		}
		return nil, nil
	}
	if f.source != "" {
		return s.prepareRequested(env, f)
	}
	if env.Unattended {
		return nil, skipf("no repository was requested (--dotfiles)")
	}
	return s.prepareAsk(ctx, env, f, ask)
}

// equivalent is the command that does what --dotfiles asks for.
func (s *Dotfiles) equivalent(env *setup.Env, f dotfilesFacts) string {
	argv := append([]string{"envmgr", "dotfiles"}, s.d.homeArgs(env)...)
	if f.register {
		argv = append(argv, "register", f.source)
	} else {
		argv = append(argv, "clone", redact(f.source), f.dest)
	}
	return setup.FormatCommand(env.Machine.OS, argv)
}

// prepareRequested: --dotfiles was given and nothing is registered. Detect
// already blocked what cannot be done.
func (s *Dotfiles) prepareRequested(env *setup.Env, f dotfilesFacts) (setup.Operation, error) {
	switch {
	case f.register:
		if f.sourceErr != nil {
			return nil, &setup.PersonNeeded{Reason: f.sourceErr.Error()}
		}
		return s.op(env, opRegister, "", f.source, true), nil
	case f.destErr != nil:
		return nil, f.destErr
	case f.destKind == destMatch:
		return s.op(env, opRegister, "", f.dest, true), nil
	case f.destKind != destFree:
		return nil, &setup.PersonNeeded{Reason: "the clone destination " + f.dest + " is not empty (" + f.destNote + ")"}
	case f.gitBlocked != "":
		return nil, &setup.PersonNeeded{Reason: "cannot clone: " + f.gitBlocked, Leftovers: []setup.Leftover{{Text: s.gitFix(env, f)}}}
	}
	return s.op(env, opClone, f.source, f.dest, true), nil
}

// prepareGone: the registered folder is gone.
func (s *Dotfiles) prepareGone(ctx context.Context, env *setup.Env, f dotfilesFacts, ask setup.Asker) (setup.Operation, error) {
	canClone := f.cfg.Source != "" && f.gitBlocked == ""
	if env.Unattended {
		if f.source != "" && !f.register && canClone && sameSource(f.cfg.Source, f.source) {
			if k, note, _ := inspectDest(f.cfg.Dir, f.cfg.Source); k != destFree {
				return nil, &setup.PersonNeeded{Reason: f.cfg.Dir + " is in the way (" + note + ")"}
			}
			return s.op(env, opClone, f.cfg.Source, f.cfg.Dir, true).replacing(f.cfg.Dir), nil
		}
		return nil, &setup.PersonNeeded{Reason: "the registered folder " + f.cfg.Dir + " is gone; choose what to do in an attended run"}
	}
	var choices []setup.Choice
	if canClone {
		choices = append(choices, setup.Choice{Key: "1", Label: "clone it again from " + redact(f.cfg.Source) + " into " + f.cfg.Dir})
	}
	choices = append(choices, setup.Choice{Key: "2", Label: "use a folder I already have"}, setup.Choice{Key: "s", Label: "skip"})
	k, err := ask.Choose(ctx, setup.Question{ID: qDotfilesRepair, Text: "The registered dotfiles folder " + f.cfg.Dir + " is gone."}, choices)
	if err != nil {
		return nil, err
	}
	switch k {
	case "1":
		if kd, note, _ := inspectDest(f.cfg.Dir, f.cfg.Source); kd != destFree {
			return nil, &setup.PersonNeeded{Reason: f.cfg.Dir + " is in the way (" + note + ")"}
		}
		return s.op(env, opClone, f.cfg.Source, f.cfg.Dir, false).replacing(f.cfg.Dir), nil
	case "2":
		dir, err := s.askFolder(ctx, env, ask)
		if err != nil {
			return nil, err
		}
		return s.op(env, opRegister, "", dir, false).replacing(f.cfg.Dir), nil
	}
	return nil, setup.ErrSkip
}

// prepareAsk: attended, nothing registered, nothing requested.
func (s *Dotfiles) prepareAsk(ctx context.Context, env *setup.Env, f dotfilesFacts, ask setup.Asker) (setup.Operation, error) {
	var choices []setup.Choice
	if f.destErr == nil && f.destKind == destFound {
		choices = append(choices, setup.Choice{Key: "1", Label: "register the checkout at " + f.dest})
	}
	if f.gitBlocked == "" {
		choices = append(choices, setup.Choice{Key: "2", Label: "clone a repository"})
	}
	choices = append(choices, setup.Choice{Key: "3", Label: "use a folder I already have"}, setup.Choice{Key: "s", Label: "skip"})
	k, err := ask.Choose(ctx, setup.Question{ID: qDotfilesAction, Text: "No dotfiles repository is registered."}, choices)
	if err != nil {
		return nil, err
	}
	switch k {
	case "1":
		return s.op(env, opRegister, "", f.dest, false), nil
	case "2":
		src, err := ask.Input(ctx, setup.Question{ID: AnswerDotfilesSource, Text: "Repository URL"}, "", func(v string) error {
			if fi, err := os.Stat(expandHome(v, env.Home)); err == nil && fi.IsDir() {
				return errors.New("that is a folder on this machine: choose \"use a folder I already have\" for it")
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		def := ""
		if f.destErr == nil {
			def = f.dest
		}
		if d, ok := answer(env, AnswerDotfilesDir); ok {
			def = absPath(expandHome(d, env.Home))
		}
		dest, err := ask.Input(ctx, setup.Question{ID: AnswerDotfilesDir, Text: "Folder"}, def, func(v string) error {
			p := absPath(expandHome(v, env.Home))
			if k, note, _ := inspectDest(p, src); k != destFree && k != destMatch {
				return fmt.Errorf("%s is %s: choose another folder, or remove it yourself (envmgr never deletes it)", p, note)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		dest = absPath(expandHome(dest, env.Home))
		if k, _, _ := inspectDest(dest, src); k == destMatch {
			return s.op(env, opRegister, "", dest, false), nil
		}
		return s.op(env, opClone, src, dest, false), nil
	case "3":
		dir, err := s.askFolder(ctx, env, ask)
		if err != nil {
			return nil, err
		}
		return s.op(env, opRegister, "", dir, false), nil
	}
	return nil, setup.ErrSkip
}

func (s *Dotfiles) askFolder(ctx context.Context, env *setup.Env, ask setup.Asker) (string, error) {
	dir, err := ask.Input(ctx, setup.Question{ID: AnswerDotfilesSource, Text: "Folder of your dotfiles repository"}, "", func(v string) error {
		p := absPath(expandHome(v, env.Home))
		fi, err := os.Stat(p)
		if err != nil || !fi.IsDir() {
			return fmt.Errorf("%s is not a folder", p)
		}
		_, err = dotfiles.LoadManifest(p)
		return err
	})
	if err != nil {
		return "", err
	}
	return absPath(expandHome(dir, env.Home)), nil
}

func (o *dotfilesOp) replacing(dir string) *dotfilesOp { o.replaces = dir; return o }

type dotfilesOpKind int

const (
	opClone dotfilesOpKind = iota
	opRegister
)

func (s *Dotfiles) op(env *setup.Env, kind dotfilesOpKind, source, dir string, fromFlag bool) *dotfilesOp {
	return &dotfilesOp{s: s, env: env, kind: kind, source: source, dir: dir, fromFlag: fromFlag}
}

// dotfilesOp clones and registers, or registers, one repository.
type dotfilesOp struct {
	s        *Dotfiles
	env      *setup.Env
	kind     dotfilesOpKind
	source   string // clone only
	dir      string
	fromFlag bool // --dotfiles asked for exactly this
	// replaces is the registered folder this replaces because it is gone
	// ("" = nothing is registered).
	replaces string
}

// localSource: a clone from this machine (a path or file://) uses no network.
func localSource(src string) bool {
	if strings.HasPrefix(strings.ToLower(src), "file://") {
		return true
	}
	if filepath.IsAbs(src) || strings.HasPrefix(src, ".") {
		return true
	}
	return false
}

func (o *dotfilesOp) Preview() []setup.Action {
	base := append([]string{"envmgr", "dotfiles"}, o.s.d.homeArgs(o.env)...)
	if o.kind == opRegister {
		return []setup.Action{{
			Summary:  "register " + o.dir + " as your dotfiles repository",
			Command:  append(base, "register", o.dir),
			Elevated: elevated(o.env),
		}}
	}
	rs := redact(o.source)
	return []setup.Action{{
		Summary:  "clone " + rs + " into " + o.dir + " and register it",
		Command:  append(base, "clone", rs, o.dir),
		Runs:     []string{"git", "clone", "--", rs, o.dir},
		Network:  !localSource(o.source),
		Elevated: elevated(o.env),
	}}
}

func (o *dotfilesOp) Confirmation() setup.Question {
	text := "Clone and register it?"
	if o.kind == opRegister {
		text = "Register it?"
	}
	return setup.Question{ID: qDotfilesConfirm, Text: text, Unattended: o.fromFlag}
}

func (o *dotfilesOp) Run(ctx context.Context, term setup.IO) setup.Result {
	if err := ctx.Err(); err != nil {
		return setup.Result{Outcome: setup.Interrupted, Err: err}
	}
	svc := o.s.d.service(o.env)
	cfg, ok, err := svc.Store.LoadConfig()
	if err != nil {
		return setup.Result{Outcome: setup.Failed, Err: fmt.Errorf("dotfiles.json: %w; nothing was changed", err)}
	}
	switch {
	case !ok && o.replaces != "":
		return setup.Result{Outcome: setup.Failed, Err: errors.New("the registration changed meanwhile; nothing was changed")}
	case ok && o.replaces == "":
		return setup.Result{Outcome: setup.Failed, Err: fmt.Errorf("a repository was registered meanwhile (%s); nothing was changed", cfg.Dir)}
	case ok && (!samePath(cfg.Dir, o.replaces) || exists(o.replaces)):
		return setup.Result{Outcome: setup.Failed, Err: fmt.Errorf("the registration changed meanwhile (%s); nothing was changed", cfg.Dir)}
	}
	record := filepath.Join(svc.Store.Dir, "dotfiles.json")
	if o.kind == opRegister {
		if _, err := svc.Register(o.dir); err != nil {
			return setup.Result{Outcome: setup.Failed, Err: err}
		}
		o.env.NewDotfilesSource = true
		fmt.Fprintf(term.Err, "  registered %s\n", dotfiles.Printable(o.dir))
		return setup.Result{Outcome: setup.Done, Changed: []string{record}}
	}
	if k, note, _ := inspectDest(o.dir, o.source); k != destFree {
		return setup.Result{Outcome: setup.Failed, Err: fmt.Errorf("%s is %s now; nothing was cloned", o.dir, note)}
	}
	opt := dotfiles.GitOptions{Env: o.env.Environ, NoPrompt: term.Unattended}
	if term.In != nil {
		opt.Stdin = term.In
	}
	cctx := ctx
	if term.Unattended {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(ctx, cloneTimeout)
		defer cancel()
	}
	_, err = svc.Clone(cctx, o.source, o.dir, term.Err, opt)
	if err != nil {
		err = redactErr(err, o.source)
		if ctx.Err() != nil {
			return setup.Result{Outcome: setup.Interrupted, Err: err}
		}
		if exists(o.dir) && !errors.Is(err, dotfiles.ErrLocked) {
			err = fmt.Errorf("%w (whatever git left in %s stays; envmgr never deletes it)", err, o.dir)
		}
		return setup.Result{Outcome: setup.Failed, Err: err}
	}
	o.env.NewDotfilesSource = true
	return setup.Result{Outcome: setup.Done, Changed: []string{o.dir, record}}
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}
