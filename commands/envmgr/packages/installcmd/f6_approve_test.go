package installcmd

// `envmgr packages pending approve` (admin panel phase F, section 5; section
// 12 groups 1, 4, 6 and 11): nothing installs without the person at this
// machine reading the full review and answering yes, only the plan the agent
// computed and the parent saw runs, and every refusal leaves the request as
// it was. Fakes only.

import (
	"bytes"
	gocontext "context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/dotfiles"
	"github.com/andradev-io/environment-manager/internal/filelock"
	"github.com/andradev-io/environment-manager/internal/packages/install"
	"github.com/andradev-io/environment-manager/internal/pkgrequest"
	"github.com/andradev-io/environment-manager/internal/platform"
	"github.com/andradev-io/environment-manager/internal/proc"
	"github.com/andradev-io/environment-manager/internal/prompt"
)

// Group 1 and 4: the agent's plan and the approval with identical fakes have
// the same id; y runs exactly the previewed steps, as the person, with the
// terminal; the request becomes running with approvedAt, then finished with
// the result; exit 0.
func TestApproveYesRunsOnlyThePreviewedSteps(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq", "ripgrep"))
	q0, _ := p.r.counts()
	var during pkgrequest.Record
	p.r.onAttach = func(proc.Spec) {
		if during.ID == "" {
			during = p.get(r.ID)
		}
	}
	p.yes(1)
	res := p.approve(r.ID[:8])
	if res.code != 0 {
		t.Fatalf("approve: %d %q\n%s", res.code, res.msg(), res.stderr)
	}
	if len(p.asked) != 1 || p.asked[0] != "Install these now?" {
		t.Fatalf("asked %q", p.asked)
	}
	if q, _ := p.r.counts(); q == q0 {
		t.Fatal("the approval did not plan again (no query)")
	}
	review := before(res.stderr, "  Install these now?")
	specs := p.r.attached()
	if len(specs) != 2 {
		t.Fatalf("%d installers, want the 2 previewed", len(specs))
	}
	for _, s := range specs {
		line := s.Path + " " + strings.Join(s.Args, " ")
		if !strings.Contains(review, line) {
			t.Errorf("%q ran but was not in the review:\n%s", line, review)
		}
		if s.Stdin != p.stdin {
			t.Error("an attended installer did not get the terminal on stdin")
		}
	}
	if during.State != pkgrequest.StateRunning || !during.ApprovedAt.Equal(p.clock()) {
		t.Fatalf("while installing the request was %s (approved %v)", during.State, during.ApprovedAt)
	}
	got := p.stateOf(r.ID, pkgrequest.StateFinished, "")
	if got.Result == nil || got.Result.ExitCode != 0 || len(got.Result.Items) != 2 || got.Result.Items[0].Outcome != pkgrequest.OutcomeInstalled {
		t.Fatalf("result %+v", got.Result)
	}
	if got.Rev <= r.Rev || got.ApprovedAt.IsZero() || got.FinishedAt.IsZero() {
		t.Fatalf("record %+v", got)
	}
	if err := pkgrequest.ValidateReport(got.Report(), nil); err != nil {
		t.Fatalf("the final record does not report: %v", err)
	}
	if res.stdout != strings.Repeat(installerOut+"\n", 2) {
		t.Fatalf("stdout holds more than the installers' own output: %q", res.stdout)
	}
	if !strings.Contains(res.stderr, "installed 2") {
		t.Fatalf("no summary:\n%s", res.stderr)
	}
}

