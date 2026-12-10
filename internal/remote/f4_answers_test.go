package remote

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/pkgrequest"
)

// The hub's check of the machines' answers to packages jobs (phase F,
// section 4; test groups 3 and 7, hub side): enums, limits, names, the
// request id, the catalog block, fixed texts, the not_granted mirror drop and
// the log.

const f4ReqID = "0123456789abcdef0123456789abcdef"

func f4Job(op string) Job {
	j := Job{Op: op}
	if op != OpPackagesOptions {
		j.Args.RequestID = f4ReqID
	}
	if op == OpPackagesRequest {
		j.Args.PackageNames = []string{"git", "ripgrep"}
		j.Args.RequestedBy = pkgrequest.RequestedByAdmin
	}
	return j
}

func f4Options(mut func(o *pkgrequest.Options)) Result {
	o := pkgrequest.Options{
		File:    pkgrequest.OptionsFile{Found: true, Groups: []pkgrequest.OptionGroup{{Name: "base", Items: 2}, {Name: "dev", Items: 0}}},
		Catalog: pkgrequest.OptionsCatalog{ID: "builtin", Revision: 1, Names: []string{"git"}},
	}
	if mut != nil {
		mut(&o)
	}
	return Result{OK: true, Packages: &pkgrequest.Answer{Options: &o}}
}

func TestF4CheckPackagesAnswerAccepts(t *testing.T) {
	ok := func(op string, in Result, want Result) {
		t.Helper()
		out, err := checkHubPackagesAnswer(f4Job(op), in)
		if err != nil || !reflect.DeepEqual(out, want) {
			t.Fatalf("%s %+v: %+v %v, want %+v", op, in, out, err, want)
		}
	}
	opts := f4Options(nil)
	ok(OpPackagesOptions, opts, opts)
	// a group over the plan limit, up to what a valid package file holds
	for _, n := range []int{pkgrequest.MaxPlanItems + 100, pkgrequest.MaxOptionItems} {
		big := f4Options(func(o *pkgrequest.Options) { o.File.Groups[1].Items = n })
		ok(OpPackagesOptions, big, big)
	}
	// no package file, an empty catalog
	empty := Result{OK: true, Packages: &pkgrequest.Answer{Options: &pkgrequest.Options{}}}
	ok(OpPackagesOptions, empty, empty)
	// an invalid catalog id or revision drops the catalog block, not the answer
	for _, c := range []pkgrequest.OptionsCatalog{
		{ID: "Bad Id!", Revision: 1, Names: []string{"git"}},
		{ID: "builtin", Revision: 0, Names: []string{"git"}},
		{ID: "builtin", Revision: -3, Names: []string{"git"}},
		{ID: "", Revision: 1, Names: []string{"git"}},
	} {
		in := f4Options(func(o *pkgrequest.Options) { o.Catalog = c })
		ok(OpPackagesOptions, in, f4Options(func(o *pkgrequest.Options) { o.Catalog = pkgrequest.OptionsCatalog{} }))
	}
	// the child's text is replaced by the fixed text of its code
	for op, codes := range packagesRefusalCodes {
		for _, code := range codes {
			in := Result{Code: code, Error: f4Sentinel}
			if code == CodeRequestFinal {
				in.Packages = &pkgrequest.Answer{RequestID: f4ReqID, State: pkgrequest.StateFinished}
			}
			out, err := checkHubPackagesAnswer(f4Job(op), in)
			if err != nil || out.Code != code || out.Error != pkgrequest.ErrorText(code) || out.OK || strings.Contains(out.Error, "F4-CHILD") {
				t.Fatalf("%s %s: %+v %v", op, code, out, err)
			}
		}
	}
	ok(OpPackagesRequest, Result{OK: true, Packages: &pkgrequest.Answer{RequestID: f4ReqID, State: pkgrequest.StatePlanning}, Error: f4Sentinel},
		Result{OK: true, Packages: &pkgrequest.Answer{RequestID: f4ReqID, State: pkgrequest.StatePlanning}})
	ok(OpPackagesCancel, Result{OK: true, Packages: &pkgrequest.Answer{RequestID: f4ReqID, State: pkgrequest.StateCancelled}},
		Result{OK: true, Packages: &pkgrequest.Answer{RequestID: f4ReqID, State: pkgrequest.StateCancelled}})
	// unknown_package keeps a name of the request only
	ok(OpPackagesRequest, Result{Code: CodeUnknownPackage, Packages: &pkgrequest.Answer{Name: "ripgrep"}},
		Result{Code: CodeUnknownPackage, Error: pkgrequest.ErrorText(CodeUnknownPackage), Packages: &pkgrequest.Answer{Name: "ripgrep"}})
	ok(OpPackagesRequest, Result{Code: CodeUnknownPackage, Packages: &pkgrequest.Answer{Name: "notasked"}},
		Result{Code: CodeUnknownPackage, Error: pkgrequest.ErrorText(CodeUnknownPackage)})
	ok(OpPackagesCancel, Result{Code: CodeRequestFinal, Packages: &pkgrequest.Answer{State: pkgrequest.StateRejected}},
		Result{Code: CodeRequestFinal, Error: pkgrequest.ErrorText(CodeRequestFinal), Packages: &pkgrequest.Answer{RequestID: f4ReqID, State: pkgrequest.StateRejected}})
}

