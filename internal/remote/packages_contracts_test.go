package remote

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// Phase F contracts (C0): the packages ops and their argument rules, the
// child-local packages cap, the predicates, the executor stub, the
// per-cap allowance, the codes shared with internal/pkgrequest, the timings
// and the hub side of a packages relay (two-phase timer, no event, no job in
// hand, the Packages block only on a packages answer). Every test runs on
// temp folders with fake children; nothing plans or installs.

var packagesOpsAll = []string{OpPackagesOptions, OpPackagesRequest, OpPackagesCancel}

const pkgTestRequestID = "00112233445566778899aabbccddeeff"

// pkgJob is a valid job of a packages op.
func pkgJob(op string) Job {
	switch op {
	case OpPackagesRequest:
		return Job{Op: op, Args: JobArgs{RequestID: pkgTestRequestID, PackageGroups: []string{"base"}, RequestedBy: pkgrequest.RequestedByAdmin}}
	case OpPackagesCancel:
		return Job{Op: op, Args: JobArgs{RequestID: pkgTestRequestID}}
	}
	return Job{Op: op}
}

func TestPackagesCapIsLocalOnly(t *testing.T) {
	if CapPackages != "packages" || !slices.Equal(LocalCaps, []string{CapDotfiles, CapPackages}) {
		t.Fatalf("CapPackages %q, LocalCaps %v", CapPackages, LocalCaps)
	}
	if !IsLocalCap(CapPackages) || ValidCaps([]string{CapPackages}) || ValidCaps([]string{CapInventory, CapPackages}) {
		t.Fatal("packages must be a local cap and never an invite cap")
	}
	if !ValidCaps([]string{CapHosts, CapInventory}) {
		t.Fatal("ValidCaps changed")
	}
	st := NewHubState(filepath.Join(t.TempDir(), "parent"))
	for _, caps := range [][]string{{CapPackages}, {CapInventory, CapPackages}} {
		if _, _, err := st.CreateInvite("kid", RoleReadWrite, time.Hour, caps...); err == nil {
			t.Fatalf("an invite carried %v", caps)
		}
	}
	if !strings.Contains(ErrAgentNoPackages.Error(), "envmgr agent allow packages") {
		t.Fatalf("ErrAgentNoPackages: %v", ErrAgentNoPackages)
	}
	if PackagesPlanner != nil {
		t.Fatal("internal/remote sets its own planner: only commands/envmgr may")
	}
}