// Group 1: Enter (the default) rejects; q and the end of input leave the
// request waiting with exit 1; Ctrl-C at the question leaves it waiting with
// exit 130; typed-ahead input that cannot be discarded means no question.
// Nothing is installed in any of them.
func TestApproveAnswersOtherThanYes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		set        func(p *pendingWorld)
		code       int
		state      string
		wantAsked  bool
		wantStderr string
	}{
		{name: "enter is no", set: func(*pendingWorld) {}, code: 0, state: pkgrequest.StateRejected, wantAsked: true, wantStderr: "Rejected; nothing was installed"},
		{name: "n", set: func(p *pendingWorld) { p.answers = []answer{{yes: false}} }, code: 0, state: pkgrequest.StateRejected, wantAsked: true},
		{name: "q", set: func(p *pendingWorld) { p.answers = []answer{{err: prompt.ErrQuit}} }, code: 1, state: pkgrequest.StateAwaitingApproval, wantAsked: true, wantStderr: ""},
		{name: "end of input", set: func(p *pendingWorld) { p.answers = []answer{{err: prompt.ErrEndOfInput}} }, code: 1, state: pkgrequest.StateAwaitingApproval, wantAsked: true},
		{name: "ctrl-c", set: func(p *pendingWorld) {
			p.confirmHook = func(ctx gocontext.Context) (bool, error) {
				p.signal()
				<-ctx.Done()
				return false, ctx.Err()
			}
		}, code: 130, state: pkgrequest.StateAwaitingApproval, wantAsked: true},
		{name: "stale typed-ahead input", set: func(p *pendingWorld) { p.discardErr = prompt.ErrStaleInput }, code: 2, state: pkgrequest.StateAwaitingApproval},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPendingWorld(t)
			r := p.request(namesSpec("jq"))
			tc.set(p)
			res := p.approve(r.ID)
			if res.code != tc.code {
				t.Fatalf("code %d %q, want %d\n%s", res.code, res.msg(), tc.code, res.stderr)
			}
			if (len(p.asked) == 1) != tc.wantAsked {
				t.Fatalf("asked %q", p.asked)
			}
			p.noInstaller(tc.name)
			got := p.stateOf(r.ID, tc.state, "")
			if tc.state == pkgrequest.StateAwaitingApproval && got.Rev != r.Rev {
				t.Fatalf("a waiting request was changed: rev %d, was %d", got.Rev, r.Rev)
			}
			if !strings.Contains(res.stderr, tc.wantStderr) {
				t.Fatalf("stderr %q, want %q", res.stderr, tc.wantStderr)
			}
			if res.stdout != "" {
				t.Fatalf("stdout %q", res.stdout)
			}
		})
	}
}

// Group 1: the question comes after the review, and typed-ahead input is
// discarded right before it (the fake confirm fails a question asked without
// a discard first).
func TestApproveDiscardsTypedAheadInputBeforeTheQuestion(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq"))
	p.yes(1)
	res := p.approve(r.ID)
	if res.code != 0 || p.discards != 1 || len(p.asked) != 1 {
		t.Fatalf("code %d, %d discards, asked %q", res.code, p.discards, p.asked)
	}
	q := strings.Index(res.stderr, "Install these now?")
	if review := strings.Index(res.stderr, "/opt/homebrew/bin/brew install --formula jq"); review < 0 || review > q {
		t.Fatalf("the question came before the review:\n%s", res.stderr)
	}
}