func TestF4CheckPackagesAnswerRefuses(t *testing.T) {
	many := func(n int, f func(i int) string) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = f(i)
		}
		return out
	}
	groupsN := func(n int) []pkgrequest.OptionGroup {
		out := make([]pkgrequest.OptionGroup, n)
		for i := range out {
			out[i] = pkgrequest.OptionGroup{Name: fmt.Sprintf("g%d", i), Items: 1}
		}
		return out
	}
	reqOK := func(state, id string) Result {
		return Result{OK: true, Packages: &pkgrequest.Answer{RequestID: id, State: state}}
	}
	for _, c := range []struct {
		name string
		op   string
		in   Result
	}{
		{"options without a block", OpPackagesOptions, Result{OK: true}},
		{"options with a request id", OpPackagesOptions, func() Result { r := f4Options(nil); r.Packages.RequestID = f4ReqID; return r }()},
		{"options with a state", OpPackagesOptions, func() Result { r := f4Options(nil); r.Packages.State = "running"; return r }()},
		{"options with another block", OpPackagesOptions, func() Result { r := f4Options(nil); r.Value = "x"; return r }()},
		{"options with a dotfiles block", OpPackagesOptions, func() Result { r := f4Options(nil); r.Dotfiles = &DotfilesResult{}; return r }()},
		{"OK with a code", OpPackagesOptions, func() Result { r := f4Options(nil); r.Code = CodeNotGranted; return r }()},
		{"refusal without a code", OpPackagesOptions, Result{Error: f4Sentinel}},
		{"101 groups", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Groups = groupsN(pkgrequest.MaxOptionGroups + 1) })},
		{"bad group name", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Groups[0].Name = "../etc" })},
		{"repeated group", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Groups[1].Name = "base" })},
		{"negative items", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Groups[0].Items = -1 })},
		{"items over the file limit", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Groups[0].Items = pkgrequest.MaxOptionItems + 1 })},
		{"groups without a file", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Found = false })},
		{"invalid without a file", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File = pkgrequest.OptionsFile{Invalid: true} })},
		{"groups of an invalid file", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.File.Invalid = true })},
		{"501 catalog names", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) {
			o.Catalog.Names = many(pkgrequest.MaxCatalogNames+1, func(i int) string { return fmt.Sprintf("p%d", i) })
		})},
		{"bad catalog name", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.Catalog.Names = []string{"git; rm -rf /"} })},
		{"repeated catalog name", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.Catalog.Names = []string{"git", "git"} })},
		{"bad names under a dropped catalog", OpPackagesOptions, f4Options(func(o *pkgrequest.Options) { o.Catalog = pkgrequest.OptionsCatalog{Names: []string{"/x"}} })},
		{"request: another id", OpPackagesRequest, reqOK(pkgrequest.StatePlanning, strings.Repeat("f", 32))},
		{"request: no id", OpPackagesRequest, reqOK(pkgrequest.StatePlanning, "")},
		{"request: unknown state", OpPackagesRequest, reqOK("installing", f4ReqID)},
		{"request: hub state", OpPackagesRequest, reqOK(pkgrequest.StateRequested, f4ReqID)},
		{"request: options", OpPackagesRequest, func() Result {
			r := reqOK(pkgrequest.StatePlanning, f4ReqID)
			r.Packages.Options = &pkgrequest.Options{}
			return r
		}()},
		{"request: a name", OpPackagesRequest, func() Result { r := reqOK(pkgrequest.StatePlanning, f4ReqID); r.Packages.Name = "git"; return r }()},
		{"request: cancel-only code", OpPackagesRequest, Result{Code: CodeUnknownRequest}},
		{"request: unknown code", OpPackagesRequest, Result{Code: "made_up"}},
		{"request: refusal naming another id", OpPackagesRequest, Result{Code: CodeNeedsReview, Packages: &pkgrequest.Answer{RequestID: strings.Repeat("e", 32)}}},
		{"request: refusal with options", OpPackagesRequest, Result{Code: CodeNeedsReview, Packages: &pkgrequest.Answer{Options: &pkgrequest.Options{}}}},
		{"cancel: not cancelled", OpPackagesCancel, reqOK(pkgrequest.StateRunning, f4ReqID)},
		{"cancel: request-only code", OpPackagesCancel, Result{Code: CodeUnknownGroup}},
		{"cancel: not_granted", OpPackagesCancel, Result{Code: CodeNotGranted}},
		{"cancel: read_only", OpPackagesCancel, Result{Code: CodeReadOnly}},
		{"cancel: request_final without a state", OpPackagesCancel, Result{Code: CodeRequestFinal}},
		{"cancel: request_final with an open state", OpPackagesCancel, Result{Code: CodeRequestFinal, Packages: &pkgrequest.Answer{State: pkgrequest.StateRunning}}},
		{"options: request-only code", OpPackagesOptions, Result{Code: CodeRequestOpen}},
		{"options: invalid_answer from the child", OpPackagesOptions, Result{Code: CodeInvalidAnswer}},
	} {
		out, err := checkHubPackagesAnswer(f4Job(c.op), c.in)
		if err == nil {
			t.Fatalf("%s: accepted as %+v", c.name, out)
		}
		if !errors.Is(err, errInvalidPackagesAnswer) || strings.Contains(err.Error(), "F4-CHILD") || strings.Contains(err.Error(), "rm -rf") {
			t.Fatalf("%s: error %v", c.name, err)
		}
		if out.OK || out.Code != CodeInvalidAnswer || out.Error != ErrPackagesInvalidAnswer.Error() || out.Packages != nil {
			t.Fatalf("%s: result %+v", c.name, out)
		}
	}
}

