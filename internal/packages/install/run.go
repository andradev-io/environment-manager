package install

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// Run runs the steps, in order, and nothing else: no package file or catalog
// is read again, and besides the steps only read-only queries run (presence
// just before each install and after it, the exact-name preflight again, and
// choco's folder check before each choco command). Call it only after a
// person confirmed (or under --yes / a matching --expect-plan). It runs once;
// a second call, or a Prepared made for --plan or one whose --expect-plan did
// not match, runs nothing and reports every entry with a step as not run. It
// releases the install lock when it returns.
//
// Every program gets its absolute path, a cleaned environment (root
// programs: a fixed PATH and TERM only) and a new empty working folder that
// is removed afterwards (programs run through sudo: "/"). Installers and
// sudo get the terminal (Attach); Terminal.Hold is held around each.
// Unattended, stdin is the null device.
//
// Cancelling ctx (the caller's first Ctrl-C) means "start nothing more": the
// running installer is waited for, never killed, and verified; the rest is
// not run; Report.Interrupted is set. The one program still started after a
// cancel is the listed sudo -k, which runs on every way out once sudo was
// used (a deferred call). Run installs no signal handler.
func (p *Prepared) Run(ctx context.Context, t Terminal) (rep Report) {
	p.mu.Lock()
	again := p.ran
	p.ran = true
	noRun := p.noRun
	if noRun == "" && p.lock == nil {
		// Nothing runs without the install lock held (another install could
		// run at the same time).
		noRun = "it no longer holds the install lock"
	}
	p.running = !again && noRun == ""
	p.mu.Unlock()
	defer func() {
		// The lock is released only now, even when Close was called while an
		// installer ran.
		p.mu.Lock()
		p.running = false
		p.lock.release()
		p.lock = nil
		p.mu.Unlock()
	}()
	switch {
	case again:
		return p.notRunReport("this plan already ran")
	case noRun != "":
		return p.notRunReport(noRun)
	}
	r := &runState{p: p, ctx: ctx, t: t, stopped: map[pkgid.Manager]string{}, results: map[int]Item{}}
	defer func() {
		// The safety net: whatever happened (a panic included), a sudo
		// credential envmgr may have created is dropped.
		if r.sudoUsed && !r.sudoDropped {
			r.dropSudo()
			rep.Warnings = append(rep.Warnings, r.warnings...)
		}
	}()
	for i, s := range p.steps {
		if ctx.Err() != nil {
			r.interrupted = true
			r.notStarted(i, "not started: the run was interrupted")
			break
		}
		if !r.step(s) {
			r.interrupted = true
			r.notStarted(i+1, "not started: the run was interrupted")
			break
		}
	}
	if r.sudoUsed && !r.sudoDropped {
		r.dropSudo()
	}
	r.saveGroups()
	return r.report()
}

// notRunReport reports a Prepared that runs nothing.
func (p *Prepared) notRunReport(why string) Report {
	var items []Item
	for _, e := range p.entries {
		if e.decided {
			items = append(items, e.item)
			continue
		}
		it := e.item
		it.Outcome = NotRun
		it.Reason = packages.Safe("nothing was run: " + why)
		items = append(items, it)
	}
	return Report{Items: items}
}

type runState struct {
	p   *Prepared
	ctx context.Context
	t   Terminal

	sudoUsed    bool // a sudo command was started (sudo -v or an install)
	sudoDropped bool // sudo -k was started
	sudoFailed  bool // sudo -v did not succeed
	dropFailed  bool // sudo -k did not succeed: nothing unelevated runs

	stopped     map[pkgid.Manager]string
	results     map[int]Item
	warnings    []string
	reboot      bool
	interrupted bool
}

func (r *runState) warn(format string, a ...any) {
	r.warnings = append(r.warnings, packages.Safe(fmt.Sprintf(format, a...)))
}

// set records the outcome of entry i.
func (r *runState) set(i int, o Outcome, reason string) {
	it := r.p.entries[i].item
	it.Outcome = o
	it.Reason = packages.Safe(reason)
	switch o {
	case Installed, Already, Skipped:
		it.Retry = ""
	}
	r.results[i] = it
}

// notStarted marks the install steps from index from on as not run.
func (r *runState) notStarted(from int, reason string) {
	for _, s := range r.p.steps[from:] {
		if s.pub.Kind == StepInstall && s.entry >= 0 {
			if _, done := r.results[s.entry]; !done {
				r.set(s.entry, NotRun, reason)
			}
		}
	}
}

// attach runs one program on the terminal, holding Terminal.Hold.
func (r *runState) attach(spec proc.Spec, reason string) (int, error) {
	if r.t.Hold != nil {
		if release := r.t.Hold(reason); release != nil {
			defer release()
		}
	}
	return r.p.h.runner.Attach(spec)
}

