package steps

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// Question ids of the Packages step (phase 5 plan, section 4). No flag
// answers them: --groups fills the request itself.
const (
	qPackagesGroups   = "packages.groups"   // menu: the groups to install (attended, no --groups)
	qPackagesElevated = "packages.elevated" // confirmation: run PATH managers as administrator (never --yes)
	qPackagesRun      = "packages.run"      // confirmation after the preview; --yes answers it only for --groups
)

// Packages installs groups of the person's package file through the install
// engine (internal/packages/install), as `envmgr packages install --group`
// would, inside the wizard: plan section 4 of
// .claude/plans/phase-5-package-install.md.
//
// Detect starts no process and opens no connection: it plans from files
// (manager detection, the package file, binaries on PATH). Prepare asks the
// questions, then lets the engine run its read-only queries; the operation
// previews one action per engine step (sudo -v and sudo -k included) and
// holds the engine's install lock until the runner closes it. Run records
// the approval of an attended run, runs the engine's steps on the terminal
// (holding IO.Hold around every installer) and the engine saves the groups.
//
// The command registers it (commands/envmgr/setup); the zero value plans and
// installs on the real machine.
type Packages struct {
	// Service returns the package service of a run; nil: one over the run's
	// envmgr home and environment that describes Env.Machine.
	Service func(env *setup.Env) *packages.Service
	// Host is the engine's machine (which programs it starts, sudo, working
	// folders); nil: the real machine. In a test binary the engine refuses
	// every program unless a fake is given.
	Host *install.Host
}

func (s *Packages) ID() setup.ID      { return setup.IDPackages }
func (s *Packages) Title() string     { return "Packages" }
func (s *Packages) After() []setup.ID { return []setup.ID{setup.IDDotfiles} }

func (s *Packages) service(env *setup.Env) *packages.Service {
	if s.Service != nil {
		return s.Service(env)
	}
	dir := ""
	if env.Store != nil {
		dir = env.Store.Dir
	}
	m := env.Machine
	return &packages.Service{HomeDir: dir, Environ: runEnviron(env), Detect: func(context.Context) platform.Machine { return m }}
}

func (s *Packages) host() *install.Host {
	if s.Host != nil {
		return s.Host
	}
	return &install.Host{}
}

// packageRequest is the run's request: a copy of Inputs.Packages limited to
// what the wizard selects (groups of the file; no names, catalog, via or
// target).
func packageRequest(env *setup.Env) packages.Request {
	r := packages.Request{Bootstrap: true}
	if p := env.Inputs.Packages; p != nil {
		r.File, r.Policy, r.Origin = p.File, p.Policy, p.Origin
		r.Groups = append([]string(nil), p.Groups...)
		if p.Content != nil {
			r.Content = append([]byte(nil), p.Content...)
		}
	}
	return r
}

func packageMode(env *setup.Env) manager.Mode {
	return manager.Mode{Unattended: env.Unattended, AcceptAgreements: env.Inputs.AcceptAgreements, AcceptRepoKeys: env.Inputs.AcceptRepoKeys}
}

// fileGroup is one group of the package file.
type fileGroup struct {
	name  string
	items int
}

func fileGroups(f *pkgfile.File) []fileGroup {
	if f == nil {
		return nil
	}
	out := make([]fileGroup, len(f.Groups))
	for i, g := range f.Groups {
		out[i] = fileGroup{name: g.Name, items: len(g.Items)}
	}
	return out
}

func groupNames(groups []fileGroup) []string {
	out := make([]string, len(groups))
	for i, g := range groups {
		out[i] = g.name
	}
	return out
}

func hasGroup(groups []fileGroup, name string) bool {
	return slices.Contains(groupNames(groups), name)
}

// checkGroups refuses a --groups name the file does not have (the person's
// own mistake on the command line: the step fails, as packages install does).
func checkGroups(want []string, groups []fileGroup) error {
	for _, g := range want {
		if !hasGroup(groups, g) {
			if len(groups) == 0 {
				return fmt.Errorf("unknown group %s: the package file has no groups", strconv.Quote(g))
			}
			return fmt.Errorf("unknown group %s given with --groups; the package file's groups are %s", strconv.Quote(g), strings.Join(groupNames(groups), ", "))
		}
	}
	return nil
}

