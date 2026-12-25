package install

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"github.com/andradev-io/environment-manager/internal/execpath"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/catalog"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// Prepared is a plan turned into the exact steps that will run. Its fields
// are unexported: Plan, Steps and Items return copies, so a caller cannot
// change what runs after it showed ID.
type Prepared struct {
	mu sync.Mutex

	h        host
	svc      *packages.Service
	plan     plan.Plan
	notes    []string
	warnings []string
	entries  []entryState
	steps    []step
	opts     Options
	header   idHeader
	id       string

	review  bool // someone else's file, a --catalog index or fetched content
	content bool
	home    string
	env     []string
	sudo    Sudo
	groups  []string
	origin  string // content input: the --from reference, shown in retries

	presence plan.Presence
	files    platform.Probe
	// dirs are the system folders choco's environment is built from
	// (Windows); dirsErr when they could not be read: choco then runs
	// nothing.
	dirs    winDirs
	dirsErr error

	lock    *fileLock
	noRun   string // why Run runs nothing; "" when it may run
	ran     bool
	running bool // Run is running: Close leaves the lock to Run

	adminRefused []string
}

// entryState is one plan entry: its outcome when Prepare decided it, else
// the item a step will fill in.
type entryState struct {
	item    Item
	decided bool
	bins    []string // binaries looked for after the run (NewShell)
}

// step is a Step with what Run needs to run and verify it.
type step struct {
	pub    Step
	entry  int // index in entries; -1 for the sudo and refresh steps
	driver manager.Driver
	info   platform.ManagerInfo
	src    catalog.Source
	env    []string // the whole environment of the program (unless choco)
	dir    string   // fixed working directory (through sudo: sudo.RootDir); "" = a new one
	stdin  bool     // gets Terminal.In (attended)
	// choco: the environment is chocoEnv, built in Run with the step's own
	// working folder as TEMP.
	choco bool
}

// Plan returns a copy of the plan the steps were made from.
func (p *Prepared) Plan() plan.Plan { return clonePlan(p.plan) }

// Steps returns copies of the steps, in the order Run runs them.
func (p *Prepared) Steps() []Step {
	out := make([]Step, len(p.steps))
	for i, s := range p.steps {
		out[i] = cloneStep(s.pub)
	}
	return out
}

// Items returns the entries Prepare already decided (present, manual,
// blocked, failed checks, needs a person...), in plan order. Entries with a
// step are not listed: Run reports them.
func (p *Prepared) Items() []Item { return p.decidedItems() }

func (p *Prepared) decidedItems() []Item {
	var out []Item
	for _, e := range p.entries {
		if e.decided {
			out = append(out, e.item)
		}
	}
	return out
}

// Notes are for the header of the preview (safe for a terminal).
func (p *Prepared) Notes() []string { return cloneStrings(p.notes) }

// Warnings are for stderr (safe for a terminal).
func (p *Prepared) Warnings() []string { return p.allWarnings() }

// chocoModulesWarning is shown with every plan that has a choco install step
// (chocoenv.go): envmgr cannot keep the person's module folder out of the
// administrator PowerShell that choco hosts, so it says so.
const chocoModulesWarning = `choco runs Windows PowerShell as administrator, which can also load PowerShell modules from your Documents folder (Documents\WindowsPowerShell\Modules), and any program running as you can put files there; envmgr cannot prevent that. Install only if you trust what runs as you on this machine`

// allWarnings are the warnings with the choco one added when a choco
// install step is planned (computed, so it follows the steps as they are
// after approvals).
func (p *Prepared) allWarnings() []string {
	out := cloneStrings(p.warnings)
	for _, s := range p.steps {
		if s.pub.Kind == StepInstall && s.pub.Entry.Manager == pkgid.Choco {
			return append(out, chocoModulesWarning)
		}
	}
	return out
}

// ID is the plan id that --plan prints and --expect-plan compares (see
// computeID). It is not Plan.ID. It covers every step the plan has before
// approvals are applied (an unreviewed run of a repository file then runs
// only its approved steps, and with --expect-plan none if one is missing).
func (p *Prepared) ID() string { return p.id }

// NeedsReview reports a plan that needs a person: someone else's file, a
// --catalog index or fetched content.
func (p *Prepared) NeedsReview() bool { return p.review }

// AdminRefused names the entries that were not checked or run because this
// Windows terminal is elevated and AllowElevated was not set. A command may
// ask its extra question listing them and, on a yes, Prepare again with
// AllowElevated (never for --yes or --expect-plan: they need the flag).
func (p *Prepared) AdminRefused() []string { return cloneStrings(p.adminRefused) }

// Runnable reports whether Run would start anything.
func (p *Prepared) Runnable() bool { return p.noRun == "" && len(p.steps) > 0 }

// Close releases the install lock without running. Safe to call more than
// once, and after Run (which releases it itself). While Run runs, Close only
// marks the Prepared closed: the lock is released when Run returns, never
// under a running installer. A Prepared closed before Run runs nothing.
func (p *Prepared) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.noRun == "" {
		p.noRun = "it was closed before it ran"
	}
	if p.running {
		return nil
	}
	p.lock.release()
	p.lock = nil
	return nil
}

// refusal is an error that matches ErrRefused and its kind.
type refusal struct {
	kind  error
	msg   string
	cause error // what went wrong underneath, when anything did
}

func (e *refusal) Error() string { return e.msg }

func (e *refusal) Is(t error) bool { return t == ErrRefused || t == e.kind }

func (e *refusal) Unwrap() error { return e.cause }

func refuse(kind error, format string, a ...any) error {
	return &refusal{kind: kind, msg: packages.Safe(fmt.Sprintf(format, a...))}
}

