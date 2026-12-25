package remote

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// Phase E contracts (C0): the op allow-list and argument rules, the role and
// change predicates, the wire lists and limits, the timings, and the stubs
// that refuse until their work package builds them.

var testPlanID = strings.Repeat("0123456789abcdef", 4)

var dotfilesOpsAll = []string{OpDotfilesStatus, OpDotfilesPlan, OpDotfilesPull, OpDotfilesLink, OpDotfilesUnlink}

// setOneArg returns JobArgs with only field i set to a non-zero value.
func setOneArg(t *testing.T, i int) JobArgs {
	t.Helper()
	var a JobArgs
	f := reflect.ValueOf(&a).Elem().Field(i)
	switch f.Kind() {
	case reflect.String:
		f.SetString("x")
	case reflect.Bool:
		f.SetBool(true)
	case reflect.Pointer:
		f.Set(reflect.New(f.Type().Elem()))
	case reflect.Map:
		f.Set(reflect.MakeMap(f.Type()))
	case reflect.Slice:
		f.Set(reflect.MakeSlice(f.Type(), 0, 0))
	default:
		t.Fatalf("JobArgs field %s has kind %s: teach argNames and this test about it", reflect.TypeOf(a).Field(i).Name, f.Kind())
	}
	return a
}

func jsonName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return name
}

// argNames names every JobArgs field by its JSON name, so onlyArgs can never
// let a future field through unnoticed.
func TestJobArgsArgNamesCoverEveryField(t *testing.T) {
	typ := reflect.TypeOf(JobArgs{})
	if got := (JobArgs{}).argNames(); len(got) != 0 {
		t.Fatalf("empty args name %v", got)
	}
	for i := 0; i < typ.NumField(); i++ {
		a := setOneArg(t, i)
		want := jsonName(typ.Field(i))
		if got := a.argNames(); len(got) != 1 || got[0] != want {
			t.Fatalf("field %s set: argNames %v, want [%s]", typ.Field(i).Name, got, want)
		}
	}
}

// jobArgsField is one field of JobArgs or of a struct nested in it, with its
// dotted path of JSON names ("config.server").
type jobArgsField struct {
	path  string
	field reflect.StructField
}

// jobArgsFields walks JobArgs and every struct it nests, through pointers,
// slices and arrays, so a field cannot pass a guard test by being nested.
func jobArgsFields() []jobArgsField {
	var out []jobArgsField
	var walk func(typ reflect.Type, prefix string)
	walk = func(typ reflect.Type, prefix string) {
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			path := prefix + jsonName(f)
			out = append(out, jobArgsField{path: path, field: f})
			inner := f.Type
			for inner.Kind() == reflect.Pointer || inner.Kind() == reflect.Slice || inner.Kind() == reflect.Array {
				inner = inner.Elem()
			}
			if inner.Kind() == reflect.Struct {
				walk(inner, path+".")
			}
		}
	}
	walk(reflect.TypeOf(JobArgs{}), "")
	return out
}

// No path from the network (E5, group 1): JobArgs has no field, nested ones
// included, that could name a path, a URL, a server, a repository, a source
// or a branch. Exactly one path is allowed: config.server, the target of
// config.attach, which is the master plan's one URL exception (admin panel
// phase G, section 4.7: inert until the person acts, the strict grammar of
// configsrc.ValidAttachServer, refused by every other op).
func TestJobArgsHasNoPathField(t *testing.T) {
	allowed := map[string]bool{"config.server": true}
	seen := map[string]bool{}
	for _, jf := range jobArgsFields() {
		seen[jf.path] = true
		if allowed[jf.path] {
			continue
		}
		f := jf.field
		for _, name := range []string{strings.ToLower(f.Name), strings.ToLower(jsonName(f))} {
			for _, bad := range []string{"path", "dir", "url", "repo", "source", "branch", "server"} {
				if strings.Contains(name, bad) {
					t.Fatalf("JobArgs field %s (%s) contains %q", f.Name, jf.path, bad)
				}
			}
		}
	}
	for p := range allowed {
		if !seen[p] {
			t.Fatalf("allow-listed path %s is not a JobArgs field any more; drop it from the list", p)
		}
	}
}