// rememberedGroups are the remembered groups that the file still has, with
// notes on what was ignored.
func rememberedGroups(svc *packages.Service, groups []fileGroup) ([]string, []string) {
	got, warning, err := install.RememberedGroups(svc)
	var notes []string
	if warning != "" {
		notes = append(notes, warning)
	}
	if err != nil {
		notes = append(notes, err.Error()+"; the remembered groups are not used")
	}
	var out []string
	for _, g := range got {
		if hasGroup(groups, g) {
			out = append(out, g)
			continue
		}
		notes = append(notes, "the remembered group "+strconv.Quote(g)+" is no longer in the package file; it is ignored")
	}
	return out, notes
}

// reviewNeeded: someone else's package file (an origin key, or fetched
// content). The wizard has no --catalog.
func reviewNeeded(pl plan.Plan, req packages.Request) bool {
	return pl.NeedsReview() || req.Content != nil
}

func reviewText(pl plan.Plan) string {
	if pl.FileOrigin.Ref != "" {
		return "this package file is a copy of someone else's setup (" + packages.Safe(pl.FileOrigin.Ref) + ")"
	}
	return "this package file is a copy of someone else's setup"
}

// Detect plans from files only: no process, no network, nothing written.
// The selection it reports on is --groups, else the remembered groups that
// the file still has (not for someone else's file), else every group.
func (s *Packages) Detect(ctx context.Context, env *setup.Env) (setup.Status, error) {
	svc := s.service(env)
	req := packageRequest(env)
	mode := packageMode(env)
	all := req
	all.Groups = nil
	res, basis, err := svc.PlanBasis(ctx, all, mode)
	if err != nil {
		return planErrStatus(ctx, svc, req, err)
	}
	groups := fileGroups(basis.Input.File)
	review := reviewNeeded(res.Plan, req)
	var chosen, notes []string
	from := "the package file"
	switch {
	case len(req.Groups) > 0:
		if err := checkGroups(req.Groups, groups); err != nil {
			return setup.Status{}, err
		}
		chosen, from = req.Groups, "--groups "+strings.Join(req.Groups, ",")
	case !review:
		chosen, notes = rememberedGroups(svc, groups)
		if len(chosen) > 0 {
			from = "the remembered groups " + strings.Join(chosen, ", ")
		}
	}
	if len(chosen) > 0 {
		sel := req
		sel.Groups = chosen
		if res, _, err = svc.PlanBasis(ctx, sel, mode); err != nil {
			return planErrStatus(ctx, svc, req, err)
		}
	}
	return packagesStatus(res.Plan, groups, from, review, notes), nil
}

// planErrStatus turns a planning error into the step's state: no file is
// "not needed", an invalid or unusable file is blocked (only a person can fix
// it; the other steps run, plan section 4).
func planErrStatus(ctx context.Context, svc *packages.Service, req packages.Request, err error) (setup.Status, error) {
	if ctx.Err() != nil {
		return setup.Status{}, ctx.Err()
	}
	if errors.Is(err, packages.ErrRequest) {
		return setup.Status{}, err
	}
	if errors.Is(err, pkgfile.ErrNoFile) {
		return setup.Status{State: setup.StateNotApplicable, Summary: "no package file", Findings: []setup.Finding{{
			State: setup.StateNotApplicable, Item: "packages", Detail: err.Error(),
			Fix: "to install packages with envmgr setup, create " + pkgfile.FileName + " in your dotfiles repository or in the envmgr home, for example a group: base: [git, ripgrep, fzf] (envmgr packages plan prints a whole example)",
		}}}, nil
	}
	check := []string{"envmgr", "packages", "check"}
	if req.File != "" {
		check = append(check, "--file", req.File)
	}
	if errors.Is(err, pkgfile.ErrInvalid) {
		if req.File == "" {
			if rep, cerr := svc.Check(ctx, packages.CheckRequest{}); cerr == nil && rep.Path != "" {
				check = append(check, "--file", rep.Path)
			}
		}
		return setup.Status{State: setup.StateBlocked, Summary: "the package file is not valid", Findings: []setup.Finding{{
			State: setup.StateBlocked, Item: "packages", Detail: err.Error(),
			Fix: "correct the line named, then: " + setup.FormatCommand(runtime.GOOS, check),
		}}}, nil
	}
	return setup.Status{State: setup.StateBlocked, Summary: "the package file cannot be used", Findings: []setup.Finding{{
		State: setup.StateBlocked, Item: "packages", Detail: err.Error(), Fix: setup.FormatCommand(runtime.GOOS, check),
	}}}, nil
}