func (o Options) check() error {
	switch {
	case o.Unattended && o.Ask:
		return refuse(ErrOptions, "an unattended run cannot leave the questions to a person (--yes with --ask)")
	case o.ExpectPlan != "" && o.PlanOnly:
		return refuse(ErrOptions, "--expect-plan runs the plan; it cannot go with --plan or --print")
	case o.RetryCommand != "" && packages.Safe(o.RetryCommand) != o.RetryCommand:
		return refuse(ErrOptions, "the retry command is not plain text")
	}
	if o.ExpectPlan != "" {
		if err := checkIDText(o.ExpectPlan); err != nil {
			return refuse(ErrOptions, "%v", err)
		}
	}
	return nil
}

// Prepare plans req for this machine and turns it into steps. It runs
// read-only queries only (presence, exact-name preflights, sudo -n -l) and
// takes <ENVMGR_HOME>/packages.lock unless o.PlanOnly. With o.PlanOnly the
// result's runner refuses every Attach (queryOnlyRunner), so nothing made
// for a plan can start an installer. Close the result.
//
// Errors (ErrorCode maps them): a refusal matching ErrRefused (exit 2:
// bad options, a simulated target, sudo envmgr, the lock, a plan that needs
// review with --expect-plan or remembered groups, --expect-plan that does not
// match: ErrPlanChanged comes with the new Prepared, which runs nothing); a
// cancelled ctx (exit 130); the service's errors (exit 1: invalid file or
// catalog, unknown group).
func (h *Host) Prepare(ctx context.Context, s *packages.Service, req packages.Request, o Options) (*Prepared, error) {
	if s == nil {
		return nil, errors.New("install: no package service")
	}
	if err := o.check(); err != nil {
		return nil, err
	}
	if req.Target != nil {
		return nil, refuse(ErrOptions, "envmgr installs on this machine only; --target only plans")
	}
	// The lock, approvals and remembered groups live in the envmgr home:
	// without a usable, absolute one nothing is planned or run.
	home, err := s.Home()
	if err != nil {
		return nil, refuse(ErrRefused, "envmgr has no usable home folder for its install lock and approvals: %v", err)
	}
	if !absPath(runtime.GOOS, home) {
		return nil, refuse(ErrRefused, "the envmgr home %s is not an absolute path; set ENVMGR_HOME to an absolute folder", home)
	}
	hs := h.resolve(s)
	if o.PlanOnly {
		// A plan only asks questions: whatever runner was resolved, the
		// Prepared it makes can start no installer (queryOnlyRunner).
		hs.runner = queryOnlyRunner{queries: hs.runner}
	}
	mode := manager.Mode{Unattended: o.Unattended, Ask: o.Ask, AcceptAgreements: o.AcceptAgreements, AcceptRepoKeys: o.AcceptRepoKeys}
	res, basis, err := s.PlanBasis(ctx, req, mode)
	if err != nil {
		return nil, err
	}
	pl := clonePlan(res.Plan)
	m := pl.Machine
	if m.OS != "windows" && m.Privilege.Root && m.Privilege.SudoUser != "" {
		return nil, refuse(ErrSudoInvoked, "envmgr was started with sudo (as root for %s): it would use root's home and package file. Run it as yourself; it runs sudo itself for what needs root", m.Privilege.SudoUser)
	}
	content := req.Content != nil
	review := pl.NeedsReview() || content
	if review {
		switch {
		case o.ExpectPlan != "":
			return nil, refuse(ErrNeedsReview, "--expect-plan cannot be used: %s. Run it in a terminal and confirm it yourself", reviewWhy(pl, content))
		case o.GroupsRemembered:
			return nil, refuse(ErrNeedsReview, "remembered groups are not used: %s. Name the groups with --group, the packages, or --all", reviewWhy(pl, content))
		}
	}
	p := &Prepared{
		h: hs, svc: s, plan: pl, opts: o, review: review, content: content, home: home,
		env: cloneStrings(basis.Env), presence: basis.Input.Presence, groups: cloneStrings(req.Groups),
	}
	if content {
		p.origin = packages.Safe(req.Origin.Ref)
	}
	p.files = hs.files
	if m.OS == "windows" {
		p.files = newWindowsFiles(hs.files)
		p.dirs, p.dirsErr = hs.winDirs()
		if p.dirsErr == nil {
			p.dirsErr = p.dirs.check()
		}
	}
	for _, n := range res.Notes {
		p.notes = append(p.notes, packages.Safe(n))
	}
	for _, w := range res.Warnings {
		p.warnings = append(p.warnings, packages.Safe(w))
	}
	if manager.PreflightProbeBuild() {
		p.warnings = append(p.warnings, "this envmgr was built with envmgr_preflightprobe: every apt, dnf and pacman preflight is treated as proven (a test build, never a release)")
	}
	if !o.PlanOnly {
		if p.lock, err = takeLock(home); err != nil {
			return nil, err
		}
	}
	ok := false
	defer func() {
		if !ok {
			p.lock.release()
			p.lock = nil
		}
	}()

	b := &builder{p: p, ctx: ctx, basis: basis, req: req, fails: map[pkgid.Manager]int{}, broken: map[pkgid.Manager]bool{}}
	b.retryBase = retryBase(req, o)
	p.entries = make([]entryState, len(pl.Entries))
	for i, e := range pl.Entries {
		p.entries[i].item = Item{Name: packages.Safe(e.Name), Manager: e.Manager}
	}

	ci := catalogCIBuild && ciTrue(basis.Env) && pl.LocalCatalog && !pl.ThirdParty && !content
	switch {
	case review && o.Unattended && !ci:
		// Nothing of someone else's plan runs unattended: no query either.
		b.decideAll(fmt.Sprintf("%s; nothing is installed unattended: run it in a terminal and confirm it", reviewWhy(pl, content)))
		p.finish()
		ok = true
		return p, nil
	case review && o.Unattended:
		p.warnings = append(p.warnings, "this is a catalog CI build (envmgr_catalogci) with CI=true: --yes is allowed with --catalog")
	}
	if o.NewSource && o.Unattended && pl.RepoFile && !review {
		b.decideAll("the dotfiles repository was registered in this run, so nothing of it is installed unattended; review it once: " + b.reviewCommand())
		p.finish()
		ok = true
		return p, nil
	}

	p.sudo = Sudo{}
	if m.OS != "windows" && !m.Privilege.Root {
		p.sudo = hs.sudo()
		if p.sudo.Path != "" && (!strings.HasPrefix(p.sudo.Path, "/") || !strings.HasPrefix(p.sudo.RootDir, "/")) {
			p.sudo = Sudo{Why: "the sudo given is not an absolute path"}
		}
	}

	for i, e := range pl.Entries {
		if err := b.entry(i, e); err != nil {
			return nil, err
		}
	}
	if err := b.assemble(); err != nil {
		return nil, err
	}
	p.finish()

	if o.ExpectPlan != "" && p.id != o.ExpectPlan {
		p.noRun = "the plan changed"
		return p, refuse(ErrPlanChanged, "%s: its id is now %s, not the expected %s; nothing was run. Review the new plan", ErrPlanChanged.Error(), p.id, o.ExpectPlan)
	}
	// The id stays the one over every step (section 3.1: --expect-plan
	// compares over all steps, then any unapproved entry means no step
	// runs), so --plan --yes prints the id --expect-plan accepts, and an
	// unapproved entry ends as "not approved" (exit 3), not as a changed
	// plan.
	if pl.RepoFile && !review && (o.Unattended || o.ExpectPlan != "") {
		b.applyApprovals()
	}
	if o.PlanOnly {
		p.noRun = "prepared for --plan or --print"
	}
	ok = true
	return p, nil
}