// The passing refusals of the child executor (F-3) pass the hub's check on
// every path, with the fixed text in place of the child's: planner_busy for
// options (an allowance check under way, options busy or too slow), for a
// request (the slot taken) and for a cancel (the request store busy);
// request_final for a request whose id the machine holds under another
// binding, without a block. None is an invalid answer (502).
func TestF4ChildPassingRefusals(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	for _, op := range []string{OpPackagesOptions, OpPackagesCancel} {
		job := Job{Op: op}
		if op == OpPackagesCancel {
			job.Args.RequestID = f4ReqID
		}
		r := d.roundTrip(t, job, Result{Code: CodePlannerBusy, Error: f4Sentinel})
		if r.err != nil || r.res.OK || r.res.Code != CodePlannerBusy || r.res.Error != pkgrequest.ErrorText(CodePlannerBusy) || r.res.Packages != nil {
			t.Fatalf("%s planner_busy: %+v %v", op, r.res, r.err)
		}
	}
	for _, code := range []string{CodePlannerBusy, CodeRequestFinal} {
		s, _ := d.sendAnswered(t, groups("base"), func(Job) Result { return Result{Code: code, Error: f4Sentinel} })
		if s.err != nil || s.res.OK || s.res.Code != code || s.res.Error != pkgrequest.ErrorText(code) || s.res.Packages != nil {
			t.Fatalf("request %s: %+v %+v %v", code, s.view, s.res, s.err)
		}
		if len(d.mirrorRecords(t)) != 0 {
			t.Fatalf("request %s: the record stayed", code)
		}
	}
	// a request's request_final may also name the request and a final state
	s, _ := d.sendAnswered(t, groups("base"), func(j Job) Result {
		return Result{Code: CodeRequestFinal, Packages: &pkgrequest.Answer{RequestID: j.Args.RequestID, State: pkgrequest.StateFinished}}
	})
	if s.err != nil || s.res.Code != CodeRequestFinal || s.res.Packages == nil || s.res.Packages.State != pkgrequest.StateFinished {
		t.Fatalf("request request_final with its state: %+v %v", s.res, s.err)
	}
	if strings.Contains(d.logs.String(), "invalid packages answer") {
		t.Fatalf("a passing refusal was logged as invalid:\n%s", d.logs.String())
	}
	d.noPkgChildText(t, f4Sentinel)
}