// Group 1, section 5 step 1: without a terminal nothing is checked, planned
// or changed.
func TestApproveNeedsATerminal(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq"))
	p.r.queries = nil
	before := p.storeBytes()
	p.terminal = false
	res := p.approve(r.ID)
	if res.code != 2 || !strings.Contains(res.msg(), "run this yourself in a terminal on this machine") {
		t.Fatalf("code %d %q", res.code, res.msg())
	}
	p.noProgram("no terminal")
	if !bytes.Equal(before, p.storeBytes()) {
		t.Fatal("the store was written")
	}
	if _, err := os.Stat(filepath.Join(p.dir, pkgrequest.RunLockFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the run lock was taken: %v", err)
	}
	if p.serviceCalls != 0 || len(p.asked) != 0 {
		t.Fatalf("went on: %d service calls, asked %q", p.serviceCalls, p.asked)
	}
}

// Group 1: the flag set of `pending approve` is exactly --pause and help; no
// install flag exists, and one given is refused with nothing changed.
func TestApproveFlagsArePauseAndHelpOnly(t *testing.T) {
	p := newPendingWorld(t)
	root := testRoot(p)
	cmd, _, err := root.Find([]string{"packages", "pending", "approve"})
	if err != nil || cmd.Name() != "approve" {
		t.Fatalf("find: %v %v", cmd, err)
	}
	cmd.InitDefaultHelpFlag()
	names := flagNames(cmd.Flags().FlagUsages())
	if inherited := cmd.InheritedFlags().FlagUsages(); inherited != "" {
		t.Fatalf("approve inherits flags:\n%s", inherited)
	}
	if strings.Join(names, ",") != "help,pause" {
		t.Fatalf("flags %q, want exactly help and pause", names)
	}
	install, _, _ := root.Find([]string{"packages", "install"})
	for _, n := range flagNames(install.Flags().FlagUsages()) {
		if n != "help" && cmd.Flags().Lookup(n) != nil {
			t.Errorf("approve has install's --%s", n)
		}
	}
	r := p.request(namesSpec("jq"))
	before := p.storeBytes()
	for _, flag := range []string{"--yes", "--expect-plan=x", "--accept-agreements", "--accept-repo-keys", "--allow-elevated", "--refresh", "--json", "--file=f", "--catalog=c", "--via=brew", "--all", "--group=base", "--no-save", "--ask", "-y"} {
		res := p.approve(r.ID, flag)
		if res.code != 2 || !strings.Contains(res.msg(), "unknown") {
			t.Errorf("%s: %d %q", flag, res.code, res.msg())
		}
	}
	p.noInstaller("install flags")
	if len(p.asked) != 0 || !bytes.Equal(before, p.storeBytes()) {
		t.Fatal("an install flag got past cobra")
	}
}

// Group 1: an approval never records a package file approval and never
// remembers groups: approvals and remembered-group files stay as they were,
// byte for byte, even for a dotfiles repository file (the control: a
// confirmed `packages install --group` writes both).
func TestApproveRecordsNoApprovalAndSavesNoGroups(t *testing.T) {
	p := newPendingWorld(t)
	repo := t.TempDir()
	if err := (dotfiles.Store{Dir: p.home}).SaveConfig(dotfiles.Config{Dir: repo}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".envmgr.packages.yaml"), homeFile)
	approvals := filepath.Join(p.home, "packages-approved.json")
	groups := filepath.Join(p.home, install.GroupsFile)

	r := p.request(groupsSpec("base"))
	p.yes(1)
	if res := p.approve(r.ID); res.code != 0 {
		t.Fatalf("approve: %d %q\n%s", res.code, res.msg(), res.stderr)
	}
	for _, f := range []string{approvals, groups} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the approval wrote %s: %v", filepath.Base(f), err)
		}
	}

	// The control: the same machine's own confirmed install writes both.
	p.r.installed = map[string]bool{}
	p.yes(1)
	if res := p.install("--group", "base"); res.code != 0 {
		t.Fatalf("install: %d %q", res.code, res.msg())
	}
	snap := map[string][]byte{}
	for _, f := range []string{approvals, groups} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("control: install --group did not write %s: %v", filepath.Base(f), err)
		}
		snap[f] = b
	}

	// A second request, approved: both files unchanged.
	p.r.installed = map[string]bool{}
	r2 := p.request(groupsSpec("base", "work"))
	p.yes(1)
	if res := p.approve(r2.ID); res.code != 0 {
		t.Fatalf("second approve: %d %q\n%s", res.code, res.msg(), res.stderr)
	}
	for f, want := range snap {
		if got, _ := os.ReadFile(f); !bytes.Equal(got, want) {
			t.Errorf("the approval changed %s:\n%s\nwas\n%s", filepath.Base(f), got, want)
		}
	}
}