// finish computes the id over the steps as they are now.
func (p *Prepared) finish() {
	m, pl, o := p.plan.Machine, p.plan, p.opts
	p.header = idHeader{
		OS: m.OS, SudoUser: m.Privilege.SudoUser, Root: m.Privilege.Root, Elevated: m.Privilege.Elevated, WSL: m.WSL,
		ThirdParty: pl.ThirdParty, LocalCatalog: pl.LocalCatalog, RepoFile: pl.RepoFile, Content: p.content,
		FilePath: pl.FilePath, FileHash: pl.FileHash, OriginKind: string(pl.FileOrigin.Kind), OriginRef: pl.FileOrigin.Ref,
		CatalogID: pl.Catalog.ID, CatalogRevision: pl.Catalog.Revision,
		Unattended: o.Unattended, Ask: o.Ask, AcceptAgreements: o.AcceptAgreements, AcceptRepoKeys: o.AcceptRepoKeys,
		AllowElevated: o.AllowElevated, Refresh: o.Refresh,
	}
	pub := make([]Step, len(p.steps))
	for i, s := range p.steps {
		pub[i] = s.pub
	}
	p.id = computeID(p.header, pub)
}

func reviewWhy(pl plan.Plan, content bool) string {
	switch {
	case content || pl.ThirdParty:
		ref := "someone else's package file"
		if pl.FileOrigin.Ref != "" {
			ref = "someone else's setup " + packages.Safe(pl.FileOrigin.Ref)
		}
		return ref + " needs a person to review it"
	}
	return "a catalog given with --catalog needs a person to review it"
}

// reviewHeader names the origin or catalog of a plan that needs review.
func (p *Prepared) reviewHeader() string {
	if !p.review {
		return ""
	}
	return "Review needed: " + reviewWhy(p.plan, p.content) + "."
}

func ciTrue(env []string) bool {
	v, ok := execpath.System{}.LookupEnv(env, "CI")
	return ok && v == "true"
}