// spec is the process of step s (dir: its working folder). choco gets
// chocoEnv with dir as TEMP.
func (r *runState) spec(s step, dir string) (proc.Spec, error) {
	env := cloneStrings(s.env)
	if s.choco {
		var err error
		if r.p.dirsErr != nil {
			return proc.Spec{}, r.p.dirsErr
		}
		if env, err = chocoEnv(r.p.dirs, dir); err != nil {
			return proc.Spec{}, err
		}
	}
	sp := proc.Spec{Path: s.pub.Argv[0], Args: cloneStrings(s.pub.Argv[1:]), Env: env, Dir: dir,
		Stdout: r.t.Out, Stderr: r.t.Err}
	if s.stdin && !r.p.opts.Unattended {
		sp.Stdin = r.t.In
	}
	if sp.Env == nil {
		sp.Env = []string{}
	}
	return sp, nil
}

// workDir is the step's working folder and how to remove it.
func (r *runState) workDir(s step) (string, func(), error) {
	if s.dir != "" {
		return s.dir, func() {}, nil
	}
	return r.p.h.workDir(r.p.elevatedWindows())
}

// step runs one step; false means the run was interrupted and must stop.
func (r *runState) step(s step) bool {
	switch s.pub.Kind {
	case StepSudoValidate:
		return r.validate(s)
	case StepRefresh:
		r.refresh(s)
		return r.ctx.Err() == nil
	case StepSudoDrop:
		r.dropSudo()
		return true
	case StepInstall:
		return r.install(s)
	}
	if s.entry >= 0 {
		r.set(s.entry, Failed, "envmgr does not know this kind of step; nothing was run")
	}
	return true
}

// validate runs sudo -v: sudo asks for the password itself.
func (r *runState) validate(s step) bool {
	r.sudoUsed = true
	dir, remove, err := r.workDir(s)
	if err != nil {
		r.sudoFailed = true
		r.warn("sudo -v did not run: %v", err)
		return true
	}
	sp, err := r.spec(s, dir)
	if err != nil {
		remove()
		r.sudoFailed = true
		r.warn("sudo -v did not run: %v", err)
		return true
	}
	code, err := r.attach(sp, "sudo is asking for your password")
	remove()
	if err == nil && code == 0 {
		return true
	}
	if r.ctx.Err() != nil {
		return false
	}
	r.sudoFailed = true
	if err != nil {
		r.warn("sudo -v failed: %v", err)
	} else {
		r.warn("sudo -v exited %d", code)
	}
	return true
}

// refresh runs apt-get update. A failure is a warning: the exact-name check
// before each apt install decides.
func (r *runState) refresh(s step) {
	if s.pub.Sudo && r.sudoFailed {
		r.warn("the package lists were not refreshed: sudo did not confirm your password")
		return
	}
	if err := checkArgv(s.pub.Argv, s.pub.Env); err != nil {
		r.warn("apt-get update was not run: %v", err)
		return
	}
	dir, remove, err := r.workDir(s)
	if err != nil {
		r.warn("apt-get update was not run: %v", err)
		return
	}
	sp, err := r.spec(s, dir)
	if err != nil {
		remove()
		r.warn("apt-get update was not run: %v", err)
		return
	}
	r.sudoUsed = r.sudoUsed || s.pub.Sudo
	code, err := r.attach(sp, "refreshing the package lists")
	remove()
	switch {
	case err != nil:
		r.warn("apt-get update: %v", err)
	case code != 0:
		r.warn("apt-get update exited %d (output above)", code)
	}
}

// dropSudo runs the listed sudo -k. It runs in envmgr's own session (on the
// terminal), so that it drops the credential sudo cached for this terminal;
// it takes no context, so a cancelled run still runs it.
func (r *runState) dropSudo() {
	r.sudoDropped = true
	var drop *step
	for i := range r.p.steps {
		if r.p.steps[i].pub.Kind == StepSudoDrop {
			drop = &r.p.steps[i]
			break
		}
	}
	if drop == nil {
		r.dropFailed = true
		r.warn("sudo was used but no sudo -k is listed; run sudo -k yourself")
		return
	}
	sp, err := r.spec(*drop, drop.dir)
	if err != nil {
		r.dropFailed = true
		r.warn("sudo -k did not run (%v): sudo may still accept your password without asking in this terminal; run sudo -k yourself", err)
		return
	}
	sp.Stdin = nil
	code, err := r.attach(sp, "dropping sudo's cached password")
	if err != nil || code != 0 {
		r.dropFailed = true
		if err != nil {
			r.warn("sudo -k failed (%v): sudo may still accept your password without asking in this terminal; run sudo -k yourself", err)
		} else {
			r.warn("sudo -k exited %d: sudo may still accept your password without asking in this terminal; run sudo -k yourself", code)
		}
	}
}