func TestPackagesValidateArgumentAllowList(t *testing.T) {
	allowed := map[string][]string{
		OpPackagesOptions: nil,
		OpPackagesRequest: {"requestId", "packageGroups", "packageNames", "requestedBy"},
		OpPackagesCancel:  {"requestId"},
	}
	typ := reflect.TypeOf(JobArgs{})
	for _, op := range packagesOpsAll {
		for i := 0; i < typ.NumField(); i++ {
			name := jsonName(typ.Field(i))
			err := Job{Op: op, Args: setOneArg(t, i)}.Validate()
			if slices.Contains(allowed[op], name) {
				if err != nil && strings.Contains(err.Error(), "takes no") {
					t.Fatalf("%s refused its own argument %s: %v", op, name, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), op+" takes no "+name) {
				t.Fatalf("%s with %s: %v, want a refusal", op, name, err)
			}
		}
	}
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "p" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		}
		return out
	}
	for _, j := range []Job{
		pkgJob(OpPackagesOptions),
		pkgJob(OpPackagesRequest),
		pkgJob(OpPackagesCancel),
		{Op: OpPackagesRequest, Args: JobArgs{RequestID: pkgTestRequestID, PackageNames: []string{"git", "ripgrep"}, RequestedBy: "token:ci-bot"}},
		{Op: OpPackagesRequest, Args: JobArgs{RequestID: pkgTestRequestID, PackageGroups: many(pkgrequest.MaxRequestGroups), RequestedBy: "admin"}},
		{Op: OpPackagesRequest, Args: JobArgs{RequestID: pkgTestRequestID, PackageNames: many(pkgrequest.MaxRequestNames), RequestedBy: "admin"}},
	} {
		if err := j.Validate(); err != nil {
			t.Fatalf("%+v: %v", j, err)
		}
	}
	req := func(mut func(*JobArgs)) Job {
		j := pkgJob(OpPackagesRequest)
		mut(&j.Args)
		return j
	}
	secret := "SECRET-Name"
	for name, c := range map[string]struct {
		job  Job
		want string
	}{
		"request without an id":   {req(func(a *JobArgs) { a.RequestID = "" }), "packages.request needs a request id"},
		"cancel without an id":    {Job{Op: OpPackagesCancel}, "packages.cancel needs a request id"},
		"upper-case id":           {req(func(a *JobArgs) { a.RequestID = strings.ToUpper(pkgTestRequestID) }), "invalid request id"},
		"short id":                {req(func(a *JobArgs) { a.RequestID = pkgTestRequestID[:31] }), "invalid request id"},
		"long id":                 {Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: pkgTestRequestID + "0"}}, "invalid request id"},
		"path as id":              {Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: "../../" + pkgTestRequestID[6:]}}, "invalid request id"},
		"plan id as id":           {Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: testPlanID}}, "invalid request id"},
		"no groups or names":      {req(func(a *JobArgs) { a.PackageGroups = nil }), "packageGroups or packageNames"},
		"groups and names":        {req(func(a *JobArgs) { a.PackageNames = []string{"git"} }), "not both"},
		"empty groups":            {req(func(a *JobArgs) { a.PackageGroups = []string{} }), "packageGroups takes 1 to 16"},
		"too many groups":         {req(func(a *JobArgs) { a.PackageGroups = many(pkgrequest.MaxRequestGroups + 1) }), "packageGroups takes 1 to 16"},
		"too many names":          {req(func(a *JobArgs) { a.PackageGroups, a.PackageNames = nil, many(pkgrequest.MaxRequestNames+1) }), "packageNames takes 1 to 32"},
		"invalid name":            {req(func(a *JobArgs) { a.PackageGroups, a.PackageNames = nil, []string{"git", secret} }), "packageNames[1] is not a valid name"},
		"path as a name":          {req(func(a *JobArgs) { a.PackageGroups = []string{"../etc"} }), "packageGroups[0] is not a valid name"},
		"command as a name":       {req(func(a *JobArgs) { a.PackageGroups, a.PackageNames = nil, []string{"git; rm -rf /"} }), "packageNames[0] is not a valid name"},
		"duplicate name":          {req(func(a *JobArgs) { a.PackageGroups, a.PackageNames = nil, []string{"git", "git"} }), "packageNames[1] repeats"},
		"no requestedBy":          {req(func(a *JobArgs) { a.RequestedBy = "" }), "packages.request needs requestedBy"},
		"someone else":            {req(func(a *JobArgs) { a.RequestedBy = "root" }), "invalid requestedBy"},
		"bad token name":          {req(func(a *JobArgs) { a.RequestedBy = "token:" + secret + " x" }), "invalid requestedBy"},
		"empty token name":        {req(func(a *JobArgs) { a.RequestedBy = "token:" }), "invalid requestedBy"},
		"escape in requestedBy":   {req(func(a *JobArgs) { a.RequestedBy = "token:\x1b[2J" }), "invalid requestedBy"},
		"requestedBy on cancel":   {Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: pkgTestRequestID, RequestedBy: "admin"}}, "packages.cancel takes no requestedBy"},
		"names on cancel":         {Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: pkgTestRequestID, PackageNames: []string{"git"}}}, "packages.cancel takes no packageNames"},
		"id on options":           {Job{Op: OpPackagesOptions, Args: JobArgs{RequestID: pkgTestRequestID}}, "packages.options takes no requestId"},
		"profile on request":      {req(func(a *JobArgs) { a.Profile = "dev" }), "packages.request takes no profile"},
		"dry run on request":      {req(func(a *JobArgs) { a.DryRun = true }), "packages.request takes no dryRun"},
		"plan id on cancel":       {Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: pkgTestRequestID, PlanID: testPlanID}}, "packages.cancel takes no planId"},
		"an install op":           {Job{Op: "packages.install"}, "unknown operation"},
		"an approve op":           {Job{Op: "packages.approve", Args: JobArgs{RequestID: pkgTestRequestID}}, "unknown operation"},
		"a run op":                {Job{Op: "packages.run"}, "unknown operation"},
		"inventory with an id":    {Job{Op: OpInventory, Args: JobArgs{RequestID: pkgTestRequestID}}, "inventory takes no arguments"},
		"inventory with names":    {Job{Op: OpInventory, Args: JobArgs{PackageNames: []string{"git"}}}, "inventory takes no arguments"},
		"unapply with requester":  {Job{Op: OpHostsUnapply, Args: JobArgs{RequestedBy: "admin"}}, "takes only a profile name and dryRun"},
		"apply-profile with grps": {Job{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "dev", PackageGroups: []string{"base"}}}, "takes only a profile name and dryRun"},
	} {
		err := c.job.Validate()
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "rm -rf") || strings.Contains(err.Error(), "../") || strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%s: the error echoes the value: %v", name, err)
		}
	}
}

