// Package remoteplan is the planner of package requests (admin panel phase
// F, .claude/plans/admin-panel-phase-F.md, section 4): it implements
// pkgrequest.Planner with envmgr's own package code, for the agent on a
// child machine. A parent names groups of the machine's package file or
// built-in catalog packages (pkgrequest.Spec); RequestFor maps them onto a
// packages.Request with every other field zero, so the machine's own file,
// catalog and package managers decide everything else.
//
// It never installs anything. Options and Check plan without the install
// engine (packages.Service.PlanBasis: no process, no write). Plan runs the
// engine's Prepare with plan-only options and nothing else, under which the
// engine itself refuses to start any installer whatever runner it resolved,
// reads the engine's decisions into a summary and closes what it prepared:
// the planner's view of a prepared plan (preparedPlan) has no method that
// runs or records anything. It never builds or names a process runner: the
// engine picks its own (in a test binary, one that refuses every program).
//
// What leaves the machine is a summary: names, statuses, managers, package
// ids, buckets and the sudo flags. Command lines, environments, notes,
// reasons, paths and file contents stay on the machine, where
// `envmgr packages pending approve` shows the full review.
package remoteplan

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"

	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/packages/manager"
	"github.com/andradev-io/environment-manager/internal/packages/pkgfile"
	"github.com/andradev-io/environment-manager/internal/packages/plan"
	"github.com/andradev-io/environment-manager/internal/pkgid"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
)

// Errors of the planner besides a *pkgrequest.Refusal and the context's
// errors. Their texts are fixed: the service's and the engine's own errors,
// which may name paths, never leave the planner.
var (
	// ErrInvalidSpec: the spec names no valid groups or catalog names
	// (pkgrequest.Spec.Validate). The agent validates every spec before it
	// reaches the planner.
	ErrInvalidSpec = errors.New("the request names no valid package groups or catalog packages")
	// ErrPlanFailed: the machine could not make the plan (plan_failed).
	ErrPlanFailed = errors.New(pkgrequest.ErrorText(pkgrequest.ReasonPlanFailed))
	// ErrOptionsFailed: the machine could not list its built-in catalog.
	ErrOptionsFailed = errors.New("the machine could not list its built-in package catalog")
)

// Planner plans package requests on this machine (pkgrequest.Planner). The
// zero value is the agent's: every call builds its packages.Service from this
// process's environment at that moment (os.Environ, as the commands do; the
// service cleans it of any active profile, and a --home given to `envmgr
// agent run` is in it), and Plan gives the engine the zero install.Host,
// whose nil Runner lets the engine pick its own.
type Planner struct {
	// Service plans; nil is a new packages.Service{Environ: os.Environ()}
	// per call.
	Service *packages.Service
	// Host is the install engine's host; nil is the zero install.Host.
	// Tests give it a recording runner; under plan-only options the engine
	// refuses that runner's Attach as well.
	Host *install.Host

	// prepare replaces the engine's Prepare, in this package's tests only.
	prepare func(ctx context.Context, h *install.Host, svc *packages.Service, req packages.Request, o install.Options) (preparedPlan, error)
}

var _ pkgrequest.Planner = (*Planner)(nil)

// New returns the planner the agent uses: the zero Planner.
func New() *Planner { return &Planner{} }

// preparedPlan is what the planner reads of the engine's install.Prepared:
// the plan id, whether the plan needs review, the plan, its steps and the
// entries the engine decided, and Close. Nothing in it runs or records
// anything.
type preparedPlan interface {
	ID() string
	NeedsReview() bool
	Plan() plan.Plan
	Steps() []install.Step
	Items() []install.Item
	Close() error
}

var _ preparedPlan = (*install.Prepared)(nil)