// retryBase is the command a person runs again, without the name.
func retryBase(req packages.Request, o Options) string {
	if o.RetryCommand != "" {
		return o.RetryCommand
	}
	base := "envmgr packages install"
	if req.File != "" {
		base += " --file " + shellWord(req.File)
	}
	if req.CatalogPath != "" {
		// Retrying with the built-in catalog could install something else.
		base += " --catalog " + shellWord(req.CatalogPath)
	}
	if req.Via != "" {
		base += " --via " + string(req.Via)
	}
	return base
}

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./\\-]+$`)

// shellWord shows a path as one word: bare, in single quotes, or Go-quoted
// when it is not safe text or holds a quote (the typographic single quotes
// included, which PowerShell also reads as quotes).
func shellWord(s string) string {
	switch {
	case plainWord.MatchString(s):
		return s
	case !strings.ContainsAny(s, "'\"\u2018\u2019\u201a\u201b") && packages.Safe(s) == s:
		return "'" + s + "'"
	}
	return packages.Safe(fmt.Sprintf("%q", s))
}

// builder holds what Prepare works with.
type builder struct {
	p         *Prepared
	ctx       context.Context
	basis     packages.Basis
	req       packages.Request
	retryBase string
	fails     map[pkgid.Manager]int
	broken    map[pkgid.Manager]bool
	pending   []step
}

func (b *builder) retry(name string) string {
	if b.p.content {
		return "envmgr setup --from " + b.p.origin
	}
	return b.retryBase + " " + packages.Safe(name)
}

// reviewCommand is what a person runs to review the request.
func (b *builder) reviewCommand() string {
	if b.p.content {
		return "envmgr setup --from " + b.p.origin
	}
	cmd := b.retryBase
	for _, g := range b.req.Groups {
		cmd += " --group " + packages.Safe(g)
	}
	for _, n := range b.req.Names {
		cmd += " " + packages.Safe(n)
	}
	return cmd
}

func (b *builder) decide(i int, o Outcome, reason string) {
	st := &b.p.entries[i]
	st.decided = true
	st.item.Outcome = o
	st.item.Reason = packages.Safe(reason)
	switch o {
	case Failed, NeedsPerson, NotRun, Interrupted:
		if st.item.Retry == "" {
			st.item.Retry = b.retry(b.p.plan.Entries[i].Name)
		}
	default:
		st.item.Retry = ""
	}
}

// decideAll makes every entry that would install "needs a person"; the
// others get their plan outcome. No query runs.
func (b *builder) decideAll(reason string) {
	for i, e := range b.p.plan.Entries {
		if e.Status == plan.Install {
			b.p.entries[i].item.Command = b.commandText(e)
			b.decide(i, NeedsPerson, reason)
			continue
		}
		b.planOutcome(i, e)
	}
}

// commandText is the planned command for display, without any query.
func (b *builder) commandText(e plan.Entry) string {
	if e.Action == nil || e.Action.Command == nil {
		return ""
	}
	c := e.Action.Command
	m := b.p.plan.Machine
	argv := append([]string{c.Path}, c.Args...)
	if m.OS != "windows" && c.Elevate && !m.Privilege.Root {
		argv = append([]string{"sudo", "--"}, argv...)
	}
	return displayLine(c.Env, argv, markerFor(m, c.Elevate, false))
}

// planOutcome decides an entry the plan did not mark install.
func (b *builder) planOutcome(i int, e plan.Entry) {
	switch e.Status {
	case plan.Present:
		r := e.Reason
		if e.FoundAt != "" {
			r = "found " + e.FoundAt
		}
		b.decide(i, Already, r)
	case plan.Skipped:
		b.decide(i, Skipped, e.Reason)
	case plan.Unknown:
		b.decide(i, Failed, e.Reason)
	case plan.Manual, plan.Blocked:
		r := e.Reason
		if e.HowTo != "" {
			r += " " + e.HowTo
		}
		var notes []string
		for _, mn := range e.Manual {
			t := mn.Note
			if mn.URL != "" {
				t += " " + mn.URL
			}
			notes = append(notes, t)
		}
		if len(notes) > 0 && !strings.Contains(r, "not run by envmgr") {
			r += "; not run by envmgr: " + strings.Join(notes, "; ")
		} else if len(notes) > 0 {
			r += ": " + strings.Join(notes, "; ")
		}
		b.decide(i, NeedsPerson, r)
		b.p.entries[i].item.Retry = ""
	default:
		b.decide(i, Failed, fmt.Sprintf("the plan says %s, which this envmgr does not know", packages.Safe(string(e.Status))))
	}
}

const (
	markerAdmin = "runs as administrator"
	markerRoot  = "runs as root"
)

func markerFor(m platform.Machine, elevate, viaSudo bool) string {
	switch {
	case m.OS == "windows" && m.Privilege.Elevated:
		return markerAdmin
	case m.OS != "windows" && m.Privilege.Root && !viaSudo:
		return markerRoot
	}
	return ""
}

func (b *builder) info(mg pkgid.Manager) (platform.ManagerInfo, bool) {
	for _, i := range b.p.plan.Managers {
		if i.Manager == mg {
			return cloneInfo(i), i.Usable && i.Path != ""
		}
	}
	return platform.ManagerInfo{}, false
}

// item returns the planned item of entry i (Input.Items is in entry order).
func (b *builder) item(i int, name string) pkgfile.Item {
	items := b.basis.Input.Items
	if i < len(items) && items[i].Name == name {
		return items[i]
	}
	for _, it := range items {
		if it.Name == name {
			return it
		}
	}
	return pkgfile.Item{Name: name}
}

func (b *builder) pkg(name string) catalog.Package {
	if c := b.basis.Input.Catalog; c != nil {
		return c.Packages[name]
	}
	return catalog.Package{}
}

// gated reports why driver d may not even be queried here, or "".
func (b *builder) gated(d manager.Driver) string {
	m := b.p.plan.Machine
	if m.OS == "windows" && m.Privilege.Elevated && !d.NeedsRoot() && !b.p.opts.AllowElevated {
		return fmt.Sprintf("this terminal is elevated, so %s would run as administrator (it is found through PATH or in a folder you can write); not checked as administrator. Run it again in a normal terminal, or add --allow-elevated", d.Name())
	}
	if d.Name() == pkgid.Choco {
		if b.p.dirsErr != nil {
			return "envmgr does not run choco: it cannot build choco's environment (" + b.p.dirsErr.Error() + ")"
		}
		if err := b.p.h.checkChoco(b.p.h.files); err != nil {
			return "envmgr does not run choco: " + err.Error()
		}
	}
	return ""
}

// elevatedWindows: everything envmgr starts runs as administrator.
func (p *Prepared) elevatedWindows() bool {
	return p.plan.Machine.OS == "windows" && p.plan.Machine.Privilege.Elevated
}

// query runs one query of driver d in a new empty working folder (one only
// administrators may change, in an elevated Windows terminal). choco gets
// chocoEnv, with that folder as TEMP; every other manager the cleaned
// environment.
func (p *Prepared) query(ctx context.Context, d manager.Driver, f func(manager.Query) error) error {
	dir, remove, err := p.h.workDir(p.elevatedWindows())
	if err != nil {
		return fmt.Errorf("making a working folder for a query: %w", err)
	}
	defer remove()
	env := cloneStrings(p.env)
	if d.Name() == pkgid.Choco {
		if p.dirsErr != nil {
			return p.dirsErr
		}
		if env, err = chocoEnv(p.dirs, dir); err != nil {
			return err
		}
	}
	return f(manager.Query{Runner: p.h.runner, Env: env, Dir: dir, Files: p.files})
}

func (p *Prepared) installed(ctx context.Context, d manager.Driver, info platform.ManagerInfo, src catalog.Source) (manager.Presence, error) {
	pres := manager.PresenceUnknown
	err := p.query(ctx, d, func(q manager.Query) error {
		var qerr error
		pres, qerr = d.Installed(ctx, q, info, src)
		return qerr
	})
	return pres, err
}

func (p *Prepared) available(ctx context.Context, d manager.Driver, info platform.ManagerInfo, src catalog.Source) (bool, error) {
	ok := false
	err := p.query(ctx, d, func(q manager.Query) error {
		var qerr error
		ok, qerr = d.Available(ctx, q, info, src)
		return qerr
	})
	return ok, err
}

// queryFailed counts a manager's query failures; the second in a row marks
// it broken for the run.
func (b *builder) queryFailed(mg pkgid.Manager, err error) {
	if errors.Is(err, manager.ErrNeedsPerson) {
		return
	}
	b.fails[mg]++
	if b.fails[mg] >= 2 {
		b.broken[mg] = true
	}
}

// entry decides entry i, or makes its step (pending, assembled later).
func (b *builder) entry(i int, e plan.Entry) error {
	p := b.p
	if e.Status != plan.Install {
		b.planOutcome(i, e)
		return nil
	}
	st := &p.entries[i]
	st.item.Retry = b.retry(e.Name)
	if e.Action == nil || e.Action.Kind != plan.ActionCommand || e.Action.Command == nil {
		kind := ""
		if e.Action != nil {
			kind = string(e.Action.Kind)
		}
		b.decide(i, Failed, fmt.Sprintf("the action kind %q is not one this envmgr runs; nothing was run", kind))
		return nil
	}
	if _, err := e.Action.Canonical(); err != nil {
		b.decide(i, Failed, "the action cannot be encoded: "+err.Error())
		return nil
	}
	cmd := cloneCommand(e.Action.Command)
	m := p.plan.Machine
	st.item.Command = b.commandText(e)
	d, err := b.p.h.driver(e.Manager, b.basis.Input.Drivers)
	if err != nil {
		b.decide(i, Failed, err.Error())
		return nil
	}
	info, usable := b.info(e.Manager)
	if !usable {
		b.decide(i, Failed, fmt.Sprintf("%s is not usable here", e.Manager))
		return nil
	}
	src := catalog.Source{ID: e.ID, Bucket: e.Bucket}
	viaSudo := m.OS != "windows" && d.NeedsRoot() && !m.Privilege.Root
	elevated := (m.OS == "windows" && m.Privilege.Elevated) || (m.OS != "windows" && (d.NeedsRoot() || m.Privilege.Root))
	st.item.Elevated = elevated
	st.bins = entryBinaries(e, b.item(i, e.Name), b.pkg(e.Name))

	// Gates that allow no process at all.
	if d.PreflightRequired() && !d.PreflightProven() {
		b.decide(i, NeedsPerson, fmt.Sprintf("envmgr does not run %s yet: its exact-name check is not proven; run it yourself if you want it", e.Manager))
		return nil
	}
	if why := b.gated(d); why != "" {
		if m.OS == "windows" && m.Privilege.Elevated && !d.NeedsRoot() && !p.opts.AllowElevated {
			p.adminRefused = append(p.adminRefused, packages.Safe(e.Name))
		}
		b.decide(i, NeedsPerson, why)
		return nil
	}
	if b.broken[e.Manager] {
		b.decide(i, Failed, fmt.Sprintf("not checked: %s could not answer for two packages in a row", e.Manager))
		return nil
	}

	// Presence, step 1: the chosen manager. A manager the plan installs first
	// is not there to ask: nothing was installed with it.
	pres, qerr := manager.NotInstalled, error(nil)
	if !info.Pending {
		pres, qerr = p.installed(b.ctx, d, info, src)
	}
	if err := b.ctx.Err(); err != nil {
		return err
	}
	switch {
	case qerr != nil && errors.Is(qerr, manager.ErrNeedsPerson):
		b.decide(i, NeedsPerson, "could not tell whether it is installed: "+qerr.Error())
		return nil
	case qerr != nil:
		b.queryFailed(e.Manager, qerr)
		b.decide(i, Failed, "could not tell whether it is installed, so nothing was run: "+qerr.Error())
		return nil
	case pres == manager.Installed:
		b.fails[e.Manager] = 0
		b.decide(i, Already, fmt.Sprintf("installed with %s", e.Manager))
		return nil
	case pres != manager.NotInstalled:
		b.decide(i, Failed, "could not tell whether it is installed, so nothing was run")
		return nil
	}
	b.fails[e.Manager] = 0

	// Presence, step 2: another usable manager with a source for it.
	if other, err := b.otherManager(i, e); err != nil {
		return err
	} else if other != "" {
		b.decide(i, Already, fmt.Sprintf("installed with %s", other))
		return nil
	}

	// Can it run here at all?
	switch {
	case m.OS == "windows" && d.NeedsRoot() && !m.Privilege.Elevated:
		b.decide(i, NeedsPerson, fmt.Sprintf("%s needs an elevated (administrator) terminal; envmgr never elevates on Windows. Run it from one", e.Manager))
		return nil
	case viaSudo && p.sudo.Path == "":
		why := p.sudo.Why
		if why == "" {
			why = "no sudo"
		}
		b.decide(i, NeedsPerson, fmt.Sprintf("it needs root, and %s; run it as root yourself", why))
		return nil
	}
	if p.opts.Unattended {
		switch {
		case (e.Manager == pkgid.Dnf || e.Manager == pkgid.Pacman) && !p.opts.AcceptRepoKeys:
			b.decide(i, NeedsPerson, fmt.Sprintf("not run unattended: %s would ask its own questions (it may also ask to accept a repository signing key); add --accept-repo-keys or run it in a terminal", e.Manager))
			return nil
		case e.Manager == pkgid.Choco && !p.opts.AcceptAgreements:
			b.decide(i, NeedsPerson, "not run unattended: choco would ask to accept the licence; add --accept-agreements or run it in a terminal")
			return nil
		}
	}

	// The exact-name preflight (deferred to Run after --refresh: the lists
	// it reads may be missing until then; Run checks again before every
	// install anyway).
	if d.PreflightRequired() && !(p.opts.Refresh && e.Manager == pkgid.Apt) {
		okName, aerr := p.available(b.ctx, d, info, src)
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if !okName || aerr != nil {
			if errors.Is(aerr, manager.ErrNotFound) {
				b.decide(i, Failed, "no such package, so nothing was run: "+errText(aerr))
			} else {
				b.queryFailed(e.Manager, aerr)
				b.decide(i, Failed, "could not check the exact package name, so nothing was run: "+errText(aerr))
			}
			return nil
		}
	}

	s, err := b.makeStep(i, e, d, info, src, cmd, viaSudo, elevated)
	if err != nil {
		b.decide(i, Failed, "refused: "+err.Error())
		return nil
	}
	if viaSudo && p.opts.Unattended {
		allowed, err := b.sudoAllows(s.pub.Argv)
		if err != nil {
			return err
		}
		if !allowed {
			b.decide(i, NeedsPerson, "sudo would ask for a password (or does not allow this command), and nobody is there to type it; run it in a terminal without --yes")
			return nil
		}
	}
	st.item.Command = s.pub.Line()
	b.pending = append(b.pending, s)
	return nil
}

func errText(err error) string {
	if err == nil {
		return "the manager gave no answer"
	}
	return err.Error()
}

// otherManager is presence step 2: the first other usable manager with a
// catalog source (any variant) or a file mapping for the entry that says it
// is installed. A query that fails is a warning.
func (b *builder) otherManager(i int, e plan.Entry) (pkgid.Manager, error) {
	p := b.p
	it := b.item(i, e.Name)
	pkg := b.pkg(e.Name)
	for _, info := range p.plan.Managers {
		if info.Manager == e.Manager || !info.Usable || info.Pending || info.Path == "" || b.broken[info.Manager] {
			continue
		}
		var srcs []catalog.Source
		if mp, ok := it.Map[info.Manager]; ok {
			srcs = append(srcs, catalog.Source{ID: mp.ID, Bucket: mp.Bucket})
		}
		for _, s := range pkg.Sources[info.Manager] {
			srcs = append(srcs, catalog.Source{ID: s.ID, Bucket: s.Bucket})
		}
		if len(srcs) == 0 {
			continue
		}
		d, err := b.p.h.driver(info.Manager, b.basis.Input.Drivers)
		if err != nil || b.gated(d) != "" {
			continue
		}
		seen := map[[2]string]bool{}
		for _, s := range srcs {
			if seen[[2]string{s.ID, s.Bucket}] {
				continue
			}
			seen[[2]string{s.ID, s.Bucket}] = true
			pres, qerr := p.installed(b.ctx, d, cloneInfo(info), s)
			if err := b.ctx.Err(); err != nil {
				return "", err
			}
			if qerr != nil {
				b.queryFailed(info.Manager, qerr)
				p.warnings = append(p.warnings, packages.Safe(fmt.Sprintf("%s: could not ask %s whether it is installed: %v", e.Name, info.Manager, qerr)))
				continue
			}
			if pres == manager.Installed {
				return info.Manager, nil
			}
		}
	}
	return "", nil
}

// entryBinaries are the binaries the plan looked for: the item's, else the
// chosen source's, else the package's.
func entryBinaries(e plan.Entry, it pkgfile.Item, pkg catalog.Package) []string {
	if it.Binaries != nil {
		return cloneStrings(it.Binaries)
	}
	if e.Source == plan.SourceCatalog {
		for _, s := range pkg.Sources[e.Manager] {
			if s.ID == e.ID && s.Bucket == e.Bucket && s.Binaries != nil {
				return cloneStrings(s.Binaries)
			}
		}
	}
	return cloneStrings(pkg.Binaries)
}

// rootEnv is the whole environment of a program run as root (through sudo,
// or by envmgr running as root): a fixed PATH and the terminal type, nothing
// else from the person's environment (APT_CONFIG, a profile's PATH...).
func rootEnv(env []string) []string {
	out := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if v, ok := (execpath.System{GOOS: "linux"}).LookupEnv(env, "TERM"); ok && termName.MatchString(v) {
		out = append(out, "TERM="+v)
	}
	return out
}

var termName = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)

// mergeEnv is env with add's variables set (replacing the same names).
func mergeEnv(goos string, env, add []string) []string {
	out := make([]string, 0, len(env)+len(add))
	names := map[string]bool{}
	key := func(n string) string {
		if goos == "windows" {
			return strings.ToUpper(n)
		}
		return n
	}
	for _, a := range add {
		n, _, _ := strings.Cut(a, "=")
		names[key(n)] = true
	}
	for _, e := range env {
		n, _, _ := strings.Cut(e, "=")
		if !names[key(n)] {
			out = append(out, e)
		}
	}
	return append(out, add...)
}

// makeStep builds the step of an install entry.
func (b *builder) makeStep(i int, e plan.Entry, d manager.Driver, info platform.ManagerInfo, src catalog.Source, cmd *manager.Command, viaSudo, elevated bool) (step, error) {
	p := b.p
	m := p.plan.Machine
	argv := append([]string{cmd.Path}, cmd.Args...)
	var env []string
	dir := ""
	isChoco := d.Name() == pkgid.Choco
	switch {
	case d.NeedsRoot() && m.OS != "windows":
		if len(cmd.Env) > 0 {
			return step{}, errors.New("a command that runs as root gets no environment from envmgr")
		}
		env = rootEnv(p.env)
	case isChoco:
		// chocoEnv, built in Run with the step's working folder.
		if len(cmd.Env) > 0 {
			return step{}, errors.New("choco runs as administrator and gets no environment from the person")
		}
		if p.dirsErr != nil {
			return step{}, p.dirsErr
		}
	default:
		env = mergeEnv(m.OS, p.env, cmd.Env)
	}
	if viaSudo {
		var err error
		if argv, err = b.sudoArgv(argv); err != nil {
			return step{}, err
		}
		dir = p.sudo.RootDir
	}
	if d.Name() == pkgid.Scoop && m.OS == "windows" {
		// scoop's PowerShell path comes from SystemRoot in the environment,
		// which the person's programs can set: it must be the system's own.
		if p.dirsErr != nil {
			return step{}, fmt.Errorf("the system's Windows PowerShell cannot be located: %v", p.dirsErr)
		}
		want := strings.TrimRight(p.dirs.SystemRoot, `\`) + `\System32\WindowsPowerShell\v1.0\powershell.exe`
		if !strings.EqualFold(argv[0], want) {
			return step{}, fmt.Errorf("scoop would run %s, not the system's Windows PowerShell %s (SystemRoot in the environment is not the system's)", displayArg(argv[0]), displayArg(want))
		}
	}
	if err := checkArgv(argv, cmd.Env); err != nil {
		return step{}, err
	}
	if !absPath(m.OS, argv[0]) {
		return step{}, fmt.Errorf("%s is not an absolute path", displayArg(argv[0]))
	}
	entry := cloneEntry(e)
	return step{
		pub: Step{Kind: StepInstall, Entry: entry, Action: cloneAction(*e.Action), Argv: argv, Env: cloneStrings(cmd.Env),
			Elevated: elevated, Sudo: viaSudo, Marker: markerFor(m, d.NeedsRoot(), viaSudo), Notes: cloneStrings(cmd.Notes)},
		entry: i, driver: d, info: info, src: src, env: env, dir: dir, stdin: !p.opts.Unattended, choco: isChoco,
	}, nil
}

// absPath: an absolute program path of goos (the machine described, which a
// test may describe from another OS): X:\... on Windows, /... elsewhere.
func absPath(goos, p string) bool {
	if goos == "windows" {
		return len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && p[2] == '\\'
	}
	return strings.HasPrefix(p, "/")
}

// sudoArgv wraps a root manager's command line in sudo: unattended runs get
// -n (never a prompt). Only the fixed manager paths are ever passed to sudo.
func (b *builder) sudoArgv(argv []string) ([]string, error) {
	if !sudoTargets[argv[0]] {
		return nil, fmt.Errorf("envmgr runs only apt-get, dnf and pacman at their fixed paths through sudo, not %s", displayArg(argv[0]))
	}
	out := []string{b.p.sudo.Path}
	if b.p.opts.Unattended {
		out = append(out, "-n")
	}
	out = append(out, "--")
	return append(out, argv...), nil
}

// sudoAllows asks sudo -n -l -- <command> whether the command may run
// without a password. It is a detached query (it cannot see a credential
// cached for this terminal, so such a run is reported as needing a person:
// the safe direction).
func (b *builder) sudoAllows(argv []string) (bool, error) {
	p := b.p
	cmd := argv[indexAfterDashes(argv):]
	args := append([]string{"-n", "-l", "--"}, cmd...)
	spec := proc.Spec{Path: p.sudo.Path, Args: args, Env: rootEnv(p.env), Dir: p.sudo.RootDir}
	res, err := p.h.runner.Query(b.ctx, spec, manager.QueryLimit)
	if cerr := b.ctx.Err(); cerr != nil {
		return false, cerr
	}
	return err == nil && res.ExitCode == 0, nil
}

// indexAfterDashes returns the index after the first "--" (sudo's end of
// options).
func indexAfterDashes(argv []string) int {
	for i, a := range argv {
		if a == "--" {
			return i + 1
		}
	}
	return len(argv)
}

// assemble orders the steps: sudo -v (attended), apt-get update
// (--refresh), the elevated installs, sudo -k, the others. Steps keep plan
// order within one manager, and managers the order they first appear in.
func (b *builder) assemble() error {
	p := b.p
	var elevated, plain []step
	for _, s := range b.pending {
		if s.driver.NeedsRoot() {
			elevated = append(elevated, s)
		} else {
			plain = append(plain, s)
		}
	}
	elevated, plain = groupByManager(elevated), groupByManager(plain)
	anySudo, anyApt := false, false
	for _, s := range elevated {
		anySudo = anySudo || s.pub.Sudo
		anyApt = anyApt || s.pub.Entry.Manager == pkgid.Apt
	}
	var out []step
	if anySudo && !p.opts.Unattended {
		out = append(out, b.sudoStep(StepSudoValidate, "-v"))
	}
	if p.opts.Refresh && anyApt {
		r, err := b.refreshStep()
		if err != nil {
			return err
		}
		if r != nil {
			out = append(out, *r)
		} else {
			// sudo -n -l refused apt-get update: no apt install runs.
			var kept []step
			for _, s := range elevated {
				if s.pub.Entry.Manager == pkgid.Apt {
					b.decide(s.entry, NeedsPerson, "sudo would ask for a password to refresh the package lists, and nobody is there to type it; run it in a terminal without --yes")
					continue
				}
				kept = append(kept, s)
			}
			elevated = kept
		}
	}
	out = append(out, elevated...)
	if anySudo {
		out = append(out, b.sudoStep(StepSudoDrop, "-k"))
	}
	out = append(out, plain...)
	p.steps = out
	b.dropIdleSudo()
	if p.opts.Refresh && !anyApt {
		p.notes = append(p.notes, "--refresh does nothing here: no apt install is planned.")
	}
	return nil
}

func groupByManager(list []step) []step {
	var order []pkgid.Manager
	by := map[pkgid.Manager][]step{}
	for _, s := range list {
		mg := s.pub.Entry.Manager
		if _, ok := by[mg]; !ok {
			order = append(order, mg)
		}
		by[mg] = append(by[mg], s)
	}
	var out []step
	for _, mg := range order {
		out = append(out, by[mg]...)
	}
	return out
}

func (b *builder) sudoStep(kind StepKind, flag string) step {
	p := b.p
	c := &manager.Command{Path: p.sudo.Path, Args: []string{flag}, Elevate: true}
	notes := []string{"sudo asks for your password itself; envmgr never reads it"}
	if kind == StepSudoDrop {
		notes = []string{"drops sudo's cached password before anything unelevated runs"}
	}
	return step{
		pub: Step{Kind: kind, Action: plan.Action{Kind: plan.ActionCommand, Command: c}, Argv: []string{p.sudo.Path, flag},
			Elevated: true, Sudo: true, Notes: notes},
		entry: -1, env: rootEnv(p.env), dir: p.sudo.RootDir, stdin: kind == StepSudoValidate,
	}
}

// refreshStep is apt-get update, elevated; nil when an unattended sudo
// would ask for a password.
func (b *builder) refreshStep() (*step, error) {
	p := b.p
	m := p.plan.Machine
	c := &manager.Command{Path: manager.AptPath, Args: []string{"update"}, Elevate: true}
	argv := []string{manager.AptPath, "update"}
	viaSudo := !m.Privilege.Root
	dir := ""
	if viaSudo {
		var err error
		if argv, err = b.sudoArgv(argv); err != nil {
			return nil, err
		}
		dir = p.sudo.RootDir
		if p.opts.Unattended {
			allowed, err := b.sudoAllows(argv)
			if err != nil {
				return nil, err
			}
			if !allowed {
				return nil, nil
			}
		}
	}
	return &step{
		pub: Step{Kind: StepRefresh, Action: plan.Action{Kind: plan.ActionCommand, Command: c}, Argv: argv, Elevated: true, Sudo: viaSudo,
			Marker: markerFor(m, true, viaSudo), Notes: []string{"refreshes apt's package lists (--refresh); it upgrades nothing"}},
		entry: -1, env: rootEnv(p.env), dir: dir, stdin: !p.opts.Unattended,
	}, nil
}

// dropIdleSudo removes sudo -v, apt-get update and sudo -k when no elevated
// install remains.
func (b *builder) dropIdleSudo() {
	p := b.p
	elevatedInstall, sudoInstall := false, false
	for _, s := range p.steps {
		if s.pub.Kind == StepInstall && s.driver != nil && s.driver.NeedsRoot() {
			elevatedInstall = true
			sudoInstall = sudoInstall || s.pub.Sudo
		}
	}
	var kept []step
	for _, s := range p.steps {
		switch s.pub.Kind {
		case StepSudoValidate, StepSudoDrop:
			if !sudoInstall {
				continue
			}
		case StepRefresh:
			if !elevatedInstall {
				continue
			}
		}
		kept = append(kept, s)
	}
	p.steps = kept
}

// applyApprovals keeps only approved repository entries in an unreviewed
// run (section 2). --expect-plan: one unapproved entry and nothing runs.
func (b *builder) applyApprovals() {
	p := b.p
	store := openApprovals(p.svc, p.home)
	if store.why != "" {
		p.warnings = append(p.warnings, store.why)
	}
	review := "this package file belongs to your dotfiles repository and this machine has no approval for this entry of it as it is now; review it once: " + b.reviewCommand()
	var kept []step
	unapproved := false
	for _, s := range p.steps {
		if s.pub.Kind != StepInstall {
			kept = append(kept, s)
			continue
		}
		if store.approved(p.plan.FilePath, p.plan.FileHash, entryKey(s.pub.Entry, s.pub.Elevated)) {
			kept = append(kept, s)
			continue
		}
		unapproved = true
		b.decide(s.entry, NeedsPerson, review)
	}
	if unapproved && p.opts.ExpectPlan != "" {
		for _, s := range kept {
			if s.pub.Kind == StepInstall {
				b.decide(s.entry, NeedsPerson, "not run: --expect-plan runs nothing while any entry of this repository file is not approved; review it once: "+b.reviewCommand())
			}
		}
		kept = nil
	}
	p.steps = kept
	b.dropIdleSudo()
}

// RecordApproval records, after a person confirmed this plan on a terminal,
// that they reviewed every entry that has a step: the file hash and each
// entry's name, action kind, manager, bucket, id and elevation. It does
// nothing (nil) unless the plan is a repository file that needs no review
// and the run is reviewed (not Unattended, no ExpectPlan, not PlanOnly).
// Same hash: entries are added to the record; another hash replaces it. An
// unusable or invalid approvals file is not overwritten: the error says why.
func (p *Prepared) RecordApproval() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	o := p.opts
	if !p.plan.RepoFile || p.review || o.Unattended || o.ExpectPlan != "" || o.PlanOnly || p.noRun != "" || p.plan.FilePath == "" || p.plan.FileHash == "" {
		return nil
	}
	var keys []approvalEntry
	for _, s := range p.steps {
		if s.pub.Kind == StepInstall {
			keys = append(keys, entryKey(s.pub.Entry, s.pub.Elevated))
		}
	}
	if len(keys) == 0 {
		return nil
	}
	store := openApprovals(p.svc, p.home)
	return store.record(p.plan.FilePath, p.plan.FileHash, keys, p.h.now())
}