// JobArgs has no field that could name a command, a manager, a package file,
// a catalog, a repository, a path or a URL: a parent asks for names only.
func TestJobArgsHasNoPackagesCommandField(t *testing.T) {
	forbidden := []string{"command", "commands", "cmd", "argv", "args", "exec", "shell", "script", "sudo", "env", "manager", "managers", "file", "files", "catalog", "repository", "repo", "bucket", "url", "path", "source", "origin", "version"}
	typ := reflect.TypeOf(JobArgs{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		for _, w := range slices.Concat(camelWords(f.Name), camelWords(jsonName(f))) {
			if slices.Contains(forbidden, w) {
				t.Fatalf("JobArgs field %s (%s) has the word %q", f.Name, jsonName(f), w)
			}
		}
	}
	// the four package fields are what C0 adds
	for _, name := range []string{"requestId", "packageGroups", "packageNames", "requestedBy"} {
		found := false
		for i := 0; i < typ.NumField(); i++ {
			found = found || jsonName(typ.Field(i)) == name
		}
		if !found {
			t.Fatalf("JobArgs lacks %s", name)
		}
	}
}

// camelWords splits a Go or JSON name into its lower-case words.
func camelWords(s string) []string {
	var words []string
	var cur []rune
	for _, r := range s {
		if unicode.IsUpper(r) && len(cur) > 0 && !unicode.IsUpper(cur[len(cur)-1]) {
			words = append(words, strings.ToLower(string(cur)))
			cur = nil
		}
		cur = append(cur, r)
	}
	if len(cur) > 0 {
		words = append(words, strings.ToLower(string(cur)))
	}
	return words
}

func TestPackagesPredicates(t *testing.T) {
	for _, c := range []struct {
		job                                    Job
		packages, dotfiles, mutates, twoPhases bool
	}{
		{pkgJob(OpPackagesOptions), true, false, false, true},
		{pkgJob(OpPackagesRequest), true, false, true, true},
		{pkgJob(OpPackagesCancel), true, false, false, true},
		{Job{Op: OpDotfilesStatus}, false, true, false, true},
		{Job{Op: OpDotfilesPull}, false, true, true, true},
		{Job{Op: OpList}, false, false, false, false},
		{Job{Op: OpSet}, false, false, true, false},
		{Job{Op: OpHostsAdd}, false, false, true, false},
		{Job{Op: OpInventory}, false, false, false, false},
	} {
		j := c.job
		if j.IsPackages() != c.packages || j.IsDotfiles() != c.dotfiles || j.Mutates() != c.mutates || j.twoPhaseRelay() != c.twoPhases || (c.packages && j.IsHosts()) {
			t.Fatalf("%s: IsPackages %v IsDotfiles %v Mutates %v twoPhaseRelay %v", j.Op, j.IsPackages(), j.IsDotfiles(), j.Mutates(), j.twoPhaseRelay())
		}
		// a packages job never counts as changing the child, request included:
		// its events come from the child's reports
		if c.packages && j.changesChild() {
			t.Fatalf("%s changesChild", j.Op)
		}
		if c.packages && resultChangedChild(j, Result{OK: true}) {
			t.Fatalf("%s resultChangedChild", j.Op)
		}
	}
}

// Until work package F-3 builds it, every valid packages job answers
// unknown_operation, as an older child does, whatever the target allows: the
// allowance is never asked and nothing is stored or planned.
func TestPackagesExecutorStub(t *testing.T) {
	asked := 0
	yes := func(string) (bool, error) { asked++; return true, nil }
	for _, tg := range []Target{
		{},
		{Role: RoleReadWrite, Allowance: yes, Packages: NewPackagesState(nil, &pkgrequest.Store{Dir: t.TempDir()}), BindingID: "0123456789abcdef"},
		{Role: RoleReadOnly, Allowance: yes},
		{Role: RoleReadWrite, Allowance: yes, Privileged: true},
	} {
		for _, op := range packagesOpsAll {
			res := ExecuteJobContext(context.Background(), tg, pkgJob(op))
			want := Result{Error: `unknown operation "` + op + `"`, Code: CodeUnknownOperation}
			if !reflect.DeepEqual(res, want) {
				t.Fatalf("%s: %+v", op, res)
			}
			// the hub turns it into the update hint
			if cleaned := cleanChildResult(res); cleaned.Code != CodeUnknownOperation || cleaned.OK {
				t.Fatalf("%s cleaned: %+v", op, cleaned)
			}
		}
	}
	if asked != 0 {
		t.Fatalf("the stub asked the allowance %d times", asked)
	}
	// validation still comes first: a malformed job gets its text and no code
	res := ExecuteJobContext(context.Background(), Target{Allowance: yes}, Job{Op: OpPackagesCancel, Args: JobArgs{RequestID: "nope"}})
	if res.OK || res.Error != "invalid request id" || res.Code != "" || res.Packages != nil {
		t.Fatalf("malformed cancel: %+v", res)
	}
}

// The agent's allowance checks the cap it is asked about: an allowance of
// dotfiles never passes packages, nor the other way round.
func TestAllowanceIsPerCap(t *testing.T) {
	h := newFakeHub(t)
	b := h.binding()
	dir := bound(t, b)
	a, _ := reconcileAgent(t, b, dir)
	check := func(wantDotfiles, wantPackages bool) {
		t.Helper()
		tg := a.target()
		for c, want := range map[string]bool{CapDotfiles: wantDotfiles, CapPackages: wantPackages, CapHosts: false, CapInventory: false, "": false} {
			if ok, err := tg.Allowance(c); ok != want || err != nil {
				t.Fatalf("Allowance(%q) = %v, %v; want %v", c, ok, err, want)
			}
		}
	}
	check(false, false)
	writeAllowance(t, dir, CapPackages, time.Now())
	check(false, true)
	writeAllowance(t, dir, CapDotfiles, time.Now())
	check(true, true)
	b2 := loadBound(t, dir)
	b2.dropAllowance(CapPackages, func(LocalAllowance) bool { return true })
	if err := SaveBinding(dir, b2); err != nil {
		t.Fatal(err)
	}
	check(true, false)
	// a dotfiles job is refused on a packages-only allowance (dotfiles_exec.go
	// asks for CapDotfiles)
	tg := Target{Role: RoleReadWrite, Allowance: func(c string) (bool, error) { return c == CapPackages, nil }}
	if res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesStatus}); res.Code != CodeNotGranted {
		t.Fatalf("dotfiles on a packages allowance: %+v", res)
	}
}