// packagesStatus: every package of the selection found (a binary on PATH,
// as planning sees it): done; some: partial; none: to do. Entries whose
// filters skip this machine do not count.
func packagesStatus(pl plan.Plan, groups []fileGroup, from string, review bool, notes []string) setup.Status {
	var found, missing []string
	for _, e := range pl.Entries {
		switch e.Status {
		case plan.Skipped:
		case plan.Present:
			found = append(found, e.Name)
		default:
			missing = append(missing, e.Name)
		}
	}
	total := len(found) + len(missing)
	st := setup.Status{}
	switch {
	case len(groups) == 0 || len(pl.Entries) == 0:
		st.State, st.Summary = setup.StateNotApplicable, "the package file lists no packages"
	case total == 0:
		st.State, st.Summary = setup.StateDone, "nothing in "+from+" is for this machine"
	case len(missing) == 0:
		st.State, st.Summary = setup.StateDone, plural(total, "package", "packages")+" of "+from+" found"
	case len(found) > 0:
		st.State, st.Summary = setup.StatePartial, fmt.Sprintf("%d of %s of %s found", len(found), plural(total, "package", "packages"), from)
	default:
		st.State, st.Summary = setup.StateTodo, "none of the "+plural(total, "package", "packages")+" of "+from+" found"
	}
	file := setup.Finding{State: st.State, Item: "file", Detail: pl.FilePath}
	switch {
	case review:
		file.Detail += ": " + reviewText(pl) + "; nothing of it is installed unattended"
		file.Fix = "review it in a terminal (envmgr setup --step packages), or make the copy yours: envmgr packages adopt"
	case pl.RepoFile:
		file.Detail += " (your dotfiles repository: an unattended run installs only what a person approved on this machine)"
	}
	if file.Detail != "" {
		st.Findings = append(st.Findings, file)
	}
	if len(missing) > 0 {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateTodo, Item: "missing", Detail: shortList(missing, 12)})
	}
	for _, n := range notes {
		st.Findings = append(st.Findings, setup.Finding{State: setup.StateUnknown, Item: "note", Detail: n})
	}
	return st
}

func shortList(names []string, max int) string {
	if len(names) <= max {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:max], ", ") + fmt.Sprintf(" and %d more", len(names)-max)
}

// Prepare selects the groups (--groups; else, attended, the groups question
// with the remembered groups offered first; --plan: the remembered groups;
// --yes without --groups: skipped), asks packages.elevated in an elevated
// Windows terminal, then lets the engine run its read-only queries. Nothing
// it may run: *setup.PersonNeeded with the entries as leftovers.
func (s *Packages) Prepare(ctx context.Context, env *setup.Env, st setup.Status, ask setup.Asker) (setup.Operation, error) {
	if st.State == setup.StateDone && !env.StepExplicit(setup.IDPackages) {
		return nil, nil
	}
	svc := s.service(env)
	req := packageRequest(env)
	mode := packageMode(env)
	all := req
	all.Groups = nil
	res, basis, err := svc.PlanBasis(ctx, all, mode)
	if err != nil {
		return nil, prepareErr(ctx, err)
	}
	groups := fileGroups(basis.Input.File)
	if len(groups) == 0 {
		return nil, nil
	}
	review := reviewNeeded(res.Plan, req)
	unattended := env.Unattended && !env.PlanOnly
	if unattended && env.ElevatedWindows() && !env.AllowElevated {
		return nil, &setup.PersonNeeded{Reason: "--yes in an elevated (administrator) process needs --allow-elevated; no package was checked",
			Leftovers: []setup.Leftover{{Text: "install the packages from a normal terminal, or add --allow-elevated", Command: "envmgr setup --step packages"}}}
	}
	if unattended && review {
		return nil, &setup.PersonNeeded{Reason: reviewText(res.Plan) + ", so --yes installs nothing of it",
			Leftovers: []setup.Leftover{{Text: "review it in a terminal and confirm it yourself, or make the copy yours first", Command: "envmgr packages adopt"}}}
	}

	chosen, remembered, err := s.selectGroups(ctx, env, ask, svc, req, groups, review)
	if err != nil {
		return nil, err
	}
	sel := req
	sel.Groups = chosen

	allow := env.AllowElevated
	if env.ElevatedWindows() && !allow {
		chosenPlan, _, err := svc.PlanBasis(ctx, sel, mode)
		if err != nil {
			return nil, prepareErr(ctx, err)
		}
		if names, mgrs := pathManagerEntries(chosenPlan.Plan); len(names) > 0 {
			q := setup.Question{ID: qPackagesElevated, Text: "This terminal runs as administrator, so " + strings.Join(mgrs, " and ") +
				" (found through PATH or in a folder you can write) and the installers they start would run as administrator too. Let envmgr check and install " +
				shortList(names, 12) + " with them as administrator? (a normal terminal is the safer place)"}
			ok, err := ask.Confirm(ctx, q)
			var pn *setup.PersonNeeded
			switch {
			case err == nil:
				allow = ok
			case errors.As(err, &pn) && ctx.Err() == nil:
				// --yes and --plan never answer it: those entries need a person.
			default:
				return nil, err
			}
		}
	}

	fromFlag := len(req.Groups) > 0
	opts := install.Options{
		Unattended:       env.Unattended,
		AcceptAgreements: env.Inputs.AcceptAgreements,
		AcceptRepoKeys:   env.Inputs.AcceptRepoKeys,
		AllowElevated:    allow,
		Save:             !review && !remembered && !env.PlanOnly,
		PlanOnly:         env.PlanOnly,
		GroupsRemembered: remembered,
		NewSource:        env.NewDotfilesSource,
	}
	prep, err := s.host().Prepare(ctx, svc, sel, opts)
	if err != nil {
		if prep != nil {
			_ = prep.Close()
		}
		return nil, prepareErr(ctx, err)
	}
	noteDecided(ask, prep)
	if len(prep.Steps()) == 0 || (!env.PlanOnly && !prep.Runnable()) {
		_ = prep.Close()
		return nil, preparedWithoutSteps(prep, st.State == setup.StateDone)
	}
	q := setup.Question{ID: qPackagesRun, Text: "Install " + plural(installSteps(prep.Steps()), "package", "packages") + " now? envmgr waits for each installer and never stops one.",
		Unattended: fromFlag && !review && (!env.ElevatedWindows() || env.AllowElevated)}
	if review {
		q.Text = reviewText(prep.Plan()) + ". " + q.Text
	}
	return newInstallOperation(prep, installOpConfig{Question: q, RecordApproval: true, Command: packagesCommand(req)}), nil
}