// Group 1: the approval's source names no install option a person would
// choose and never records an approval (the zero install.Options).
func TestPendingSourceHasNoInstallOptions(t *testing.T) {
	src, err := os.ReadFile("pending.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"RecordApproval(", "Save:", "Unattended", "ExpectPlan", "AcceptAgreements", "AcceptRepoKeys", "AllowElevated", "PlanOnly", "GroupsRemembered", "Refresh:", "RetryCommand", "NewSource", "proc.OS()"} {
		if strings.Contains(string(src), bad) {
			t.Errorf("pending.go mentions %s", bad)
		}
	}
	if !strings.Contains(string(src), "install.Options{}") {
		t.Error("pending.go does not prepare with the zero install.Options")
	}
}

// Group 4: what the approval sees differently ends plan_changed: no
// question, no installer, the local preview with the install hint, exit 1.
func TestApprovePlanChanged(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(p *pendingWorld) pkgrequest.Spec
		change func(p *pendingWorld)
		hint   string
	}{
		{
			name:   "a package became present",
			setup:  func(p *pendingWorld) pkgrequest.Spec { return namesSpec("jq", "ripgrep") },
			change: func(p *pendingWorld) { p.r.installed["brew:jq"] = true },
			hint:   "envmgr packages install jq ripgrep",
		},
		{
			name:   "a manager disappeared",
			setup:  func(p *pendingWorld) pkgrequest.Spec { return namesSpec("jq", "ripgrep") },
			change: func(p *pendingWorld) { p.managers = nil },
			hint:   "envmgr packages install jq ripgrep",
		},
		{
			name:   "a manager appeared",
			setup:  func(p *pendingWorld) pkgrequest.Spec { return namesSpec("jq", "firefox") },
			change: func(p *pendingWorld) { p.managers = []platform.ManagerInfo{brewMac, brewCaskMac} },
			hint:   "envmgr packages install jq firefox",
		},
		{
			name: "the package file changed",
			setup: func(p *pendingWorld) pkgrequest.Spec {
				p.withFile(homeFile)
				return groupsSpec("base", "work")
			},
			change: func(p *pendingWorld) { p.withFile("version: 1\ngroups:\n  base: [jq, ripgrep, fd]\n  work: [fd]\n") },
			hint:   "envmgr packages install --group base --group work",
		},
		{
			name: "another PATH",
			setup: func(p *pendingWorld) pkgrequest.Spec {
				p.bins["/opt/tools/bin/jq"] = true
				return namesSpec("jq", "ripgrep")
			},
			change: func(p *pendingWorld) {
				p.env = []string{"PATH=/opt/tools/bin:/opt/homebrew/bin:/usr/bin:/bin", "HOME=/Users/ana", "TERM=xterm-256color"}
			},
			hint: "envmgr packages install jq ripgrep",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPendingWorld(t)
			r := p.request(tc.setup(p))
			tc.change(p)
			p.yes(1)
			res := p.approve(r.ID)
			if res.code != 1 || !strings.Contains(res.msg(), "the plan changed since the parent's request; nothing was run. To install it yourself: `"+tc.hint+"`") {
				t.Fatalf("code %d %q", res.code, res.msg())
			}
			if len(p.asked) != 0 {
				t.Fatalf("asked %q", p.asked)
			}
			p.noInstaller(tc.name)
			if !strings.Contains(res.stderr, "The plan on this machine now:") || strings.Contains(res.stderr, "Nothing runs unless you answer yes here.") {
				t.Fatalf("stderr:\n%s", res.stderr)
			}
			p.stateOf(r.ID, pkgrequest.StatePlanChanged, "")
		})
	}
}

// Group 4: on Windows, in a normal terminal, a winget item beside a choco
// item: the approval installs the winget item only (nothing elevates), the
// run ends exit 3, and the request finished needs_person with its result.
func TestApproveWindowsWingetBesideChoco(t *testing.T) {
	p := newPendingWorld(t).windowsUser()
	p.withFile("version: 1\ngroups:\n  tools:\n    - git\n    - jq: {via: choco}\n")
	r := p.request(groupsSpec("tools"))
	p.yes(1)
	res := p.approve(r.ID)
	if res.code != 3 {
		t.Fatalf("code %d %q\n%s", res.code, res.msg(), res.stderr)
	}
	specs := p.r.attached()
	if len(specs) != 1 || !strings.HasSuffix(specs[0].Path, `\winget.exe`) || p.r.installed["choco:jq"] {
		t.Fatalf("installers %+v", specs)
	}
	got := p.stateOf(r.ID, pkgrequest.StateFinished, pkgrequest.ReasonNeedsPerson)
	want := map[string]string{"git": pkgrequest.OutcomeInstalled, "jq": pkgrequest.OutcomeNeedsPerson}
	if got.Result == nil || got.Result.ExitCode != 3 || len(got.Result.Items) != 2 {
		t.Fatalf("result %+v", got.Result)
	}
	for _, it := range got.Result.Items {
		if want[it.Name] != it.Outcome || it.Elevated {
			t.Errorf("result item %+v", it)
		}
	}
	if err := pkgrequest.ValidateReport(got.Report(), nil); err != nil {
		t.Fatalf("the final record does not report: %v", err)
	}
}