// RequestFor is the packages.Request of a request's spec. The agent's plan
// and the approval on the machine both use it, so the two plan the same
// request. Groups give Request{Groups} (the package file is located as for
// `envmgr packages install --group`); names give Request{Names, IgnoreFile,
// BuiltinOnly} (built-in catalog ids only: no package file is read). Every
// other field stays zero: no file, content, policy, origin, catalog path,
// manager or target, and no Bootstrap: a request from a parent never plans
// the nix install through apt (that stays a choice made on the machine with
// `envmgr packages plan|install` or the setup wizard). A spec that is not valid (both lists, or neither) gives
// a request the service refuses, never one that plans every group.
func RequestFor(s pkgrequest.Spec) packages.Request {
	if len(s.Groups) > 0 && s.Names == nil {
		return packages.Request{Groups: slices.Clone(s.Groups)}
	}
	r := packages.Request{Names: slices.Clone(s.Names), IgnoreFile: true, BuiltinOnly: true}
	if len(s.Groups) > 0 {
		r.Groups = slices.Clone(s.Groups) // refused: a names-only request takes no groups
	}
	return r
}

// planOptions are the install engine's options of every remote plan: plan
// only, and nothing a person would choose with a flag.
func planOptions() install.Options { return install.Options{PlanOnly: true} }

// Options lists what a request may name on this machine (packages.options):
// the groups of its package file, located as for a plan, with their item
// counts and whether the file is someone else's (needsReview), and the
// built-in catalog's id, revision and package names. It plans without the
// engine (packages.Service.PlanBasis): no process, no write.
//
// The groups offered are the ones a request can name, as Check decides: a
// file that plans as a whole offers every group; a file that parses but does
// not plan as a whole (two groups define one package differently, say)
// offers each group that plans on its own (usableGroups), so a conflict
// shows only when one request names groups that conflict. No package file
// gives file.found false; a file that does not parse, or of which no group
// plans on its own (Check refuses each with file_invalid), gives found and
// invalid, with no group. An answer over pkgrequest.MaxOptionGroups groups or
// MaxCatalogNames names is refused with plan_too_large, never cut.
func (p *Planner) Options(ctx context.Context) (pkgrequest.Options, error) {
	var out pkgrequest.Options
	svc := p.service()
	res, basis, err := svc.PlanBasis(ctx, packages.Request{}, manager.Mode{})
	switch {
	case err == nil && basis.Input.File != nil:
		out.File = optionsFile(basis.Input.File, res.Plan.NeedsReview())
	case err == nil:
		// Nothing was read (a plan without a file plans names only).
	case ctx.Err() != nil:
		return pkgrequest.Options{}, ctx.Err()
	case errors.Is(err, pkgfile.ErrNoFile):
		// No package file: no groups to offer.
	case errors.Is(err, pkgfile.ErrInvalid):
		out.File = pkgrequest.OptionsFile{Found: true, Invalid: true}
	default:
		f, ferr := usableGroups(ctx, svc)
		if ferr != nil {
			return pkgrequest.Options{}, ferr
		}
		out.File = f
	}
	if len(out.File.Groups) > pkgrequest.MaxOptionGroups {
		return pkgrequest.Options{}, refusal(pkgrequest.CodePlanTooLarge)
	}
	cat, _, _, err := packages.Catalog("")
	if err != nil || cat == nil {
		return pkgrequest.Options{}, ErrOptionsFailed
	}
	names := make([]string, 0, len(cat.Packages))
	for name := range cat.Packages {
		if !pkgid.ValidName(name) {
			return pkgrequest.Options{}, ErrOptionsFailed
		}
		names = append(names, name)
	}
	slices.Sort(names)
	if len(names) > pkgrequest.MaxCatalogNames || len(cat.ID) > pkgrequest.MaxStringBytes {
		return pkgrequest.Options{}, refusal(pkgrequest.CodePlanTooLarge)
	}
	out.Catalog = pkgrequest.OptionsCatalog{ID: cat.ID, Revision: cat.Revision, Names: names}
	return out, nil
}