func TestDotfilesValidateArgumentAllowList(t *testing.T) {
	allowed := map[string][]string{
		OpDotfilesStatus: nil,
		OpDotfilesPull:   nil,
		OpDotfilesPlan:   {"copy"},
		OpDotfilesLink:   {"planId", "copy"},
		OpDotfilesUnlink: {"dryRun"},
	}
	typ := reflect.TypeOf(JobArgs{})
	for _, op := range dotfilesOpsAll {
		for i := 0; i < typ.NumField(); i++ {
			name := jsonName(typ.Field(i))
			a := setOneArg(t, i)
			if op == OpDotfilesLink {
				a.PlanID = testPlanID
			}
			err := Job{Op: op, Args: a}.Validate()
			if slices.Contains(allowed[op], name) {
				if err != nil {
					t.Fatalf("%s with %s: %v", op, name, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), op+" takes no "+name) {
				t.Fatalf("%s with %s: %v, want a refusal", op, name, err)
			}
		}
	}
	for _, j := range []Job{
		{Op: OpDotfilesStatus},
		{Op: OpDotfilesPull},
		{Op: OpDotfilesPlan},
		{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}},
		{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}},
		{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID, Copy: true}},
		{Op: OpDotfilesUnlink},
		{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}},
	} {
		if err := j.Validate(); err != nil {
			t.Fatalf("%+v: %v", j, err)
		}
	}
	if err := (Job{Op: OpDotfilesLink}).Validate(); err == nil || !strings.Contains(err.Error(), "needs a plan id") {
		t.Fatalf("link without a plan id: %v", err)
	}
	for _, bad := range []string{strings.ToUpper(testPlanID), testPlanID[:63], testPlanID + "0", "../" + testPlanID[3:]} {
		if err := (Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: bad}}).Validate(); err == nil || err.Error() != "invalid plan id" {
			t.Fatalf("plan id %q: %v", bad, err)
		}
	}
	if err := (Job{Op: "dotfiles.clone"}).Validate(); err == nil || !strings.Contains(err.Error(), "unknown operation") {
		t.Fatalf("dotfiles.clone: %v", err)
	}
	// The new arguments are refused by the ops that already refused extras.
	for _, j := range []Job{
		{Op: OpInventory, Args: JobArgs{PlanID: testPlanID}},
		{Op: OpInventory, Args: JobArgs{Copy: true}},
		{Op: OpHostsUnapply, Args: JobArgs{Copy: true}},
		{Op: OpHostsApplyProfile, Args: JobArgs{Profile: "dev", PlanID: testPlanID}},
	} {
		if err := j.Validate(); err == nil {
			t.Fatalf("%+v accepted", j)
		}
	}
}

func TestDotfilesRoleAndChangePredicates(t *testing.T) {
	cases := []struct {
		job              Job
		dotfiles, mutate bool
		changes          bool
	}{
		{Job{Op: OpDotfilesStatus}, true, false, false},
		{Job{Op: OpDotfilesPlan, Args: JobArgs{Copy: true}}, true, true, false},
		{Job{Op: OpDotfilesPull}, true, true, true},
		{Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}}, true, true, true},
		{Job{Op: OpDotfilesUnlink}, true, true, true},
		{Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, true, true, false},
		// existing ops keep their meaning
		{Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "A", Value: ptr("1")}}, false, true, true},
		{Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "A", Value: ptr("1"), DryRun: true}}, false, true, true},
		{Job{Op: OpHostsAdd, Args: JobArgs{DryRun: true}}, false, true, false},
		{Job{Op: OpHostsAdd}, false, true, true},
		{Job{Op: OpHostsList}, false, false, false},
		{Job{Op: OpInventory}, false, false, false},
		{Job{Op: OpReveal}, false, false, false},
	}
	for _, c := range cases {
		if got := c.job.IsDotfiles(); got != c.dotfiles {
			t.Fatalf("%s IsDotfiles %v", c.job.Op, got)
		}
		if got := c.job.Mutates(); got != c.mutate {
			t.Fatalf("%s (dryRun %v) Mutates %v", c.job.Op, c.job.Args.DryRun, got)
		}
		if got := c.job.changesChild(); got != c.changes {
			t.Fatalf("%s (dryRun %v) changesChild %v", c.job.Op, c.job.Args.DryRun, got)
		}
	}
}