// selectGroups returns the groups to install and whether they are the
// remembered ones that nobody chose in this run (only --plan uses those).
func (s *Packages) selectGroups(ctx context.Context, env *setup.Env, ask setup.Asker, svc *packages.Service, req packages.Request, groups []fileGroup, review bool) ([]string, bool, error) {
	if len(req.Groups) > 0 {
		if err := checkGroups(req.Groups, groups); err != nil {
			return nil, false, err
		}
		return req.Groups, false, nil
	}
	var remembered []string
	if !review {
		var notes []string
		remembered, notes = rememberedGroups(svc, groups)
		for _, n := range notes {
			note(ask, "%s", n)
		}
	}
	list := strings.Join(groupNames(groups), ",")
	switch {
	case env.PlanOnly:
		if len(remembered) == 0 {
			return nil, false, &setup.PersonNeeded{Reason: "--plan plans the groups named with --groups (none are given or remembered); the package file has " + strings.Join(groupNames(groups), ", "),
				Leftovers: []setup.Leftover{{Text: "plan the groups you want", Command: "envmgr setup --plan --step packages --groups " + list}}}
		}
		return remembered, true, nil
	case env.Unattended:
		if req.File != "" {
			return nil, false, &setup.PersonNeeded{Reason: "--from without --groups: --yes installs only the groups named with --groups",
				Leftovers: []setup.Leftover{{Text: "name the groups of " + req.File + " to install (it has " + strings.Join(groupNames(groups), ", ") + ")",
					Command: setup.FormatCommand(runtime.GOOS, []string{"envmgr", "setup", "--yes", "--step", "packages", "--from", req.File, "--groups", list})}}}
		}
		return nil, false, skipf("--yes installs only the groups named with --groups (the package file has %s)", strings.Join(groupNames(groups), ", "))
	}

	var choices []setup.Choice
	if len(remembered) > 0 {
		choices = append(choices, setup.Choice{Key: "r", Label: "the remembered groups: " + strings.Join(remembered, ", ")})
	}
	for i, g := range groups {
		label := g.name + " (" + plural(g.items, "package", "packages") + ")"
		if slices.Contains(remembered, g.name) {
			label += ", remembered"
		}
		choices = append(choices, setup.Choice{Key: strconv.Itoa(i + 1), Label: label})
	}
	choices = append(choices, setup.Choice{Key: "s", Label: "skip: install nothing now"})
	keys, err := ask.ChooseMany(ctx, setup.Question{ID: qPackagesGroups, Text: "Which groups of the package file should envmgr install?"}, choices)
	if err != nil {
		return nil, false, err
	}
	pick := map[string]bool{}
	for _, k := range keys {
		switch k {
		case "s":
			return nil, false, skipf("you chose no group (later: envmgr setup --step packages)")
		case "r":
			for _, g := range remembered {
				pick[g] = true
			}
		default:
			if i, err := strconv.Atoi(k); err == nil && i >= 1 && i <= len(groups) {
				pick[groups[i-1].name] = true
			}
		}
	}
	var out []string
	for _, g := range groups { // file order, whatever the order typed
		if pick[g.name] {
			out = append(out, g.name)
		}
	}
	if len(out) == 0 {
		return nil, false, skipf("you chose no group")
	}
	return out, false, nil
}