// Exit codes as the report's: 1 when an install failed (failed
// install_failed), 130 for Ctrl-C during the run (failed interrupted).
func TestApproveExitCodes(t *testing.T) {
	t.Run("an install failed", func(t *testing.T) {
		p := newPendingWorld(t)
		r := p.request(namesSpec("jq", "ripgrep"))
		p.r.installExit["brew:jq"] = 1
		p.yes(1)
		res := p.approve(r.ID)
		if res.code != 1 || res.err.(interface{ Unwrap() error }).Unwrap() != nil {
			t.Fatalf("code %d %v", res.code, res.err)
		}
		got := p.stateOf(r.ID, pkgrequest.StateFailed, pkgrequest.ReasonInstallFailed)
		if got.Result == nil || got.Result.ExitCode != 1 {
			t.Fatalf("result %+v", got.Result)
		}
	})
	t.Run("ctrl-c during the run", func(t *testing.T) {
		p := newPendingWorld(t)
		r := p.request(namesSpec("jq", "ripgrep"))
		p.r.onAttach = func(proc.Spec) {
			if _, a := p.r.counts(); a == 0 {
				p.signal()
			}
		}
		p.yes(1)
		res := p.approve(r.ID)
		if res.code != 130 {
			t.Fatalf("code %d %q\n%s", res.code, res.msg(), res.stderr)
		}
		if _, a := p.r.counts(); a != 1 {
			t.Fatalf("%d installers ran after the interrupt", a)
		}
		got := p.stateOf(r.ID, pkgrequest.StateFailed, pkgrequest.ReasonInterrupted)
		if got.Result == nil || got.Result.ExitCode != 130 || got.ApprovedAt.IsZero() {
			t.Fatalf("record %+v", got)
		}
		if err := pkgrequest.ValidateReport(got.Report(), nil); err != nil {
			t.Fatalf("the final record does not report: %v", err)
		}
	})
}

// Group 6: as root, under sudo, or in an elevated Windows terminal the
// approval is refused before anything is planned; the request still waits.
// The Unix text names sudo; the Windows text says requests never run as
// administrator and points choco items to `envmgr packages install` in an
// elevated terminal.
func TestApproveRefusedWhenPrivileged(t *testing.T) {
	for _, tc := range []struct {
		name    string
		machine platform.Machine
		want    []string
	}{
		{name: "root", machine: platform.Machine{OS: "linux", Arch: "amd64", Distro: ubuntu.Distro, Privilege: platform.Privilege{Root: true}},
			want: []string{"not as root or with sudo", "envmgr asks for sudo itself"}},
		{name: "sudo", machine: platform.Machine{OS: "linux", Arch: "amd64", Distro: ubuntu.Distro, Privilege: platform.Privilege{Root: true, SudoUser: "ana"}},
			want: []string{"not as root or with sudo", "envmgr asks for sudo itself"}},
		{name: "elevated windows", machine: winElev,
			want: []string{"normal (not elevated) terminal", "never run as administrator", "choco items", "run `envmgr packages install` in an elevated terminal"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPendingWorld(t)
			r := p.request(namesSpec("jq"))
			p.r.queries = nil
			before := p.storeBytes()
			p.machine = tc.machine
			res := p.approve(r.ID)
			if res.code != 2 {
				t.Fatalf("code %d %q", res.code, res.msg())
			}
			for _, w := range tc.want {
				if !strings.Contains(res.msg(), w) {
					t.Errorf("message %q lacks %q", res.msg(), w)
				}
			}
			p.noProgram(tc.name)
			if len(p.asked) != 0 || !bytes.Equal(before, p.storeBytes()) {
				t.Fatal("the request was changed or a question asked")
			}
			p.stateOf(r.ID, pkgrequest.StateAwaitingApproval, "")
		})
	}
}