func TestDotfilesCapIsLocalOnly(t *testing.T) {
	if ValidCaps([]string{CapDotfiles}) {
		t.Fatal("ValidCaps accepts dotfiles: a hub could hand it out")
	}
	if !IsLocalCap(CapDotfiles) || IsLocalCap(CapHosts) || IsLocalCap(CapInventory) || IsLocalCap("") {
		t.Fatal("IsLocalCap")
	}
	for _, c := range LocalCaps {
		if ValidCaps([]string{c}) {
			t.Fatalf("local cap %q is an invite cap too", c)
		}
	}
}

// The child's read-only refusal carries CodeReadOnly; its text is unchanged.
func TestReadOnlyRefusalCarriesCode(t *testing.T) {
	store := &profile.Store{Dir: t.TempDir()}
	for _, j := range []Job{
		{Op: OpSet, Args: JobArgs{Profile: "dev", Var: "A", Value: ptr("2")}},
		{Op: OpDelete, Args: JobArgs{Profile: "dev"}},
	} {
		res := Execute(store, RoleReadOnly, j)
		if res.OK || res.Code != CodeReadOnly || res.Error != "this child is read-only for its parent" {
			t.Fatalf("%s: %+v", j.Op, res)
		}
	}
	hosts := ExecuteJob(Target{Role: RoleReadOnly, Caps: []string{CapHosts}, HostsFile: "unused"}, Job{Op: OpHostsAdd, Args: JobArgs{IP: "10.0.0.1", Hostnames: []string{"a.local"}}})
	if hosts.Code != CodeReadOnly {
		t.Fatalf("hosts: %+v", hosts)
	}
}

// The executor validates a dotfiles job before it looks at anything else: a
// malformed job is refused with the validation text and no code, whatever the
// target allows. (C0 pinned the stub here, which answered every valid job
// unknown_operation; E-2 replaced the stub, and dotfiles_exec_test.go covers
// the real executor's refusal order and codes.)
func TestDotfilesExecutorValidatesFirst(t *testing.T) {
	calls := 0
	allow := func(string) (bool, error) { calls++; return true, nil }
	for _, tg := range []Target{
		{Role: RoleReadWrite, Allowance: allow},
		{Role: RoleReadOnly},
		{Role: RoleReadWrite, Privileged: true},
	} {
		res := ExecuteJobContext(context.Background(), tg, Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: "nope"}})
		if res.OK || res.Error != "invalid plan id" || res.Code != "" || res.Dotfiles != nil {
			t.Fatalf("bad plan id on %+v: %+v", tg, res)
		}
	}
	if calls != 0 {
		t.Fatalf("a malformed job consulted the allowance %d times", calls)
	}
}

// The hub refuses a dotfiles job when its mirror of the child's allowance is
// absent, before anything is queued; no invite can carry the cap.
func TestHubRefusesDotfilesWithoutMirror(t *testing.T) {
	n := &captureNotifier{}
	e := startHub(t, func(cfg *HubConfig) { cfg.Notifier = n })
	joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	for _, op := range dotfilesOpsAll {
		j := Job{Op: op}
		if op == OpDotfilesLink {
			j.Args.PlanID = testPlanID
		}
		if _, err := e.rh.Hub.Relay(context.Background(), "kid", j); !errors.Is(err, ErrAgentNoDotfiles) {
			t.Fatalf("%s: %v, want ErrAgentNoDotfiles", op, err)
		}
	}
	if _, _, err := CreateJoinCode(e.st, e.rh.Identity.Fingerprint, e.rh.PublicAddr, "other", RoleReadWrite, time.Minute, CapDotfiles); err == nil {
		t.Fatal("an invite carried the dotfiles cap")
	}
	e.rh.Hub.mu.Lock()
	pending := len(e.rh.Hub.jobs)
	e.rh.Hub.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d jobs queued", pending)
	}
	if got := n.all(); len(got) != 0 {
		t.Fatalf("refusals fired events: %+v", got)
	}
}

// A dotfiles block on the answer to any other job is dropped: the hub passes
// on exactly what it accepted before phase E.
func TestHubDropsDotfilesBlockOnOtherAnswers(t *testing.T) {
	e := startHub(t, func(cfg *HubConfig) { cfg.OfflineAfter = 5 * time.Second })
	c := joinChild(t, e.invite(t, "kid", RoleReadWrite), "")
	taken, stop := muteChild(t, e, c)
	defer stop()
	type relayed struct {
		res Result
		err error
	}
	done := make(chan relayed, 1)
	go func() {
		res, err := e.rh.Hub.Relay(context.Background(), "kid", Job{Op: OpList})
		done <- relayed{res, err}
	}()
	job := <-taken
	cl, err := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	answer := Result{OK: true, Profiles: []string{"dev"}, Dotfiles: &DotfilesResult{Registered: true, Entries: []DotfilesEntry{{Dest: "/etc/x", Op: "linked"}}}}
	if _, err := doJSON(context.Background(), cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/result/"+job.ID, c.binding.Credential, answer, nil); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || !got.res.OK || got.res.Dotfiles != nil || len(got.res.Profiles) != 1 {
		t.Fatalf("relay: %+v %v", got.res, got.err)
	}
}