// The codes a packages job answers are pkgrequest's, string for string.
func TestPackagesCodesMatchPkgrequest(t *testing.T) {
	pairs := [][2]string{
		{CodeRequestOpen, pkgrequest.CodeRequestOpen},
		{CodeRateLimited, pkgrequest.CodeRateLimited},
		{CodePlannerBusy, pkgrequest.CodePlannerBusy},
		{CodeUnknownGroup, pkgrequest.CodeUnknownGroup},
		{CodeUnknownPackage, pkgrequest.CodeUnknownPackage},
		{CodeNoPackageFile, pkgrequest.CodeNoPackageFile},
		{CodeFileInvalid, pkgrequest.CodeFileInvalid},
		{CodeNeedsReview, pkgrequest.CodeNeedsReview},
		{CodePlanTooLarge, pkgrequest.CodePlanTooLarge},
		{CodeUnknownRequest, pkgrequest.CodeUnknownRequest},
		{CodeRequestFinal, pkgrequest.CodeRequestFinal},
		{CodeRunning, pkgrequest.CodeRunning},
		{CodePackagesUnavailable, pkgrequest.CodePackagesUnavailable},
		{CodeNotGranted, pkgrequest.CodeNotGranted},
		{CodeUnknownOperation, pkgrequest.CodeUnknownOperation},
		{CodeReadOnly, pkgrequest.CodeReadOnly},
		{CodePrivileged, pkgrequest.CodePrivileged},
	}
	if len(pairs) != len(pkgrequest.Codes) {
		t.Fatalf("%d remote codes for %d pkgrequest codes", len(pairs), len(pkgrequest.Codes))
	}
	for _, p := range pairs {
		if p[0] != p[1] || !slices.Contains(pkgrequest.Codes, p[0]) {
			t.Fatalf("remote code %q, pkgrequest %q", p[0], p[1])
		}
	}
}