// optionsFile describes a package file that planned: its groups in file
// order with their item counts. A group name that is not a valid name (the
// file reader refuses one) makes it a file no request can use.
func optionsFile(f *pkgfile.File, review bool) pkgrequest.OptionsFile {
	out := pkgrequest.OptionsFile{Found: true, NeedsReview: review}
	for _, g := range f.Groups {
		if !pkgid.ValidName(g.Name) {
			return pkgrequest.OptionsFile{Found: true, Invalid: true}
		}
		out.Groups = append(out.Groups, pkgrequest.OptionGroup{Name: g.Name, Items: len(g.Items)})
	}
	return out
}

// usableGroups describes a package file that did not plan as a whole: the
// groups that plan on their own, each planned by svc exactly as Check plans
// a request of that one group (RequestFor), in file order with their item
// counts. The file is the one svc locates (packages.Service.Check, which
// reads only), parsed under the rules of a located file. It answers invalid
// when the file cannot be located again, does not parse, has a group name
// that is not a valid name or has no group that plans; plan_too_large over
// pkgrequest.MaxOptionGroups groups, before any is planned; and the
// context's error when it ends.
func usableGroups(ctx context.Context, svc *packages.Service) (pkgrequest.OptionsFile, error) {
	invalid := pkgrequest.OptionsFile{Found: true, Invalid: true}
	rep, err := svc.Check(ctx, packages.CheckRequest{})
	if cerr := ctx.Err(); cerr != nil {
		return pkgrequest.OptionsFile{}, cerr
	}
	if errors.Is(err, pkgfile.ErrNoFile) {
		return pkgrequest.OptionsFile{}, nil // gone since the plan looked
	}
	if err != nil || !rep.Parsed || rep.Path == "" {
		return invalid, nil
	}
	loc, err := pkgfile.Locate(rep.Path, "", "")
	if err != nil {
		return invalid, nil
	}
	data, err := pkgfile.Read(loc)
	if err != nil {
		return invalid, nil
	}
	f, err := pkgfile.Parse(data, pkgfile.Private)
	if err != nil {
		return invalid, nil
	}
	if len(f.Groups) > pkgrequest.MaxOptionGroups {
		return pkgrequest.OptionsFile{}, refusal(pkgrequest.CodePlanTooLarge)
	}
	out := pkgrequest.OptionsFile{Found: true}
	for _, g := range f.Groups {
		if !pkgid.ValidName(g.Name) {
			return invalid, nil
		}
		res, _, err := svc.PlanBasis(ctx, RequestFor(pkgrequest.Spec{Groups: []string{g.Name}}), manager.Mode{})
		if cerr := ctx.Err(); cerr != nil {
			return pkgrequest.OptionsFile{}, cerr
		}
		if err != nil {
			continue // Check refuses this group: file_invalid
		}
		out.NeedsReview = out.NeedsReview || res.Plan.NeedsReview()
		out.Groups = append(out.Groups, pkgrequest.OptionGroup{Name: g.Name, Items: len(g.Items)})
	}
	if len(out.Groups) == 0 {
		return invalid, nil
	}
	return out, nil
}

// Check decides, before a request is stored (packages.request, step 3),
// whether this machine can plan s at all, without the engine
// (packages.Service.PlanBasis: no process, no write). It answers nil or a
// *pkgrequest.Refusal:
//
//   - no_package_file: groups, and the machine has no package file;
//   - file_invalid: the file does not parse, or cannot be planned for these
//     groups for another reason (`envmgr packages plan` there shows why);
//   - unknown_group: the file has no such group;
//   - unknown_package, with Name the first requested name (request order)
//     the built-in catalog lacks; manual and blocked names are not refused:
//     they plan as needing a person;
//   - needs_review: someone else's package file (decision 9);
//   - plan_too_large: over pkgrequest.MaxPlanItems entries;
//   - packages_unavailable: a names request that cannot be planned for any
//     other reason.
//
// Only a context that ended gives another error (the context's), and a spec
// that is not valid ErrInvalidSpec.
func (p *Planner) Check(ctx context.Context, s pkgrequest.Spec) error {
	if err := s.Validate(); err != nil {
		return ErrInvalidSpec
	}
	res, _, err := p.service().PlanBasis(ctx, RequestFor(s), manager.Mode{})
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		return refusal(checkCode(err, s))
	}
	if name := firstUnknown(res.Plan, s.Names); name != "" {
		return &pkgrequest.Refusal{Code: pkgrequest.CodeUnknownPackage, Name: name}
	}
	if res.Plan.NeedsReview() {
		return refusal(pkgrequest.CodeNeedsReview)
	}
	if len(res.Plan.Entries) > pkgrequest.MaxPlanItems {
		return refusal(pkgrequest.CodePlanTooLarge)
	}
	return nil
}