// Every dotfiles op has a timing, and the hub waits at least dotfilesMargin
// longer than the child can take; other ops keep RelayTimeout.
func TestDotfilesTimings(t *testing.T) {
	h := &Hub{cfg: HubConfig{RelayTimeout: 7 * time.Second}}
	for _, op := range dotfilesOpsAll {
		tm, ok := dotfilesTimings[op]
		if !ok || tm.child <= 0 || tm.hub <= 0 {
			t.Fatalf("%s: timing %+v", op, tm)
		}
		if tm.hub < tm.child+tm.slack+dotfilesMargin {
			t.Fatalf("%s: hub %v < child %v + slack %v + margin", op, tm.hub, tm.child, tm.slack)
		}
		if dotfilesChildDeadline(op) != tm.child || h.relayTimeoutFor(Job{Op: op}) != tm.hub {
			t.Fatalf("%s: accessors disagree with the table", op)
		}
	}
	if len(dotfilesTimings) != len(dotfilesOpsAll) {
		t.Fatalf("timings for %d ops, want %d", len(dotfilesTimings), len(dotfilesOpsAll))
	}
	// The allowance check before the child's deadline starts (allowanceSettled:
	// the allow lock's wait and two reads of parent.json) leaves the hub's
	// margin at least 5 s for the network and the answer's post.
	if left := dotfilesMargin - allowSettleWait - 2*stateReadTries*stateReadPause; left < 5*time.Second {
		t.Fatalf("margin left after the allowance check: %v", left)
	}
	if h.relayTimeoutFor(Job{Op: OpSet}) != 7*time.Second || dotfilesChildDeadline(OpSet) != 0 || dotfilesRunTimeout(OpList) != 0 {
		t.Fatal("a non-dotfiles op got a dotfiles timing")
	}
	if dotfilesQueueWait != 30*time.Second {
		t.Fatalf("dotfilesQueueWait %v", dotfilesQueueWait)
	}
}

func TestDotfilesListsAreClosedAndConsistent(t *testing.T) {
	for name, list := range map[string][]string{
		"states": dotfilesStates, "ops": dotfilesOps, "change ops": dotfilesChangeOps,
		"reasons": dotfilesReasons, "codes": dotfilesCodes,
	} {
		seen := map[string]bool{}
		for _, v := range list {
			if v == "" || seen[v] {
				t.Fatalf("%s: empty or duplicate %q", name, v)
			}
			seen[v] = true
		}
	}
	for _, op := range dotfilesChangeOps {
		if !isDotfilesOp(op) {
			t.Fatalf("change op %q is not an op", op)
		}
		if strings.Contains(op, "would-") {
			t.Fatalf("dry-run op %q counts as a change", op)
		}
	}
	for _, code := range dotfilesCodes {
		if len(code) > maxResultCodeBytes || cleanText(code, maxResultCodeBytes) != code {
			t.Fatalf("code %q would not survive cleanChildResult", code)
		}
	}
	if isDotfilesCode(CodeInvalidAnswer) || isDotfilesCode("") {
		t.Fatal("a child may not answer invalid_answer or an empty code from the list")
	}
	if !isDotfilesMode(DotfilesModeLink) || !isDotfilesMode(DotfilesModeCopy) || isDotfilesMode("") ||
		dotfilesModeOf(true) != DotfilesModeCopy || dotfilesModeOf(false) != DotfilesModeLink {
		t.Fatal("modes")
	}
	if !isDotfilesState(string(dotfiles.StateInterrupted)) || isDotfilesState("stopped") || !isDotfilesReason(dotfiles.ReasonCopyKept) || isDotfilesReason("") {
		t.Fatal("membership")
	}
}

