package pkgrequest

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/pkgid"
)

// Phase F contracts (C0): what this package fixes for the work packages.

// The package is a leaf (decisions 24 and 43): its own files import only the
// standard library, internal/pkgid and internal/filelock.
func TestPkgrequestIsALeaf(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no source files: %v", err)
	}
	allowed := map[string]bool{
		"github.com/andradev-io/environment-manager/internal/pkgid":    true,
		"github.com/andradev-io/environment-manager/internal/filelock": true,
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range parsed.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			std := !strings.Contains(strings.Split(path, "/")[0], ".")
			if !std && !allowed[path] {
				t.Errorf("%s imports %s: pkgrequest must stay a leaf", f, path)
			}
		}
	}
}

func TestSpecValidate(t *testing.T) {
	names := func(n int, prefix string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = prefix + strings.Repeat("x", i%3) + string(rune('a'+i%26)) + string(rune('a'+i/26))
		}
		return out
	}
	for _, s := range []Spec{
		{Groups: []string{"base"}},
		{Groups: []string{"base", "dev-tools", "a.b_c"}},
		{Names: []string{"git"}},
		{Names: []string{"ripgrep", "7zip", "node22"}},
		{Groups: names(MaxRequestGroups, "g")},
		{Names: names(MaxRequestNames, "n")},
		{Names: []string{strings.Repeat("a", pkgid.MaxNameLen)}},
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v refused: %v", s, err)
		}
	}
	secret := "SECRETVALUE"
	for name, s := range map[string]Spec{
		"neither":            {},
		"both":               {Groups: []string{"base"}, Names: []string{"git"}},
		"both empty":         {Groups: []string{}, Names: []string{}},
		"empty groups":       {Groups: []string{}},
		"empty names":        {Names: []string{}},
		"too many groups":    {Groups: names(MaxRequestGroups+1, "g")},
		"too many names":     {Names: names(MaxRequestNames+1, "n")},
		"empty name":         {Names: []string{""}},
		"upper case":         {Names: []string{"Git"}},
		"path":               {Names: []string{"../etc/passwd"}},
		"slash":              {Groups: []string{"a/b"}},
		"space":              {Names: []string{"git lfs"}},
		"leading dash":       {Names: []string{"-rf"}},
		"trailing dot":       {Names: []string{"git."}},
		"double dot":         {Names: []string{"a..b"}},
		"too long":           {Names: []string{strings.Repeat("a", pkgid.MaxNameLen+1)}},
		"control":            {Names: []string{"git\n"}},
		"url":                {Names: []string{"https://example.com/x"}},
		"duplicate":          {Names: []string{"git", "curl", "git"}},
		"duplicate groups":   {Groups: []string{"base", "base"}},
		"value is not shown": {Names: []string{"ok", secret + "!"}},
	} {
		err := s.Validate()
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "passwd") || strings.Contains(err.Error(), "Git") {
			t.Errorf("%s: the error echoes the value: %v", name, err)
		}
	}
	// JSON names are the job argument names
	b, _ := json.Marshal(Spec{Groups: []string{"base"}})
	if string(b) != `{"packageGroups":["base"]}` {
		t.Fatalf("spec JSON: %s", b)
	}
	b, _ = json.Marshal(Spec{Names: []string{"git"}})
	if string(b) != `{"packageNames":["git"]}` {
		t.Fatalf("spec JSON: %s", b)
	}
}

func TestIDHelpers(t *testing.T) {
	hex32 := "0123456789abcdef0123456789abcdef"
	if !ValidRequestID(hex32) || !ValidPlanID(hex32+hex32) || !ValidBindingID(hex32[:16]) {
		t.Fatal("valid ids refused")
	}
	for _, bad := range []string{"", hex32[:31], hex32 + "0", strings.ToUpper(hex32), "g" + hex32[1:], " " + hex32[1:], hex32[:31] + "\n"} {
		if ValidRequestID(bad) {
			t.Errorf("request id %q accepted", bad)
		}
	}
	if ValidRequestID(hex32+hex32) || ValidPlanID(hex32) || ValidBindingID(hex32) || ValidBindingID(hex32[:15]) {
		t.Fatal("an id of another length passed")
	}
	// The binding id is the first 16 hex digits of SHA-256 over the
	// credential: stable, 16 lower-case hex, different per credential, and
	// it never contains the credential.
	cred := strings.Repeat("c", 64)
	id := BindingIDOf(cred)
	if !ValidBindingID(id) || id != BindingIDOf(cred) || id == BindingIDOf(strings.Repeat("d", 64)) || strings.Contains(cred, id) {
		t.Fatalf("binding id %q", id)
	}
	if BindingIDOf("abc") != "ba7816bf8f01cfea" { // SHA-256("abc") starts ba7816bf8f01cfea
		t.Fatalf("binding id of abc: %s", BindingIDOf("abc"))
	}
}