// Group 11: the hub-acknowledgement rule (decision 13): a plan the parent
// has not taken yet is refused with its message, nothing planned or run.
func TestApproveNeedsThePlanAcknowledged(t *testing.T) {
	p := newPendingWorld(t)
	pl := p.plan(namesSpec("jq"))
	rec := p.record(namesSpec("jq"), &pl)
	rec.ReportedRev = 1 // the parent has the planning report only
	p.put(rec)
	p.r.queries = nil
	res := p.approve(rec.ID)
	if res.code != 2 || !strings.Contains(res.msg(), "the parent has not received this plan yet") {
		t.Fatalf("code %d %q", res.code, res.msg())
	}
	p.noProgram("unacknowledged")
	p.stateOf(rec.ID, pkgrequest.StateAwaitingApproval, "")

	// Once the parent took it, the same request is approved.
	if err := p.store().Update(func(recs []pkgrequest.Record, _ time.Time) ([]pkgrequest.Record, error) {
		recs[indexOf(recs, rec.ID)].ReportedRev = 2
		return recs, nil
	}); err != nil {
		t.Fatal(err)
	}
	p.yes(1)
	if res := p.approve(rec.ID); res.code != 0 {
		t.Fatalf("acknowledged: %d %q", res.code, res.msg())
	}
}

// Section 5 step 4: only a waiting request is approved: a planning one, an
// ended one and an expired one are refused with their reason.
func TestApproveOnlyAWaitingRequest(t *testing.T) {
	p := newPendingWorld(t)
	planning := p.put(p.record(namesSpec("jq"), nil))
	if res := p.approve(planning.ID); res.code != 2 || !strings.Contains(res.msg(), "still making the plan") {
		t.Fatalf("planning: %d %q", res.code, res.msg())
	}
	r := p.request(namesSpec("ripgrep"))
	p.advance(pkgrequest.Expiry)
	res := p.approve(r.ID)
	if res.code != 2 || !strings.Contains(res.msg(), "expired") {
		t.Fatalf("expired: %d %q", res.code, res.msg())
	}
	p.stateOf(r.ID, pkgrequest.StateExpired, "")
	if res := p.approve(r.ID); res.code != 2 || !strings.Contains(res.msg(), "has ended (expired") {
		t.Fatalf("again: %d %q", res.code, res.msg())
	}
	if res := p.approve("0123456789abcdef0123456789abcdef"); res.code != 1 || !strings.Contains(res.msg(), "no package request") {
		t.Fatalf("unknown: %d %q", res.code, res.msg())
	}
	p.noInstaller("not waiting")
}

// Group 11: `agent deny packages` and `join --force` before step 4 (a test
// hook right after the run lock) and during the question: nothing is
// installed; before step 4 the approval stops with the reason, during the
// question the step 10 check refuses, and the request ends in that state.
func TestApproveGrantAndBindingChanges(t *testing.T) {
	deny := func(p *pendingWorld) {
		p.saveBinding(false)
		if _, err := p.store().CancelOpen(pkgrequest.ReasonGrantRemoved); err != nil {
			p.t.Fatal(err)
		}
	}
	denyHalf := func(p *pendingWorld) { p.saveBinding(false) } // the allowance gone, the cancel not yet
	join := func(p *pendingWorld) { p.bind("other hub", true) }
	cancel := func(p *pendingWorld) {
		err := p.store().Update(func(recs []pkgrequest.Record, now time.Time) ([]pkgrequest.Record, error) {
			for i := range recs {
				if recs[i].State == pkgrequest.StateAwaitingApproval {
					closeAs(&recs[i], pkgrequest.StateCancelled, pkgrequest.ReasonByParent, now)
				}
			}
			return recs, nil
		})
		if err != nil {
			p.t.Fatal(err)
		}
	}
	expire := func(p *pendingWorld) { p.advance(pkgrequest.Expiry) }
	for _, tc := range []struct {
		name          string
		change        func(p *pendingWorld)
		state, reason string
		want          string
	}{
		{"deny", deny, pkgrequest.StateCancelled, pkgrequest.ReasonGrantRemoved, pkgrequest.ErrorText(pkgrequest.ReasonGrantRemoved)},
		{"deny, allowance only", denyHalf, pkgrequest.StateAwaitingApproval, "", "no longer allowed on this machine"},
		{"join --force", join, pkgrequest.StateCancelled, pkgrequest.ReasonBindingChanged, pkgrequest.ErrorText(pkgrequest.ReasonBindingChanged)},
		{"cancel from the parent", cancel, pkgrequest.StateCancelled, pkgrequest.ReasonByParent, pkgrequest.ErrorText(pkgrequest.ReasonByParent)},
		{"expiry", expire, pkgrequest.StateExpired, "", "expired"},
	} {
		for _, when := range []string{"before step 4", "during the question"} {
			t.Run(tc.name+" "+when, func(t *testing.T) {
				p := newPendingWorld(t)
				r := p.request(namesSpec("jq"))
				if when == "before step 4" {
					p.afterRunLock = func() { tc.change(p) }
				} else {
					p.confirmHook = func(gocontext.Context) (bool, error) { tc.change(p); return true, nil }
				}
				res := p.approve(r.ID)
				if res.code != 2 || !strings.Contains(res.msg(), tc.want) || !strings.Contains(res.msg(), "nothing was run") {
					t.Fatalf("code %d %q, want %q", res.code, res.msg(), tc.want)
				}
				p.noInstaller(tc.name)
				if when == "before step 4" && len(p.asked) != 0 {
					t.Fatalf("asked %q", p.asked)
				}
				p.stateOf(r.ID, tc.state, tc.reason)
			})
		}
	}
}