func TestDotfilesChanged(t *testing.T) {
	entries := func(ops ...string) []DotfilesEntry {
		var e []DotfilesEntry
		for _, op := range ops {
			e = append(e, DotfilesEntry{Op: op})
		}
		return e
	}
	link := Job{Op: OpDotfilesLink, Args: JobArgs{PlanID: testPlanID}}
	cases := []struct {
		name string
		job  Job
		res  Result
		want bool
	}{
		{"nil answer", link, Result{OK: true}, false},
		{"link changed", link, Result{OK: true, Dotfiles: &DotfilesResult{Entries: entries("ok", "linked")}}, true},
		{"link nothing to do", link, Result{OK: true, Dotfiles: &DotfilesResult{Entries: entries("ok", "skipped", "failed")}}, false},
		{"link stopped part-way", link, Result{Code: CodeStopped, Dotfiles: &DotfilesResult{Entries: entries("copied")}}, true},
		{"link plan changed", link, Result{Code: CodePlanChanged, Dotfiles: &DotfilesResult{Entries: entries("would-linked")}}, false},
		{"link refused with change ops", link, Result{Code: CodeLocked, Dotfiles: &DotfilesResult{Entries: entries("linked")}}, false},
		{"plan never", Job{Op: OpDotfilesPlan}, Result{OK: true, Dotfiles: &DotfilesResult{Entries: entries("linked")}}, false},
		{"status never", Job{Op: OpDotfilesStatus}, Result{OK: true, Dotfiles: &DotfilesResult{Pulled: &DotfilesPulled{From: "a", To: "b"}}}, false},
		{"unlink dry run", Job{Op: OpDotfilesUnlink, Args: JobArgs{DryRun: true}}, Result{OK: true, Dotfiles: &DotfilesResult{Entries: entries("unlinked")}}, false},
		{"unlink real", Job{Op: OpDotfilesUnlink}, Result{OK: true, Dotfiles: &DotfilesResult{Entries: entries("kept", "gone+restored")}}, true},
		{"unlink kept only", Job{Op: OpDotfilesUnlink}, Result{OK: true, Dotfiles: &DotfilesResult{Entries: entries("kept")}}, false},
		{"pull moved", Job{Op: OpDotfilesPull}, Result{OK: true, Dotfiles: &DotfilesResult{Pulled: &DotfilesPulled{From: "3f2a9c1d0e4b", To: "9b1c0d2e3f4a"}}}, true},
		{"pull up to date", Job{Op: OpDotfilesPull}, Result{OK: true, Dotfiles: &DotfilesResult{Pulled: &DotfilesPulled{From: "3f2a9c1d0e4b", To: "3f2a9c1d0e4b"}}}, false},
		{"pull ran, state unread", Job{Op: OpDotfilesPull}, Result{Code: CodeStopped, Dotfiles: &DotfilesResult{Registered: true}}, true},
		{"pull stopped before git", Job{Op: OpDotfilesPull}, Result{Code: CodeStopped}, false},
		{"pull stopped, up to date", Job{Op: OpDotfilesPull}, Result{Code: CodeStopped, Dotfiles: &DotfilesResult{Registered: true, Pulled: &DotfilesPulled{From: "3f2a9c1d0e4b", To: "3f2a9c1d0e4b"}}}, false},
		{"pull failed with a block", Job{Op: OpDotfilesPull}, Result{Code: CodeGitFailed, Dotfiles: &DotfilesResult{Registered: true}}, false},
		// other jobs keep the D rule
		{"set ok", Job{Op: OpSet}, Result{OK: true}, true},
		{"set refused", Job{Op: OpSet}, Result{Code: CodeReadOnly}, false},
		{"hosts dry run", Job{Op: OpHostsAdd, Args: JobArgs{DryRun: true}}, Result{OK: true}, false},
		{"inventory", Job{Op: OpInventory}, Result{OK: true}, false},
	}
	for _, c := range cases {
		if got := resultChangedChild(c.job, c.res); got != c.want {
			t.Fatalf("%s: resultChangedChild %v, want %v", c.name, got, c.want)
		}
	}
	var nilRes *DotfilesResult
	if nilRes.Changed() {
		t.Fatal("nil result changed")
	}
}