// checkCode maps a planning error of s to its check code by the service's
// sentinels: pkgfile.ErrNoFile, pkgfile.ErrInvalid, and pkgfile.Select's
// pkgfile.ErrUnknownGroup for a group the file does not have.
func checkCode(err error, s pkgrequest.Spec) string {
	switch {
	case errors.Is(err, pkgfile.ErrNoFile):
		return pkgrequest.CodeNoPackageFile
	case errors.Is(err, pkgfile.ErrInvalid):
		return pkgrequest.CodeFileInvalid
	case len(s.Groups) > 0 && errors.Is(err, pkgfile.ErrUnknownGroup):
		return pkgrequest.CodeUnknownGroup
	case len(s.Groups) > 0:
		return pkgrequest.CodeFileInvalid
	}
	return pkgrequest.CodePackagesUnavailable
}

// firstUnknown is the first entry of pl, in plan (request) order, that is
// one of names and that the plan found in neither the catalog nor a file.
func firstUnknown(pl plan.Plan, names []string) string {
	for _, e := range pl.Entries {
		if e.Status == plan.Unknown && slices.Contains(names, e.Name) {
			return e.Name
		}
	}
	return ""
}

// Plan computes the plan of s on this machine (packages.request, step 5):
// the engine's Prepare with plan-only options and nothing else asks the
// package managers read-only questions, and refuses itself to start any
// installer. Plan reads the plan id, the steps and the decided entries into
// a summary (summarize) and closes what the engine prepared; it installs
// nothing and records nothing.
//
// Errors: the context's when it ended (its deadline is plan_timeout); a
// *pkgrequest.Refusal with needs_review (the package file became someone
// else's since Check) or plan_too_large (over MaxPlanItems items or
// MaxPlanSteps steps); else ErrPlanFailed or ErrInvalidSpec (plan_failed).
func (p *Planner) Plan(ctx context.Context, s pkgrequest.Spec) (pkgrequest.Plan, error) {
	if err := s.Validate(); err != nil {
		return pkgrequest.Plan{}, ErrInvalidSpec
	}
	h := p.Host
	if h == nil {
		h = &install.Host{}
	}
	prepare := p.prepare
	if prepare == nil {
		prepare = enginePrepare
	}
	pp, err := prepare(ctx, h, p.service(), RequestFor(s), planOptions())
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return pkgrequest.Plan{}, cerr
		}
		return pkgrequest.Plan{}, ErrPlanFailed
	}
	defer pp.Close()
	if pp.NeedsReview() {
		return pkgrequest.Plan{}, refusal(pkgrequest.CodeNeedsReview)
	}
	return summarize(pp)
}

// enginePrepare is the engine's own Prepare.
func enginePrepare(ctx context.Context, h *install.Host, svc *packages.Service, req packages.Request, o install.Options) (preparedPlan, error) {
	pp, err := h.Prepare(ctx, svc, req, o)
	if err != nil {
		if pp != nil {
			_ = pp.Close()
		}
		return nil, err
	}
	return pp, nil
}