// install runs one install step; false means the run was interrupted.
func (r *runState) install(s step) bool {
	p := r.p
	i := s.entry
	name := s.pub.Entry.Name
	mg := s.pub.Entry.Manager
	m := p.plan.Machine
	switch {
	case i < 0 || i >= len(p.entries) || s.driver == nil:
		return true
	case s.pub.Action.Kind != plan.ActionCommand || s.pub.Action.Command == nil:
		r.set(i, Failed, fmt.Sprintf("the action kind %q is not one this envmgr runs; nothing was run", string(s.pub.Action.Kind)))
		return true
	case s.pub.Sudo && r.sudoFailed:
		r.set(i, NeedsPerson, "not run: sudo did not confirm your password")
		return true
	case !s.driver.NeedsRoot() && r.dropFailed:
		r.set(i, NotRun, "not started: sudo -k failed, and nothing unelevated runs while sudo may still accept your password without asking")
		return true
	case r.stopped[mg] != "":
		r.set(i, NotRun, "not started: "+r.stopped[mg])
		return true
	case m.OS == "windows" && m.Privilege.Elevated && !s.driver.NeedsRoot() && !p.opts.AllowElevated:
		r.set(i, NeedsPerson, "not run: this terminal is elevated; run it again in a normal terminal, or add --allow-elevated")
		return true
	}

	// What can change while a person reads the plan: check again just
	// before the command. Unknown means do not run.
	if mg == pkgid.Choco {
		if err := p.h.checkChoco(p.h.files); err != nil {
			r.stopped[mg] = "envmgr does not run choco: " + err.Error()
			r.set(i, NeedsPerson, r.stopped[mg])
			return true
		}
	}
	pres, err := p.installed(r.ctx, s.driver, s.info, s.src)
	if r.ctx.Err() != nil {
		r.set(i, NotRun, "not started: the run was interrupted")
		return false
	}
	switch {
	case err != nil && errors.Is(err, manager.ErrNeedsPerson):
		r.set(i, NeedsPerson, "not run: could not tell whether it is installed: "+err.Error())
		return true
	case err != nil:
		r.set(i, Failed, "not run: could not tell whether it is installed just before running it: "+err.Error())
		return true
	case pres == manager.Installed:
		r.set(i, Already, fmt.Sprintf("installed with %s (since the plan was made)", mg))
		return true
	case pres != manager.NotInstalled:
		r.set(i, Failed, "not run: could not tell whether it is installed")
		return true
	}
	if s.driver.PreflightRequired() {
		if !s.driver.PreflightProven() {
			r.set(i, NeedsPerson, fmt.Sprintf("not run: the %s exact-name check is not proven", mg))
			return true
		}
		ok, aerr := p.available(r.ctx, s.driver, s.info, s.src)
		if r.ctx.Err() != nil {
			r.set(i, NotRun, "not started: the run was interrupted")
			return false
		}
		if !ok || aerr != nil {
			if errors.Is(aerr, manager.ErrNotFound) {
				r.set(i, Failed, "not run: no such package: "+errText(aerr))
			} else {
				r.set(i, Failed, "not run: could not check the exact package name: "+errText(aerr))
			}
			return true
		}
	}
	if err := checkArgv(s.pub.Argv, s.pub.Env); err != nil {
		r.set(i, Failed, "refused: "+err.Error())
		return true
	}
	if j := indexAfterDashes(s.pub.Argv); s.pub.Sudo && (j >= len(s.pub.Argv) || !sudoTargets[s.pub.Argv[j]]) {
		r.set(i, Failed, "refused: only apt-get, dnf and pacman at their fixed paths run through sudo")
		return true
	}
	dir, remove, err := r.workDir(s)
	if err != nil {
		r.set(i, Failed, "not run: could not make its working folder: "+err.Error())
		return true
	}
	sp, err := r.spec(s, dir)
	if err != nil {
		remove()
		r.set(i, Failed, "not run: "+err.Error())
		return true
	}
	r.sudoUsed = r.sudoUsed || s.pub.Sudo
	code, aerr := r.attach(sp, "installing "+name)
	remove()
	if aerr != nil && (errors.Is(aerr, proc.ErrStart) || errors.Is(aerr, proc.ErrInvalidSpec)) {
		r.stopped[mg] = fmt.Sprintf("%s could not be started", mg)
		r.set(i, Failed, aerr.Error())
		return r.ctx.Err() == nil
	}
	if aerr != nil && errors.Is(aerr, proc.ErrOutputKeptOpen) {
		r.warn("%s: %v", name, aerr)
		aerr = nil
	}
	r.verify(s, code, aerr)
	return r.ctx.Err() == nil
}