// Each packages op has its own child deadline and run timeout, the hub
// waiting at least dotfilesMargin longer; every other job keeps RelayTimeout.
func TestPackagesTimings(t *testing.T) {
	want := map[string][2]time.Duration{
		OpPackagesOptions: {20 * time.Second, 30 * time.Second},
		OpPackagesRequest: {20 * time.Second, 30 * time.Second},
		OpPackagesCancel:  {10 * time.Second, 20 * time.Second},
	}
	if len(packagesTimings) != len(packagesOpsAll) {
		t.Fatalf("timings for %d ops", len(packagesTimings))
	}
	d := newDotfilesHub(t, dfOpts{relayTimeout: 7 * time.Second})
	for _, op := range packagesOpsAll {
		child, hub := packagesChildDeadline(op), packagesRunTimeout(op)
		if child != want[op][0] || hub != want[op][1] || hub < child+dotfilesMargin {
			t.Fatalf("%s: child %v hub %v", op, child, hub)
		}
		if got := d.h.relayTimeoutFor(pkgJob(op)); got != hub {
			t.Fatalf("%s: relayTimeoutFor %v", op, got)
		}
	}
	if packagesChildDeadline(OpList) != 0 || packagesRunTimeout(OpDotfilesPull) != 0 {
		t.Fatal("a timing for an op that is not a packages op")
	}
	if got := d.h.relayTimeoutFor(Job{Op: OpList}); got != 7*time.Second {
		t.Fatalf("list: %v", got)
	}
	if got := d.h.relayTimeoutFor(Job{Op: OpDotfilesPull}); got != dotfilesRunTimeout(OpDotfilesPull) {
		t.Fatalf("pull: %v", got)
	}
}

// --- the hub side --------------------------------------------------------------

// A packages job waits at most dotfilesQueueWait in the queue and then its
// run timeout from delivery; it never becomes the machine's job in hand, its
// answer keeps the Packages block, and neither a success nor a refusal fires
// an event or reaches the log with the child's text.
func TestPackagesTwoPhaseRelay(t *testing.T) {
	for _, op := range packagesOpsAll {
		d := newPkgHub(t, dfOpts{}) // F-4: the hub checks the packages mirror
		ch, queue, qi := d.pkgQueued(t, context.Background(), pkgJob(op))
		if armed := d.armedSince(qi + 1); len(armed) != 0 {
			t.Fatalf("%s: timers armed before delivery: %v", op, armed)
		}
		if d.inHand() != "" {
			t.Fatalf("%s became the job in hand", op)
		}
		pj := d.take(t)
		run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(op))
		waitFor(t, func() bool { return d.stopped(queue) })
		ans := pkgOKAnswer(pj.job) // F-4: the hub checks the answer against its op
		if code := d.answer(pj.job.ID, ans); code != http.StatusNoContent {
			t.Fatalf("%s answer: %d", op, code)
		}
		r := got(t, ch)
		if r.err != nil || !r.res.OK || r.res.Packages == nil || !reflect.DeepEqual(r.res.Packages, ans.Packages) {
			t.Fatalf("%s: %+v %v", op, r.res, r.err)
		}
		if !d.stopped(run) || d.pendingJobs() != 0 || d.inHand() != "" {
			t.Fatalf("%s: the job is not over", op)
		}

		// a refusal with child text: passed on as the child's code (one every
		// packages op may answer), with the fixed text, no event
		ch, _, _ = d.pkgQueued(t, context.Background(), pkgJob(op))
		pj = d.take(t)
		if code := d.answer(pj.job.ID, Result{Error: dfSentinel, Code: CodePackagesUnavailable}); code != http.StatusNoContent {
			t.Fatalf("%s refusal: %d", op, code)
		}
		if r := got(t, ch); r.err != nil || r.res.OK || r.res.Code != CodePackagesUnavailable || r.res.Error != pkgrequest.ErrorText(CodePackagesUnavailable) {
			t.Fatalf("%s refusal: %+v %v", op, r.res, r.err)
		}
		wantEvents(t, d.n, "kid", "machine.online")
		if strings.Contains(d.logs.String(), dfSentinel) {
			t.Fatalf("%s: the hub logged the child's text:\n%s", op, d.logs.String())
		}
	}
}