// summarize reads a prepared plan into the summary that leaves the machine
// (section 8). Items follow the engine's decisions after its queries, in
// plan order: an entry with an install step is install, with the manager,
// package id, bucket and sudo flags of its step; an entry the engine decided
// gets its outcome (present, needs_person, failed or skipped) and the
// manager, package id and bucket of the source the plan had chosen for it,
// if it had one, a present entry only when that source found it
// (namesChosenSource). The plan's own statuses manual, blocked and unknown never
// appear: the engine decides them as needing a person or failed. An empty
// or malformed plan id, a plan made as root or in an elevated Windows
// terminal (decision 7) and anything the summary cannot describe exactly
// fail the plan (ErrPlanFailed); over the limits it is plan_too_large.
func summarize(pp preparedPlan) (pkgrequest.Plan, error) {
	id := pp.ID()
	if !pkgrequest.ValidPlanID(id) {
		return pkgrequest.Plan{}, ErrPlanFailed
	}
	pl := pp.Plan()
	if privileged(pl.Machine) {
		return pkgrequest.Plan{}, ErrPlanFailed
	}
	steps, decided := pp.Steps(), pp.Items()
	if len(pl.Entries) > pkgrequest.MaxPlanItems || len(steps) > pkgrequest.MaxPlanSteps {
		return pkgrequest.Plan{}, refusal(pkgrequest.CodePlanTooLarge)
	}

	var counts pkgrequest.PlanSteps
	installs := map[string]install.Step{}
	for _, st := range steps {
		switch st.Kind {
		case install.StepInstall:
			if _, twice := installs[st.Entry.Name]; twice {
				return pkgrequest.Plan{}, ErrPlanFailed
			}
			installs[st.Entry.Name] = st
			counts.Install++
		case install.StepSudoValidate:
			counts.SudoValidate = true
		case install.StepRefresh:
			counts.Refresh = true
		case install.StepSudoDrop:
			counts.SudoDrop = true
		default:
			return pkgrequest.Plan{}, ErrPlanFailed
		}
	}
	outcomes := map[string]install.Item{}
	for _, it := range decided {
		if _, twice := outcomes[it.Name]; twice {
			return pkgrequest.Plan{}, ErrPlanFailed
		}
		outcomes[it.Name] = it
	}

	items := make([]pkgrequest.PlanItem, 0, len(pl.Entries))
	for _, e := range pl.Entries {
		st, isStep := installs[e.Name]
		dec, isDecided := outcomes[e.Name]
		var it pkgrequest.PlanItem
		switch {
		case isStep && !isDecided:
			it = pkgrequest.PlanItem{Name: e.Name, Status: pkgrequest.StatusInstall,
				Manager: string(st.Entry.Manager), ID: st.Entry.ID, Bucket: st.Entry.Bucket,
				Elevated: st.Elevated, Sudo: st.Sudo}
			delete(installs, e.Name)
		case isDecided && !isStep:
			status, ok := decidedStatus(dec.Outcome)
			if !ok {
				return pkgrequest.Plan{}, ErrPlanFailed
			}
			it = pkgrequest.PlanItem{Name: e.Name, Status: status}
			if namesChosenSource(e, status, dec) {
				it.Manager, it.ID, it.Bucket = string(e.Manager), e.ID, e.Bucket
			}
			delete(outcomes, e.Name)
		default:
			// Both, neither, or an entry named twice.
			return pkgrequest.Plan{}, ErrPlanFailed
		}
		if err := checkItem(it); err != nil {
			return pkgrequest.Plan{}, err
		}
		items = append(items, it)
	}
	if len(installs) > 0 || len(outcomes) > 0 {
		// A step or a decision for no entry of the plan.
		return pkgrequest.Plan{}, ErrPlanFailed
	}
	return pkgrequest.Plan{PlanID: id, Items: items, Steps: counts}, nil
}