// An invalid answer reaches the relay as ErrPackagesInvalidAnswer (502
// invalid_answer: PackagesErrorCode), never with the child's text; the log
// names fields only.
func TestF4InvalidAnswerThroughTheRelay(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	r := d.roundTrip(t, Job{Op: OpPackagesOptions}, f4Options(func(o *pkgrequest.Options) { o.Catalog.Names = []string{f4Sentinel} }))
	if !errors.Is(r.err, ErrPackagesInvalidAnswer) || PackagesErrorCode(r.err) != CodeInvalidAnswer || r.res.OK || r.res.Packages != nil {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	// a request answered invalidly stays requested and unconfirmed
	s, _ := d.sendAnswered(t, groups("base"), func(j Job) Result {
		return Result{OK: true, Packages: &pkgrequest.Answer{RequestID: j.Args.RequestID, State: f4Sentinel}}
	})
	if !errors.Is(s.err, ErrPackagesInvalidAnswer) || s.view.State != pkgrequest.StateRequested || !s.view.Unconfirmed {
		t.Fatalf("send: %+v %v", s.view, s.err)
	}
	if !strings.Contains(d.logs.String(), "invalid packages answer") {
		t.Fatalf("log:\n%s", d.logs.String())
	}
	d.noPkgChildText(t, f4Sentinel)
}

// logResult logs a packages answer with its code, the first 8 digits of the
// request id, the state and counts: never a group or package name or child
// text.
func TestF4LogResultHasNoNames(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	d.roundTrip(t, Job{Op: OpPackagesOptions}, f4Options(func(o *pkgrequest.Options) {
		o.File.Groups[0].Name = "secretgroup"
		o.Catalog.Names = []string{"secretpkg"}
	}))
	s, job := d.sendAnswered(t, pkgrequest.Spec{Names: []string{"hiddenpkg"}}, func(j Job) Result {
		return Result{Code: CodeUnknownPackage, Error: f4Sentinel, Packages: &pkgrequest.Answer{Name: "hiddenpkg"}}
	})
	if s.res.Packages == nil || s.res.Packages.Name != "hiddenpkg" {
		t.Fatalf("send: %+v", s.res)
	}
	logs := d.logs.String()
	for _, bad := range []string{"secretgroup", "secretpkg", "hiddenpkg", job.Args.RequestID} {
		if strings.Contains(logs, bad) {
			t.Fatalf("the log holds %q:\n%s", bad, logs)
		}
	}
	for _, want := range []string{"op=packages.options ok=true code=- groups=2 catalog=1", "op=packages.request ok=false code=unknown_package request=" + job.Args.RequestID[:8]} {
		if !strings.Contains(logs, want) {
			t.Fatalf("the log lacks %q:\n%s", want, logs)
		}
	}
	d.noPkgChildText(t, f4Sentinel)
}

// A not_granted answer to options or request drops the hub's packages mirror
// (the next options is refused on the hub), under E's stamp rule: an answer
// to a job handed over before the machine last announced the allowance keeps
// it. The dotfiles mirror is untouched.
func TestF4NotGrantedDropsThePackagesMirror(t *testing.T) {
	const allow = `{"cap":"packages","allowed":true}`
	for _, op := range []string{OpPackagesOptions, OpPackagesRequest} {
		d := newPkgHub(t, dfOpts{mirror: true})
		ch, _, _ := d.pkgQueued(t, context.Background(), pkgJob(op))
		pj := d.take(t)
		if rr := d.capsRec(allow); rr.Code != http.StatusNoContent {
			t.Fatalf("allow: %d", rr.Code)
		}
		if code := d.answer(pj.job.ID, Result{Code: CodeNotGranted, Error: f4Sentinel}); code != http.StatusNoContent {
			t.Fatalf("late answer: %d", code)
		}
		if r := got(t, ch); r.err != nil || r.res.Code != CodeNotGranted || r.res.Error != pkgrequest.ErrorText(CodeNotGranted) {
			t.Fatalf("%s late: %+v %v", op, r.res, r.err)
		}
		if !HasCap(d.agentCaps(t), CapPackages) {
			t.Fatalf("%s: a not_granted answer older than the allow dropped the mirror", op)
		}
		if !strings.Contains(d.logs.String(), "the packages mirror is kept") {
			t.Fatalf("log:\n%s", d.logs.String())
		}

		ch, _, _ = d.pkgQueued(t, context.Background(), pkgJob(op))
		pj = d.take(t)
		if code := d.answer(pj.job.ID, Result{Code: CodeNotGranted}); code != http.StatusNoContent {
			t.Fatalf("answer: %d", code)
		}
		got(t, ch)
		caps := d.agentCaps(t)
		if HasCap(caps, CapPackages) || !HasCap(caps, CapDotfiles) {
			t.Fatalf("%s: caps after not_granted %v", op, caps)
		}
		if _, err := d.h.Relay(f4Ctx(t), "kid", Job{Op: OpPackagesOptions}); !errors.Is(err, ErrAgentNoPackages) {
			t.Fatalf("%s: options after the drop: %v", op, err)
		}
		d.noPkgChildText(t, f4Sentinel)
	}
}

// An invalid not_granted (a block of another op) does not touch the mirror.
func TestF4InvalidNotGrantedKeepsTheMirror(t *testing.T) {
	d := newPkgHub(t, dfOpts{})
	r := d.roundTrip(t, Job{Op: OpPackagesOptions}, Result{Code: CodeNotGranted, Hosts: &HostsResult{}})
	if !errors.Is(r.err, ErrPackagesInvalidAnswer) {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	if !HasCap(d.agentCaps(t), CapPackages) {
		t.Fatal("an invalid not_granted dropped the mirror")
	}
}