// A packages job no poll took within the queue wait is withdrawn:
// ErrNotDelivered, the later poll never hands it over, no run timeout was
// armed and nothing is reported.
func TestPackagesNotDelivered(t *testing.T) {
	for _, op := range packagesOpsAll {
		d := newPkgHub(t, dfOpts{})
		ch, queue, qi := d.pkgQueued(t, context.Background(), pkgJob(op))
		d.ft.fire(queue)
		if r := got(t, ch); !errors.Is(r.err, ErrNotDelivered) || r.res.OK {
			t.Fatalf("%s: %+v %v", op, r.res, r.err)
		}
		pj := <-d.conn(t).queue
		if d.h.stillPending(pj) || d.h.markDelivered(pj) {
			t.Fatalf("%s: a withdrawn job was handed to the child", op)
		}
		if armed := d.armedSince(qi); len(armed) != 0 {
			t.Fatalf("%s: timers armed: %v", op, armed)
		}
		if d.pendingJobs() != 0 {
			t.Fatalf("%s: still pending", op)
		}
		wantEvents(t, d.n, "kid", "machine.online")
	}
}

// A delivered packages job without an answer ends with ErrRelayTimeout after
// its run timeout. It reports nothing, packages.request included: no
// operation.failed and no "no answer" line; a late answer is refused (404)
// and fires nothing.
func TestPackagesRunTimeoutReportsNothing(t *testing.T) {
	for _, op := range packagesOpsAll {
		d := newPkgHub(t, dfOpts{})
		ch, _, qi := d.pkgQueued(t, context.Background(), pkgJob(op))
		pj := d.take(t)
		run, _ := d.waitTimer(t, qi+1, packagesRunTimeout(op))
		stillWaiting(t, ch)
		d.ft.fire(run)
		if r := got(t, ch); !errors.Is(r.err, ErrRelayTimeout) {
			t.Fatalf("%s: %v", op, r.err)
		}
		if d.pendingJobs() != 0 {
			t.Fatalf("%s: the timed-out job is still pending", op)
		}
		if code := d.answer(pj.job.ID, Result{OK: true}); code != http.StatusNotFound {
			t.Fatalf("%s: a late answer got %d", op, code)
		}
		wantEvents(t, d.n, "kid", "machine.online")
		if strings.Contains(d.logs.String(), errNoAnswer) {
			t.Fatalf("%s: logged %q:\n%s", op, errNoAnswer, d.logs.String())
		}
	}
}

// emitResultLocked fires nothing for a packages answer, whatever it says.
func TestPackagesAnswersFireNoEvent(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	for _, op := range packagesOpsAll {
		for _, res := range []Result{
			{OK: true},
			{Error: "boom", Code: CodeRequestOpen},
			{Error: dfSentinel},
			{OK: true, Packages: &pkgrequest.Answer{RequestID: pkgTestRequestID, State: pkgrequest.StateCancelled}},
		} {
			d.h.mu.Lock()
			d.h.emitResultLocked("kid", pkgJob(op), res)
			d.h.mu.Unlock()
		}
	}
	if evs := d.n.all(); len(evs) != 0 {
		t.Fatalf("packages answers fired %+v", evs)
	}
}