// namesChosenSource reports whether the summary item of e, an entry the
// engine decided with dec (summary status status), names the source the plan
// chose for it (e's manager, package id and bucket). Only an entry the plan
// would install has one. A present entry names it only when the engine found
// the package with that very source (its presence step 1): when another
// manager found it (step 2), the summary cannot say with which of that
// manager's ids, and the chosen source did not find it, so it names none;
// neither does an entry found by its binary on PATH. needs_person, failed and
// skipped name the chosen source: the manager the person at the machine
// would use.
func namesChosenSource(e plan.Entry, status string, dec install.Item) bool {
	if e.Status != plan.Install {
		return false
	}
	return status != pkgrequest.StatusPresent || foundBy(dec) == e.Manager
}

// foundBy is the manager whose query found a decided entry installed: the
// engine decides such an entry Already with the reason "installed with
// <manager>", for the chosen manager (presence step 1) and for another one
// (step 2) alike. "" for any other decision, such as a binary found on PATH.
// The reason itself never leaves the machine.
func foundBy(dec install.Item) pkgid.Manager {
	m, ok := strings.CutPrefix(dec.Reason, "installed with ")
	if dec.Outcome != install.Already || !ok || !pkgid.Known(pkgid.Manager(m)) {
		return ""
	}
	return pkgid.Manager(m)
}

// decidedStatus is the summary status of an entry the engine decided while
// it planned. Installed, not run and interrupted are outcomes of a run,
// never of a plan.
func decidedStatus(o install.Outcome) (string, bool) {
	switch o {
	case install.Already:
		return pkgrequest.StatusPresent, true
	case install.NeedsPerson:
		return pkgrequest.StatusNeedsPerson, true
	case install.Failed:
		return pkgrequest.StatusFailed, true
	case install.Skipped:
		return pkgrequest.StatusSkipped, true
	}
	return "", false
}

// privileged: the plan was made as root (Unix) or in an elevated Windows
// terminal. The agent refuses such a machine before it plans (Target
// .Privileged); a summary never describes one, because its steps would not
// be those a person runs in a normal terminal.
func privileged(m platform.Machine) bool {
	return m.Privilege.Root || m.Privilege.Elevated
}

// checkItem checks one summary item as the hub will (pkgrequest's closed
// lists, the pkgid rules, the string limit; pkgrequest.ValidateReport, which
// a test runs on every shape of summary this package builds): a valid name
// and status; no manager, id or bucket at all (never on an install item), or
// a manager of pkgrequest.Managers with a package id valid for it and, on a
// scoop item only, a valid bucket; the sudo flags only on an install item,
// and elevated exactly when it runs through sudo.
func checkItem(it pkgrequest.PlanItem) error {
	for _, s := range []string{it.Name, it.Status, it.Manager, it.ID, it.Bucket} {
		if len(s) > pkgrequest.MaxStringBytes {
			return refusal(pkgrequest.CodePlanTooLarge)
		}
	}
	ok := pkgid.ValidName(it.Name) && slices.Contains(pkgrequest.PlanStatuses, it.Status) &&
		it.Elevated == it.Sudo && (it.Status == pkgrequest.StatusInstall || !it.Sudo)
	switch {
	case !ok:
	case it.Manager == "":
		ok = it.ID == "" && it.Bucket == "" && it.Status != pkgrequest.StatusInstall
	default:
		ok = slices.Contains(pkgrequest.Managers, it.Manager) &&
			pkgid.CheckID(pkgid.Manager(it.Manager), it.ID) == nil &&
			(it.Bucket == "" || it.Manager == string(pkgid.Scoop) && pkgid.CheckBucket(it.Bucket) == nil)
	}
	if !ok {
		return ErrPlanFailed
	}
	return nil
}

// refusal is the planner's refusal with code.
func refusal(code string) error { return &pkgrequest.Refusal{Code: code} }

// service is the packages.Service a call plans with.
func (p *Planner) service() *packages.Service {
	if p.Service != nil {
		return p.Service
	}
	return &packages.Service{Environ: os.Environ()}
}