// pathManagerEntries lists the entries an elevated Windows terminal would
// run through a manager found through PATH or in a user-writable folder
// (every manager but choco), and those managers.
func pathManagerEntries(pl plan.Plan) (names, managers []string) {
	for _, e := range pl.Entries {
		if e.Status != plan.Install || needsRootManager(e.Manager) {
			continue
		}
		names = append(names, e.Name)
		if !slices.Contains(managers, string(e.Manager)) {
			managers = append(managers, string(e.Manager))
		}
	}
	return names, managers
}

func needsRootManager(m pkgid.Manager) bool {
	d, err := manager.For(m, manager.Config{})
	return err == nil && d.NeedsRoot()
}

// prepareErr maps an error of planning or of the engine's Prepare.
func prepareErr(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, pkgfile.ErrNoFile):
		return skipf("there is no package file any more")
	case errors.Is(err, pkgfile.ErrInvalid):
		return &setup.PersonNeeded{Reason: "the package file is not valid: " + err.Error(),
			Leftovers: []setup.Leftover{{Text: "correct the line named", Command: "envmgr packages check"}}}
	}
	return err
}

// noteDecided shows the person (terminal asker only) the engine's warnings
// and what it will not run, before the preview of what it will.
func noteDecided(ask setup.Asker, prep *install.Prepared) {
	for _, w := range prep.Warnings() {
		note(ask, "warning: %s", w)
	}
	for _, n := range prep.Notes() {
		note(ask, "%s", n)
	}
	for _, it := range prep.Items() {
		switch it.Outcome {
		case install.NeedsPerson, install.Failed, install.NotRun:
			l := itemLeftover(it)
			note(ask, "%s %s", it.Outcome, l.Text)
		}
	}
}

// preparedWithoutSteps is what Prepare returns when the engine has nothing it
// may run: a failure when an entry failed its checks, *setup.PersonNeeded
// with the entries as leftovers when some need a person (manual, blocked,
// agreements, not approved, a new dotfiles source...), else nothing to do.
// The gopass install adapter uses it too.
func preparedWithoutSteps(prep *install.Prepared, detectedDone bool) error {
	var failed []string
	var left []setup.Leftover
	for _, it := range prep.Items() {
		switch it.Outcome {
		case install.Failed, install.Interrupted:
			failed = append(failed, itemLeftover(it).Text)
		case install.NeedsPerson, install.NotRun:
			left = append(left, itemLeftover(it))
		}
	}
	switch {
	case len(failed) > 0:
		return fmt.Errorf("%s: %s", plural(len(failed), "package failed its checks", "packages failed their checks"), strings.Join(failed, "; "))
	case len(left) > 0:
		return &setup.PersonNeeded{Reason: plural(len(left), "package needs", "packages need") + " a person; envmgr has nothing it may run", Leftovers: left}
	case detectedDone:
		return nil
	}
	return setup.ErrAlreadyDone
}

// itemLeftover is an entry as a leftover: its name, manager and reason, with
// the command to run again (or the command line to run yourself).
func itemLeftover(it install.Item) setup.Leftover {
	text := it.Name
	if it.Manager != "" {
		text += " (" + string(it.Manager) + ")"
	}
	if it.Reason != "" {
		text += ": " + it.Reason
	}
	cmd := it.Retry
	if cmd == "" {
		cmd = it.Command
	}
	return setup.Leftover{Text: text, Command: cmd}
}

// packagesCommand is the equivalent envmgr command of one install step.
func packagesCommand(req packages.Request) func(name string) []string {
	return func(name string) []string {
		if req.Content != nil {
			return []string{"envmgr", "setup", "--from", req.Origin.Ref}
		}
		c := []string{"envmgr", "packages", "install"}
		if req.File != "" {
			c = append(c, "--file", req.File)
		}
		return append(c, name)
	}
}

func installSteps(steps []install.Step) int {
	n := 0
	for _, s := range steps {
		if s.Kind == install.StepInstall {
			n++
		}
	}
	return n
}