// Group 11: the run lock. Busy for an instant (a store sweep's probe) it is
// retried and the approval goes on; held by another approval it is refused
// with "another approval is running on this machine", nothing planned. While
// installing the lock is held, and the request already running with
// approvedAt; it is free once the final state is stored.
func TestApproveRunLock(t *testing.T) {
	t.Run("busy for an instant", func(t *testing.T) {
		p := newPendingWorld(t)
		r := p.request(namesSpec("jq"))
		unlock, err := filelock.TryLock(filepath.Join(p.dir, pkgrequest.RunLockFile))
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(150*time.Millisecond, unlock)
		p.yes(1)
		if res := p.approve(r.ID); res.code != 0 {
			t.Fatalf("code %d %q", res.code, res.msg())
		}
		p.stateOf(r.ID, pkgrequest.StateFinished, "")
	})
	t.Run("held by another approval", func(t *testing.T) {
		p := newPendingWorld(t)
		r := p.request(namesSpec("jq"))
		p.r.queries = nil
		unlock, err := filelock.TryLock(filepath.Join(p.dir, pkgrequest.RunLockFile))
		if err != nil {
			t.Fatal(err)
		}
		defer unlock()
		p.runLockWait = 200 * time.Millisecond
		res := p.approve(r.ID)
		if res.code != 2 || !strings.Contains(res.msg(), "another approval is running on this machine") {
			t.Fatalf("code %d %q", res.code, res.msg())
		}
		p.noProgram("lock held")
		p.stateOf(r.ID, pkgrequest.StateAwaitingApproval, "")
	})
	t.Run("held until the end", func(t *testing.T) {
		p := newPendingWorld(t)
		r := p.request(namesSpec("jq"))
		var heldWhileRunning bool
		var state string
		p.r.onAttach = func(proc.Spec) {
			unlock, err := filelock.TryLock(filepath.Join(p.dir, pkgrequest.RunLockFile))
			heldWhileRunning = errors.Is(err, filelock.ErrBusy)
			if err == nil {
				unlock()
			}
			// A sweep now (any writer) leaves the running request alone.
			if _, err := p.store().CancelOpen(pkgrequest.ReasonGrantRemoved); err != nil {
				t.Error(err)
			}
			state = p.get(r.ID).State
		}
		p.yes(1)
		if res := p.approve(r.ID); res.code != 0 {
			t.Fatalf("code %d %q", res.code, res.msg())
		}
		if !heldWhileRunning || state != pkgrequest.StateRunning {
			t.Fatalf("while installing: lock held %v, state %s", heldWhileRunning, state)
		}
		p.stateOf(r.ID, pkgrequest.StateFinished, "")
		unlock, err := filelock.TryLock(filepath.Join(p.dir, pkgrequest.RunLockFile))
		if err != nil {
			t.Fatalf("the run lock is still held after the approval: %v", err)
		}
		unlock()
	})
}