// A packages job never holds the machine: other relays are admitted while
// one is queued or delivered. A dotfiles job in hand makes every packages
// relay busy at once.
func TestPackagesRelayAndTheJobInHand(t *testing.T) {
	d := newPkgHub(t, dfOpts{mirror: true})
	ch, _, _ := d.pkgQueued(t, context.Background(), pkgJob(OpPackagesRequest))
	d.admitted(t)
	pkgPJ := d.take(t)
	if d.inHand() != "" {
		t.Fatal("a packages job is in hand")
	}
	// the list relay admitted above is still queued: drain it
	<-d.conn(t).queue
	if code := d.answer(pkgPJ.job.ID, pkgOKAnswer(pkgPJ.job)); code != http.StatusNoContent {
		t.Fatalf("answer: %d", code)
	}
	if r := got(t, ch); r.err != nil {
		t.Fatalf("request: %v", r.err)
	}

	dch, _, _ := d.queued(t, context.Background(), dfJob(OpDotfilesStatus))
	for _, op := range packagesOpsAll {
		d.pkgBusyNow(t, pkgJob(op))
	}
	dpj := d.take(t)
	for _, op := range packagesOpsAll {
		d.pkgBusyNow(t, pkgJob(op))
	}
	if code := d.answer(dpj.job.ID, goodAnswer(OpDotfilesStatus)); code != http.StatusNoContent {
		t.Fatalf("dotfiles answer: %d", code)
	}
	if r := got(t, dch); r.err != nil || !r.res.OK {
		t.Fatalf("status: %+v %v", r.res, r.err)
	}
}

// The Packages block of an answer survives only on the answer to a packages
// job; on any other answer the hub drops it.
func TestPackagesBlockOnlyOnPackagesAnswers(t *testing.T) {
	d := newPkgHub(t, dfOpts{mirror: true})
	block := &pkgrequest.Answer{RequestID: pkgTestRequestID, State: pkgrequest.StateRunning, Name: "git"}

	ch := d.relay(context.Background(), Job{Op: OpList})
	pj := d.take(t)
	if code := d.answer(pj.job.ID, Result{OK: true, Packages: block}); code != http.StatusNoContent {
		t.Fatalf("list answer: %d", code)
	}
	if r := got(t, ch); r.err != nil || !r.res.OK || r.res.Packages != nil {
		t.Fatalf("list: %+v %v", r.res, r.err)
	}

	ans := goodAnswer(OpDotfilesStatus)
	ans.Packages = block
	if r := d.roundTrip(t, dfJob(OpDotfilesStatus), ans); r.err != nil || !r.res.OK || r.res.Packages != nil || r.res.Dotfiles == nil {
		t.Fatalf("dotfiles status: %+v %v", r.res, r.err)
	}

	if r := d.roundTrip(t, pkgJob(OpPackagesOptions), pkgOKAnswer(pkgJob(OpPackagesOptions))); r.err != nil || r.res.Packages == nil || r.res.Dotfiles != nil {
		t.Fatalf("packages options: %+v %v", r.res, r.err)
	}
}

// The hub's mirror takes the packages allowance like the dotfiles one, each
// on its own: /v1/agent/caps and SetLocalCap accept packages, and allowing or
// taking back one never changes the other.
func TestPackagesCapMirror(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	ip := "192.0.2.40"
	steps := []struct {
		body               string
		dotfiles, packages bool
	}{
		{`{"cap":"packages","allowed":true}`, false, true},
		{`{"cap":"dotfiles","allowed":true}`, true, true},
		{`{"cap":"packages","allowed":false}`, true, false},
		{`{"cap":"packages","allowed":true}`, true, true},
		{`{"cap":"dotfiles","allowed":false}`, false, true},
	}
	for i, s := range steps {
		// One machine's budget covers both capabilities (capsChangeBurst):
		// a new token per step keeps this test about the mirror.
		d.clock.add(capsChangeEvery)
		if code := d.caps(d.cred, ip, s.body); code != http.StatusNoContent {
			t.Fatalf("step %d: HTTP %d", i, code)
		}
		caps := d.agentCaps(t)
		if HasCap(caps, CapDotfiles) != s.dotfiles || HasCap(caps, CapPackages) != s.packages || !HasCap(caps, CapInventory) {
			t.Fatalf("step %d: caps %v", i, caps)
		}
	}
	if err := d.st.SetLocalCap(d.rec, CapPackages, false); err != nil {
		t.Fatal(err)
	}
	if caps := d.agentCaps(t); HasCap(caps, CapPackages) {
		t.Fatalf("SetLocalCap false kept it: %v", caps)
	}
	if code := d.caps(d.cred, ip, `{"cap":"PACKAGES","allowed":true}`); code != http.StatusBadRequest {
		t.Fatalf("upper case: %d", code)
	}
	if got := d.n.all(); len(got) != 0 {
		t.Fatalf("the caps route fired events: %+v", got)
	}
}