func TestDotfilesCheckLimits(t *testing.T) {
	var nilRes *DotfilesResult
	if err := nilRes.CheckLimits(); err != nil {
		t.Fatal(err)
	}
	full := &DotfilesResult{Entries: make([]DotfilesEntry, dotfilesMaxEntries)}
	if err := full.CheckLimits(); err != nil {
		t.Fatalf("500 entries: %v", err)
	}
	full.Entries = append(full.Entries, DotfilesEntry{})
	if err := full.CheckLimits(); !errors.Is(err, ErrDotfilesTooLarge) {
		t.Fatalf("501 entries: %v", err)
	}
	long := strings.Repeat("x", dotfilesMaxStringBytes)
	if err := (&DotfilesResult{Entries: []DotfilesEntry{{Dest: long}}}).CheckLimits(); err != nil {
		t.Fatalf("1024-byte field: %v", err)
	}
	for _, r := range []*DotfilesResult{
		{Entries: []DotfilesEntry{{Dest: long + "x"}}},
		{Entries: []DotfilesEntry{{Reason: long + "x"}}},
		{Repo: &DotfilesRepo{Upstream: long + "x"}},
		{Pulled: &DotfilesPulled{To: long + "x"}},
		{PlanID: long + "x"},
	} {
		if err := r.CheckLimits(); !errors.Is(err, ErrDotfilesTooLarge) {
			t.Fatalf("1025-byte field %+v: %v", r, err)
		}
	}
	// Within the count and field limits, over 512 KiB as JSON.
	field := strings.Repeat("y", 200)
	big := &DotfilesResult{}
	for i := 0; i < dotfilesMaxEntries; i++ {
		big.Entries = append(big.Entries, DotfilesEntry{Src: field, Dest: field, Target: field, Name: field, Backup: field, State: field})
	}
	if err := big.CheckLimits(); !errors.Is(err, ErrDotfilesTooLarge) || !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("over 512 KiB: %v", err)
	}
}

// CheckLimits sees every string field of the answer, its repo, pulled and
// entries included, so a field added later is capped too.
func TestDotfilesCheckLimitsCoversEveryStringField(t *testing.T) {
	long := strings.Repeat("z", dotfilesMaxStringBytes+1)
	build := func() *DotfilesResult {
		return &DotfilesResult{Repo: &DotfilesRepo{}, Pulled: &DotfilesPulled{}, Entries: []DotfilesEntry{{}}}
	}
	targets := func(r *DotfilesResult) []reflect.Value {
		return []reflect.Value{
			reflect.ValueOf(r).Elem(), reflect.ValueOf(r.Repo).Elem(),
			reflect.ValueOf(r.Pulled).Elem(), reflect.ValueOf(&r.Entries[0]).Elem(),
		}
	}
	checked := 0
	for ti := range targets(build()) {
		n := targets(build())[ti].NumField()
		for fi := 0; fi < n; fi++ {
			r := build()
			f := targets(r)[ti].Field(fi)
			if f.Kind() != reflect.String {
				continue
			}
			f.SetString(long)
			if err := r.CheckLimits(); !errors.Is(err, ErrDotfilesTooLarge) {
				t.Fatalf("%s.%s over the field limit: %v", targets(r)[ti].Type().Name(), targets(r)[ti].Type().Field(fi).Name, err)
			}
			checked++
		}
	}
	if checked < 15 {
		t.Fatalf("only %d string fields checked", checked)
	}
}

func TestDotfilesEntryInPlace(t *testing.T) {
	for state, want := range map[dotfiles.State]bool{
		dotfiles.StateOK: true, dotfiles.StateCopied: true, dotfiles.StateSkipped: true,
		dotfiles.StateMissing: false, dotfiles.StateConflict: false, dotfiles.StateRefused: false, dotfiles.StateInterrupted: false,
	} {
		if got := (DotfilesEntry{State: string(state)}).InPlace(); got != want {
			t.Fatalf("%s: InPlace %v", state, got)
		}
		if got := (dotfiles.Item{State: state}).InPlace(); got != want {
			t.Fatalf("%s: the proto disagrees with dotfiles.Item.InPlace", state)
		}
	}
}

// E-3 built the checks (hub_dotfiles_test.go covers them): an answer to an op
// the checks do not know is still refused.
func TestValidateDotfilesResultStubFailsClosed(t *testing.T) {
	if err := ValidateDotfilesResult("dotfiles.clone", Result{OK: true, Dotfiles: &DotfilesResult{Registered: true}}); err == nil {
		t.Fatal("an answer to an unknown op was accepted")
	}
	if DotfilesErrorText(CodeLocked) == "" {
		t.Fatal("no fixed text")
	}
}