// Group 11: the review is, byte for byte, what `packages install` prints for
// the same fakes and request, after a header that names the parent and the
// requester, escaped.
func TestApproveReviewIsTheInstallPreview(t *testing.T) {
	p := newPendingWorld(t)
	p.bind(hostileLabel, true)
	p.withFile(homeFile)
	r := p.request(groupsSpec("base"))

	inst := p.install("--group", "base") // Enter: no
	if inst.code != 0 || !strings.Contains(inst.stderr, "  Continue? [y/N] ") {
		t.Fatalf("install: %d %q\n%s", inst.code, inst.msg(), inst.stderr)
	}
	preview := before(inst.stderr, "  Continue? [y/N] ")
	if !strings.Contains(preview, "/opt/homebrew/bin/brew install --formula jq") {
		t.Fatalf("install's preview:\n%s", preview)
	}

	res := p.approve(r.ID)                                     // Enter: no, rejected
	header := "Package request from parent \"" + `evil\x1b[2J` // the label, escaped
	if !strings.HasPrefix(res.stderr, header) {
		t.Fatalf("header:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "requested by admin at ") || !strings.Contains(res.stderr, "according to the parent: groups base.\nNothing runs unless you answer yes here.\n") {
		t.Fatalf("header:\n%s", res.stderr)
	}
	if !strings.Contains(res.stderr, "Nothing runs unless you answer yes here.\n"+preview+"  Install these now? [y/N] ") {
		t.Fatalf("the review differs from install's preview.\napprove:\n%s\ninstall:\n%s", res.stderr, preview)
	}
	if strings.ContainsAny(res.stderr, "\x1b\a\r\u202e") || strings.Contains(res.stderr, "\nfake: line") {
		t.Fatalf("the parent's label was printed unescaped: %q", res.stderr)
	}
}

// Group 11: --pause waits for Enter at the end of every outcome, after the
// error is printed (the console the tray opens closes when envmgr exits);
// without --pause nothing waits.
func TestApprovePause(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq"))
	p.terminal = false
	res := p.approve(r.ID, "--pause")
	if res.code != 2 || p.pauses != 1 {
		t.Fatalf("refused: code %d, %d pauses", res.code, p.pauses)
	}
	if i, j := strings.Index(res.stderr, "run this yourself in a terminal"), strings.Index(res.stderr, "PAUSED"); i < 0 || j < i {
		t.Fatalf("the error was not printed before the pause:\n%s", res.stderr)
	}
	if res.err.(interface{ Unwrap() error }).Unwrap() != nil {
		t.Fatalf("the error would be printed again after the pause: %v", res.err)
	}
	p.terminal = true
	p.yes(1)
	res = p.approve(r.ID, "--pause")
	if res.code != 0 || p.pauses != 2 || !strings.HasSuffix(res.stderr, "PAUSED\n") {
		t.Fatalf("installed: code %d, %d pauses\n%s", res.code, p.pauses, res.stderr)
	}
	r2 := p.request(namesSpec("ripgrep"))
	if res := p.approve(r2.ID); p.pauses != 2 || strings.Contains(res.stderr, "PAUSED") {
		t.Fatal("waited without --pause")
	}
}

// Section 5 step 5: the engine's own install lock applies: an approval while
// `packages install` runs is refused, the request still waits.
func TestApproveInstallLockHeld(t *testing.T) {
	p := newPendingWorld(t)
	r := p.request(namesSpec("jq"))
	var second result
	asked := false
	p.r.onAttach = func(proc.Spec) {
		if !asked {
			asked = true
			p.yes(1)
			second = p.approve(r.ID)
		}
	}
	if res := p.install("--yes", "fd"); res.code != 0 {
		t.Fatalf("install: %d %q", res.code, res.msg())
	}
	if second.code != 2 || !strings.Contains(second.msg(), "packages.lock") || !strings.Contains(second.msg(), "the request still waits") {
		t.Fatalf("approve during an install: %d %q", second.code, second.msg())
	}
	p.stateOf(r.ID, pkgrequest.StateAwaitingApproval, "")
	if p.r.installed["brew:jq"] {
		t.Fatal("the approval installed while another install held the lock")
	}
}