func TestRequestedBy(t *testing.T) {
	for _, s := range []string{"admin", "token:ci", "token:CI-bot_2.x", "token:" + strings.Repeat("a", 64), RequestedByToken("deploy")} {
		if !ValidRequestedBy(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{
		"", "Admin", "admin ", "root", "token:", "token:" + strings.Repeat("a", 65),
		"token:-ci", "token:.ci", "token:_ci", "token:c i", "token:ci\n", "token:\x1b[2J", "token:ci/../x",
		"token:é", "TOKEN:ci", "token:ci:x", "admin:x",
	} {
		if ValidRequestedBy(s) {
			t.Errorf("%q accepted", s)
		}
	}
	if RequestedByToken("ci") != "token:ci" || RequestedByAdmin != "admin" {
		t.Fatal("requestedBy forms")
	}
}

// The closed lists hang together: the child and hub-only states are disjoint
// and every state has reasons; every reason is listed and has a state; the
// managers are pkgid.All in its order.
func TestListsAreConsistent(t *testing.T) {
	if want := []string{"planning", "awaiting_approval", "running", "finished", "failed", "rejected", "expired", "cancelled", "plan_changed"}; !slices.Equal(States, want) {
		t.Fatalf("States = %v", States)
	}
	for _, s := range HubOnlyStates {
		if IsState(s) || IsOpen(s) || IsFinal(s) {
			t.Fatalf("hub-only state %q counts as a child state", s)
		}
	}
	open := 0
	for _, s := range States {
		if IsOpen(s) == IsFinal(s) {
			t.Fatalf("%q is open %v and final %v", s, IsOpen(s), IsFinal(s))
		}
		if IsOpen(s) {
			open++
		}
		if _, ok := ReasonsByState[s]; !ok {
			t.Fatalf("no reasons for %q", s)
		}
	}
	if open != 3 || len(ReasonsByState) != len(States) {
		t.Fatalf("open %d, reasons for %d states", open, len(ReasonsByState))
	}
	seen := map[string]bool{}
	for s, rs := range ReasonsByState {
		for _, r := range rs {
			if r == "" {
				continue
			}
			if !slices.Contains(Reasons, r) || slices.Contains(HubOnlyReasons, r) {
				t.Fatalf("%s: reason %q is not a child reason", s, r)
			}
			seen[r] = true
		}
		if IsOpen(s) && !slices.Equal(rs, []string{""}) {
			t.Fatalf("open state %q carries reasons %v", s, rs)
		}
	}
	for _, r := range Reasons {
		if !seen[r] && !slices.Contains(HubOnlyReasons, r) {
			t.Fatalf("reason %q has no state", r)
		}
	}
	if len(seen)+len(HubOnlyReasons) != len(Reasons) {
		t.Fatalf("%d reasons with a state, %d hub-only, %d listed", len(seen), len(HubOnlyReasons), len(Reasons))
	}
	var all []string
	for _, m := range pkgid.All() {
		all = append(all, string(m))
	}
	if !slices.Equal(Managers, all) {
		t.Fatalf("Managers %v, pkgid.All %v", Managers, all)
	}
	for _, list := range [][]string{States, HubOnlyStates, Reasons, PlanStatuses, Outcomes, Managers, Codes, HubOnlyCodes} {
		if len(slices.Compact(slices.Sorted(slices.Values(list)))) != len(list) {
			t.Fatalf("a list repeats an entry: %v", list)
		}
	}
	if MaxOptionGroups != 100 || MaxRequestGroups != 16 || MaxRequestNames != 32 || MaxPlanItems != 500 || MaxPlanSteps != 1000 || MaxStringBytes != 256 {
		t.Fatal("limits")
	}
	if Expiry != 24*time.Hour || OverdueAfter <= Expiry || PlanDeadline != 3*time.Minute || ReportEvery != 5*time.Second {
		t.Fatal("times")
	}
}

// Every code and every reason has its own fixed text; unknown keys get one
// generic text, never the key itself; the codes shared with internal/remote
// keep their strings.
func TestErrorTexts(t *testing.T) {
	keys := slices.Concat(Codes, HubOnlyCodes, Reasons)
	for _, k := range keys {
		txt := ErrorText(k)
		if txt == "" || txt == genericText || strings.ContainsAny(txt, "\n\r\x1b") || len(txt) > MaxStringBytes {
			t.Errorf("%s: text %q", k, txt)
		}
	}
	for _, k := range []string{"", "nope", "$(rm -rf /)", "Request_Open"} {
		if ErrorText(k) != genericText {
			t.Errorf("unknown key %q: %q", k, ErrorText(k))
		}
	}
	if !strings.Contains(ErrorText(CodeNotGranted), "envmgr agent allow packages") || !strings.Contains(ErrorText(CodeUnknownOperation), "update envmgr") {
		t.Fatal("not_granted or unknown_operation lost its hint")
	}
	for _, s := range slices.Concat(States, HubOnlyStates) {
		if m := Message(s, ""); m == "" || m == "unknown state" {
			t.Errorf("state %q has no text", s)
		}
	}
	if Message(StateFailed, ReasonInstallFailed) != ErrorText(ReasonInstallFailed) || Message("nope", "") != "unknown state" {
		t.Fatal("Message")
	}
	r := &Refusal{Code: CodeUnknownPackage, Name: "git"}
	var err error = r
	var got *Refusal
	if !errors.As(err, &got) || got.Name != "git" || err.Error() != ErrorText(CodeUnknownPackage) {
		t.Fatalf("Refusal: %v", err)
	}
	for code, want := range map[string]string{
		CodeNotGranted: "not_granted", CodeUnknownOperation: "unknown_operation", CodeReadOnly: "read_only",
		CodePrivileged: "privileged", CodePlanTooLarge: "plan_too_large",
	} {
		if code != want {
			t.Fatalf("code %q, want %q", code, want)
		}
	}
}

// The plan with no step is decided at once, the way the engine orders
// outcomes; a plan with a step, or an item to install, waits.
func TestZeroStepDecision(t *testing.T) {
	item := func(status string) PlanItem { return PlanItem{Name: "x", Status: status} }
	for name, tc := range map[string]struct {
		plan          Plan
		state, reason string
		ok            bool
	}{
		"empty":          {Plan{}, StateFinished, ReasonNothingToInstall, true},
		"present":        {Plan{Items: []PlanItem{item(StatusPresent), item(StatusSkipped)}}, StateFinished, ReasonNothingToInstall, true},
		"needs a person": {Plan{Items: []PlanItem{item(StatusPresent), item(StatusNeedsPerson)}}, StateFinished, ReasonNeedsPerson, true},
		"failed first":   {Plan{Items: []PlanItem{item(StatusNeedsPerson), item(StatusFailed)}}, StateFailed, ReasonCheckFailed, true},
		"an install":     {Plan{Items: []PlanItem{item(StatusInstall)}, Steps: PlanSteps{Install: 1}}, "", "", false},
		"refresh only":   {Plan{Items: []PlanItem{item(StatusPresent)}, Steps: PlanSteps{Refresh: true}}, "", "", false},
		"sudo only":      {Plan{Steps: PlanSteps{SudoValidate: true, SudoDrop: true}}, "", "", false},
		"install item":   {Plan{Items: []PlanItem{item(StatusInstall)}}, "", "", false},
	} {
		state, reason, ok := tc.plan.ZeroStepDecision()
		if state != tc.state || reason != tc.reason || ok != tc.ok {
			t.Errorf("%s: %q %q %v", name, state, reason, ok)
		}
		if ok && !slices.Contains(ReasonsByState[state], reason) {
			t.Errorf("%s: %s/%s is not a listed pair", name, state, reason)
		}
	}
}

// A record's report carries the id, rev, state, reason, approved (from
// ApprovedAt), plan and result, and nothing else of the record.
func TestRecordReport(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	rec := Record{
		ID: "0123456789abcdef0123456789abcdef", BindingID: "fedcba9876543210", Rev: 7, ReportedRev: 5, PlannedRev: 3,
		State: StateRunning, Spec: Spec{Names: []string{"git"}}, RequestedBy: "token:ci",
		ReceivedAt: now, ExpiresAt: now.Add(Expiry), PlannedAt: now, ApprovedAt: now,
		Plan: &Plan{PlanID: strings.Repeat("a", 64), Items: []PlanItem{{Name: "git", Status: StatusInstall, Manager: "apt", ID: "git"}}, Steps: PlanSteps{Install: 1}},
	}
	rep := rec.Report()
	if rep.RequestID != rec.ID || rep.Rev != 7 || rep.State != StateRunning || !rep.Approved || rep.Plan != rec.Plan || rep.Result != nil {
		t.Fatalf("report: %+v", rep)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"token:ci", "fedcba9876543210", "2026", "packageNames", "bindingId", "reportedRev", "plannedRev"} {
		if strings.Contains(string(b), leak) {
			t.Fatalf("report carries %q: %s", leak, b)
		}
	}
	var keys map[string]json.RawMessage
	_ = json.Unmarshal(b, &keys)
	var got []string
	for k := range keys {
		got = append(got, k)
	}
	slices.Sort(got)
	if want := []string{"approved", "plan", "reason", "requestId", "rev", "state"}; !slices.Equal(got, want) {
		t.Fatalf("report keys %v, want %v", got, want)
	}
	rec.ApprovedAt = time.Time{}
	if rec.Report().Approved {
		t.Fatal("approved without ApprovedAt")
	}
	// the record's optional times are left out while zero
	b, _ = json.Marshal(Record{ID: rec.ID})
	for _, k := range []string{"plannedAt", "approvedAt", "finishedAt", `"plan"`, `"result"`} {
		if strings.Contains(string(b), k) {
			t.Fatalf("an empty record carries %s: %s", k, b)
		}
	}
}

// The wire names of what travels back are fixed: the panel's phaseF.ts and
// the hub read them.
func TestWireNames(t *testing.T) {
	for _, tc := range []struct {
		v    any
		want []string
	}{
		{Spec{}, []string{"packageGroups,omitempty", "packageNames,omitempty"}},
		{Options{}, []string{"file", "catalog"}},
		{OptionsFile{}, []string{"found", "invalid", "needsReview", "groups,omitempty"}},
		{OptionGroup{}, []string{"name", "items"}},
		{OptionsCatalog{}, []string{"id", "revision", "names,omitempty"}},
		{Plan{}, []string{"planId", "items", "steps"}},
		{PlanItem{}, []string{"name", "status", "manager", "id", "bucket", "elevated", "sudo"}},
		{PlanSteps{}, []string{"install", "sudoValidate", "refresh", "sudoDrop"}},
		{RunResult{}, []string{"exitCode", "reboot", "newShell", "items"}},
		{ResultItem{}, []string{"name", "outcome", "manager", "elevated"}},
		{Answer{}, []string{"options,omitempty", "requestId,omitempty", "state,omitempty", "name,omitempty"}},
		{Report{}, []string{"requestId", "rev", "state", "reason", "approved", "plan,omitempty", "result,omitempty"}},
	} {
		rt := reflect.TypeOf(tc.v)
		var got []string
		for i := 0; i < rt.NumField(); i++ {
			got = append(got, rt.Field(i).Tag.Get("json"))
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s tags %v, want %v", rt.Name(), got, tc.want)
		}
	}
}

// Until work package F-1 builds them, the store, ValidateReport and
// Transition answer ErrNotImplemented and touch nothing.
func TestStubsAnswerNotImplemented(t *testing.T) {
	dir := t.TempDir()
	s := &Store{Dir: dir, BindingID: func() (string, error) { return "0123456789abcdef", nil }}
	if _, err := s.List(); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("List: %v", err)
	}
	if _, err := s.Get("0123456789abcdef0123456789abcdef"); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("Get: %v", err)
	}
	called := false
	if err := s.Update(func(r []Record, _ time.Time) ([]Record, error) { called = true; return r, nil }); !errors.Is(err, ErrNotImplemented) || called {
		t.Fatalf("Update: %v (fn called %v)", err, called)
	}
	if n, err := s.CancelOpen(ReasonGrantRemoved); !errors.Is(err, ErrNotImplemented) || n != 0 {
		t.Fatalf("CancelOpen: %d %v", n, err)
	}
	if err := ValidateReport(Report{}, nil); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("ValidateReport: %v", err)
	}
	if err := Transition(StatePlanning, StateAwaitingApproval, ""); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("Transition: %v", err)
	}
	if entries, _ := filepath.Glob(filepath.Join(dir, "*")); len(entries) != 0 {
		t.Fatalf("a stub wrote %v", entries)
	}
	if StoreFile != "package-requests.json" || StoreLockFile != "package-requests.lock" || RunLockFile != "package-run.lock" || StoreVersion != 1 {
		t.Fatal("store file names")
	}
}