// verify asks the manager again after the command, whatever its exit code
// (section 3.2): the verdict counts only together with the answer. It runs
// even after an interrupt (with a context that is not cancelled, still
// bounded by the query limit).
func (r *runState) verify(s step, code int, aerr error) {
	p := r.p
	i := s.entry
	mg := s.pub.Entry.Manager
	verdict := s.driver.Classify(code, p.opts.Unattended)
	reason := verdict.Reason
	if aerr != nil {
		reason = aerr.Error()
	}
	if mg == pkgid.Choco {
		// choco's folder is judged before every choco program, the
		// verification query included.
		if err := p.h.checkChoco(p.h.files); err != nil {
			r.stopped[mg] = "envmgr does not run choco: " + err.Error()
			o := NeedsPerson
			if r.ctx.Err() != nil {
				o = Interrupted
			}
			r.set(i, o, reason+"; envmgr did not ask choco whether it is installed, because "+r.stopped[mg])
			return
		}
	}
	pres, verr := p.installed(context.WithoutCancel(r.ctx), s.driver, s.info, s.src)
	interrupted := r.ctx.Err() != nil
	if verr == nil && pres == manager.Installed {
		switch verdict.Class {
		case manager.Already:
			r.set(i, Already, reason)
		case manager.RebootNeeded:
			r.reboot = true
			r.set(i, Installed, reason)
		case manager.Success:
			r.set(i, Installed, "")
		default:
			r.set(i, Installed, "")
			r.warn("%s: %s, but %s reports it installed", s.pub.Entry.Name, reason, mg)
		}
		return
	}
	switch {
	case interrupted:
		r.set(i, Interrupted, "interrupted while its installer ran; "+notInstalledText(verr))
		return
	case verr != nil:
		r.set(i, Failed, reason+"; afterwards envmgr could not tell whether it is installed: "+verr.Error())
		return
	}
	withHint := func(t string) string {
		if verdict.Hint != "" {
			return t + " (" + verdict.Hint + ")"
		}
		return t
	}
	switch verdict.Class {
	case manager.Success, manager.Already:
		r.set(i, Failed, reason+", but it is not installed")
	case manager.RebootNeeded:
		r.reboot = true
		r.set(i, NeedsPerson, withHint(reason))
	case manager.NeedsPerson:
		r.set(i, NeedsPerson, withHint(reason))
	case manager.ManagerBroken:
		r.stopped[mg] = fmt.Sprintf("%s cannot work now (%s)", mg, reason)
		r.set(i, Failed, withHint(reason))
	default:
		r.set(i, Failed, withHint(reason+" (output above)"))
	}
}

func notInstalledText(verr error) string {
	if verr != nil {
		return "envmgr could not tell whether it is installed"
	}
	return "it is not installed"
}

// saveGroups writes the remembered groups (Options.Save), never for a plan
// that needs review.
func (r *runState) saveGroups() {
	p := r.p
	if !p.opts.Save || p.review || len(p.groups) == 0 || p.opts.PlanOnly {
		return
	}
	for _, q := range []string{p.home, filepath.Join(p.home, GroupsFile)} {
		if inside, why := p.svc.InsideDotfiles(q); inside {
			r.warn("the groups were not remembered: %s", why)
			return
		}
	}
	if err := writeGroups(p.home, p.groups); err != nil {
		r.warn("the groups were not remembered: %v", err)
	}
}

// report is the run's Report, items in plan order.
func (r *runState) report() Report {
	p := r.p
	rep := Report{Reboot: r.reboot, Interrupted: r.interrupted, Warnings: append([]string(nil), r.warnings...)}
	for i, e := range p.entries {
		if e.decided {
			rep.Items = append(rep.Items, e.item)
			continue
		}
		it, ok := r.results[i]
		if !ok {
			it = e.item
			it.Outcome = NotRun
			it.Reason = "not started"
		}
		rep.Items = append(rep.Items, it)
		if it.Outcome != Installed {
			continue
		}
		switch {
		case p.plan.Machine.OS == "windows":
			rep.NewShell = append(rep.NewShell, it.Name)
		case len(e.bins) > 0 && p.presence != nil:
			if _, found := p.presence.Find(p.plan.Entries[i].Name, cloneStrings(e.bins)); !found {
				rep.NewShell = append(rep.NewShell, it.Name)
			}
		}
	}
	return rep
}
