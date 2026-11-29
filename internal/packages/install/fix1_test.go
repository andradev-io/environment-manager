package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/packages"
	"github.com/andradev-io/environment-manager/internal/proc"
)

// hostileWindowsEnv is what any unelevated program of the person can set
// (HKCU\Environment, volatile variables).
var hostileWindowsEnv = []string{
	`ChocolateyInstall=C:\Users\ana\evil`, `PSModulePath=C:\Users\ana\Documents\evilmods`,
	`TEMP=C:\Users\ana\AppData\Local\Temp`, `TMP=C:\Users\ana\AppData\Local\Temp`,
	`ComSpec=C:\Users\ana\evil\cmd.exe`, `ChocolateyToolsLocation=C:\Users\ana\tools`,
	`SystemRoot=C:\Users\ana\fakewin`, `windir=C:\Users\ana\fakewin`, `ProgramData=C:\Users\ana\pd`,
	// CLR and profiler variables load the person's code into a .NET
	// program (choco is one).
	`COR_ENABLE_PROFILING=1`, `COR_PROFILER={00000000-0000-0000-0000-000000000001}`,
	`COR_PROFILER_PATH=C:\Users\ana\evil\profiler.dll`, `COMPlus_ETWEnabled=0`,
	`COMPlus_DbgJITDebugLaunchSetting=1`, `DOTNET_STARTUP_HOOKS=C:\Users\ana\evil\hook.dll`,
	`CORECLR_ENABLE_PROFILING=1`, `CORECLR_PROFILER_PATH=C:\Users\ana\evil\p.dll`,
}

// clrPrefixes are the variable names that must never reach choco.
var clrPrefixes = []string{"COR_", "CORECLR_", "COMPLUS_", "DOTNET_"}

// B1: choco runs as administrator, so every choco program (the queries of
// Prepare, the re-check, the install and the verification) gets envmgr's
// fixed environment, with its own working folder as TEMP, and nothing of the
// person's.
func TestChocoGetsAFixedEnvironment(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	w.svc.Environ = append(w.svc.Environ, hostileWindowsEnv...)
	w.svc.Environ[0] = `Path=C:\Users\ana\bin;C:\Windows\System32`
	rep := w.run(w.prepare(winRequest(w), Options{AcceptAgreements: true}))
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != Installed {
		t.Fatalf("ripgrep %+v", it)
	}
	var chocoSpecs []proc.Spec
	for _, s := range append(append([]proc.Spec(nil), w.m.queries...), w.m.attachs...) {
		if strings.EqualFold(s.Path, `C:\ProgramData\chocolatey\bin\choco.exe`) {
			chocoSpecs = append(chocoSpecs, s)
		}
	}
	// Prepare's query of ripgrep, the queries of jq and git (another
	// manager's source), the re-check, the install and the verification.
	if len(chocoSpecs) < 4 {
		t.Fatalf("%d choco programs", len(chocoSpecs))
	}
	kinds := map[string]int{}
	for _, s := range chocoSpecs {
		kinds[s.Args[0]]++
	}
	if kinds["list"] < 3 || kinds["install"] != 1 {
		t.Errorf("choco programs checked: %v (want queries and the install)", kinds)
	}
	for _, s := range chocoSpecs {
		install := ""
		for _, e := range s.Env {
			name, value, _ := strings.Cut(e, "=")
			up := strings.ToUpper(name)
			for _, pre := range clrPrefixes {
				if strings.HasPrefix(up, pre) {
					t.Errorf("choco %q got %s", s.Args, e)
				}
			}
			if up == "CHOCOLATEYINSTALL" {
				install = value
			}
		}
		if install != `C:\ProgramData\chocolatey` {
			t.Errorf("choco %q: ChocolateyInstall is %q", s.Args, install)
		}
		want, err := chocoEnv(testDirs, s.Dir)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(s.Env, want) {
			t.Errorf("choco %q got the environment\n%s\nwant\n%s", s.Args, strings.Join(s.Env, "\n"), strings.Join(want, "\n"))
		}
		for _, e := range s.Env {
			if strings.Contains(strings.ToLower(e), `\users\ana`) {
				t.Errorf("choco got the person's %s", e)
			}
		}
		if !slices.Contains(s.Env, "TEMP="+s.Dir) || !slices.Contains(s.Env, "TMP="+s.Dir) {
			t.Errorf("choco's TEMP is not its own working folder %s", s.Dir)
		}
	}
}

// In a normal terminal choco is only queried (it needs an elevated one to
// install); its queries get the same fixed environment.
func TestChocoQueriesInANormalTerminalGetTheFixedEnvironment(t *testing.T) {
	w := winWorld(t, winMachine)
	w.svc.Environ = append(w.svc.Environ, hostileWindowsEnv...)
	w.prepare(winRequest(w), Options{PlanOnly: true})
	n := 0
	for _, s := range w.m.queries {
		if !strings.EqualFold(s.Path, `C:\ProgramData\chocolatey\bin\choco.exe`) {
			continue
		}
		n++
		want, _ := chocoEnv(testDirs, s.Dir)
		if !slices.Equal(s.Env, want) {
			t.Errorf("choco query got\n%s", strings.Join(s.Env, "\n"))
		}
	}
	if n == 0 {
		t.Fatal("choco was not queried")
	}
}

// The exact choco environment.
func TestChocoEnvironmentList(t *testing.T) {
	got, err := chocoEnv(testDirs, `C:\Windows\Temp\envmgr-admin-1`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		`ALLUSERSPROFILE=C:\ProgramData`,
		`ChocolateyInstall=C:\ProgramData\chocolatey`,
		`ComSpec=C:\Windows\System32\cmd.exe`,
		`OS=Windows_NT`,
		`PATH=C:\Windows\System32;C:\Windows;C:\Windows\System32\Wbem;C:\Windows\System32\WindowsPowerShell\v1.0\;C:\ProgramData\chocolatey\bin`,
		`PATHEXT=.COM;.EXE;.BAT;.CMD;.VBS;.VBE;.JS;.JSE;.WSF;.WSH;.MSC`,
		`PSModulePath=C:\Program Files\WindowsPowerShell\Modules;C:\Windows\System32\WindowsPowerShell\v1.0\Modules`,
		`ProgramData=C:\ProgramData`,
		`ProgramFiles=C:\Program Files`,
		`ProgramFiles(x86)=C:\Program Files (x86)`,
		`ProgramW6432=C:\Program Files`,
		`SystemDrive=C:`,
		`SystemRoot=C:\Windows`,
		`TEMP=C:\Windows\Temp\envmgr-admin-1`,
		`TMP=C:\Windows\Temp\envmgr-admin-1`,
		`windir=C:\Windows`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s", strings.Join(got, "\n"))
	}
	for _, bad := range []winDirs{
		{SystemRoot: `%SystemDrive%\Windows`, ProgramFiles: `C:\Program Files`},
		{SystemRoot: `\\server\share\Windows`, ProgramFiles: `C:\Program Files`},
		{SystemRoot: `C:\Windows`, ProgramFiles: ""},
	} {
		if _, err := chocoEnv(bad, `C:\t`); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if _, err := chocoEnv(testDirs, `C:\Users\a"b`); err == nil {
		t.Error("an odd working folder accepted")
	}
}

// Without the system folders choco runs nothing (not even a query).
func TestChocoWithoutSystemFoldersRunsNothing(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	w.host.testWinDirs = func() (winDirs, error) { return winDirs{}, errNoWinDirs }
	p := w.prepare(winRequest(w), Options{AcceptAgreements: true})
	if queried(w.m, "choco") {
		t.Error("choco was queried")
	}
	if it := itemOf(t, p.Items(), "ripgrep"); it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "environment") {
		t.Errorf("%+v", it)
	}
}

// With --allow-elevated the person's user-writable managers run as
// administrator by design (marked): they keep the cleaned environment.
func TestAllowElevatedManagersKeepTheCleanedEnvironment(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	w.run(w.prepare(winRequest(w), Options{AllowElevated: true}))
	for _, s := range w.m.attachs {
		if strings.HasSuffix(s.Path, `\winget.exe`) && !slices.Contains(s.Env, `USERPROFILE=C:\Users\ana`) {
			t.Errorf("winget got %q", s.Env)
		}
	}
}

// scoop runs only the system's Windows PowerShell, whatever SystemRoot the
// environment says.
func TestScoopRunsOnlyTheSystemsPowerShell(t *testing.T) {
	w := winWorld(t, winMachine)
	w.svc.Environ = append(w.svc.Environ, `SystemRoot=C:\Users\ana\fakewin`)
	p := w.prepare(w.file("version: 1\ngroups:\n  g:\n    - git: {via: scoop}\n", "g"), Options{})
	if len(p.Steps()) != 0 {
		t.Fatalf("steps %q", argvs(p))
	}
	if it := itemOf(t, p.Items(), "git"); it.Outcome != Failed || !strings.Contains(it.Reason, "not the system's Windows PowerShell") {
		t.Errorf("%+v", it)
	}
}

// M1: in an elevated Windows run every working folder, the queries' too, is
// the admin-only kind; in a normal terminal none is.
func TestElevatedRunsUseAdminOnlyFoldersForQueries(t *testing.T) {
	for _, el := range []bool{true, false} {
		m := winMachine
		if el {
			m = elevated(winMachine)
		}
		w := winWorld(t, m)
		w.run(w.prepare(winRequest(w), Options{AllowElevated: true}))
		if len(w.elevatedDirs) == 0 {
			t.Fatal("no working folder made")
		}
		for i, e := range w.elevatedDirs {
			if e != el {
				t.Errorf("elevated=%v: folder %s made with elevated=%v", el, w.workDirs[i], e)
			}
		}
		for _, q := range w.m.queries {
			if el && !strings.HasPrefix(q.Dir, `C:\Windows\Temp\envmgr-admin-`) {
				t.Errorf("an elevated query ran in %s", q.Dir)
			}
		}
	}
}

// M2: a Prepared that no longer holds its lock runs nothing.
func TestRunWithoutTheLockRunsNothing(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq"), Options{})
	p.Close()
	rep := w.run(p)
	if len(w.m.attachs) != 0 || rep.ExitCode() != exitcode.NeedsPerson {
		t.Errorf("ran %q exit %d", attached(w.m), rep.ExitCode())
	}
	if it := itemOf(t, rep.Items, "jq"); it.Outcome != NotRun {
		t.Errorf("%+v", it)
	}
	// Losing the lock some other way (the field gone) is refused too.
	p2 := w.prepare(names("jq"), Options{})
	p2.lock.release()
	p2.lock = nil
	if rep := w.run(p2); len(w.m.attachs) != 0 || !strings.Contains(itemOf(t, rep.Items, "jq").Reason, "lock") {
		t.Errorf("ran without the lock: %q %+v", attached(w.m), rep.Items)
	}
}

// M2: Close while an installer runs keeps the lock until Run returns.
func TestCloseDuringRunKeepsTheLock(t *testing.T) {
	w := debianWorld(t)
	p := w.prepare(names("jq", "ripgrep"), Options{})
	heldDuring := []bool{}
	w.m.onAttach = func(s proc.Spec) {
		if slices.Contains(s.Args, "jq") {
			p.Close()
		}
		if slices.Contains(s.Args, "jq") || slices.Contains(s.Args, "ripgrep") {
			l, err := takeLock(w.home)
			heldDuring = append(heldDuring, errors.Is(err, ErrLocked))
			l.release()
		}
	}
	rep := w.run(p)
	if !slices.Equal(heldDuring, []bool{true, true}) {
		t.Errorf("the lock was free while an installer ran: %v", heldDuring)
	}
	if itemOf(t, rep.Items, "ripgrep").Outcome != Installed {
		t.Errorf("%+v", rep.Items)
	}
	l, err := takeLock(w.home)
	if err != nil {
		t.Fatalf("the lock was not released after Run: %v", err)
	}
	l.release()
}

// m1: a relative envmgr home is refused (exit 2) before anything.
func TestRelativeHomeIsRefused(t *testing.T) {
	w := debianWorld(t)
	w.svc.HomeDir = filepath.Join("rel", "home")
	_, err := w.host.Prepare(context.Background(), w.svc, names("jq"), Options{})
	if ErrorCode(err) != exitcode.Refused {
		t.Errorf("err %v", err)
	}
	if len(w.m.queries) != 0 {
		t.Error("queries ran")
	}
	w.svc.HomeDir = ""
	w.svc.Environ = append(w.svc.Environ, "ENVMGR_HOME=rel")
	if _, err := w.host.Prepare(context.Background(), w.svc, names("jq"), Options{}); ErrorCode(err) != exitcode.Refused {
		t.Errorf("ENVMGR_HOME=rel: %v", err)
	}
}

// m2: the id --plan --yes prints is the one --expect-plan compares, so an
// unapproved entry ends as "not approved" (exit 3), never as a changed plan,
// and nothing runs.
func TestPlanYesIDMatchesExpectPlanWithUnapprovedEntries(t *testing.T) {
	w, f := repoWorld(t)
	approve(t, w, repoReq(f, "base"))
	plan := w.prepare(repoReq(f, "base", "dev"), Options{Unattended: true, PlanOnly: true})
	if it := itemOf(t, plan.Items(), "git"); it.Outcome != NeedsPerson {
		t.Fatalf("--plan --yes: git %+v", it)
	}
	p, err := w.host.Prepare(context.Background(), w.svc, repoReq(f, "base", "dev"), Options{Unattended: true, ExpectPlan: plan.ID()})
	if err != nil {
		t.Fatalf("--expect-plan with the --plan --yes id: %v", err)
	}
	defer p.Close()
	rep := p.Run(context.Background(), Terminal{})
	if len(w.m.attachs) != 0 || rep.ExitCode() != exitcode.NeedsPerson {
		t.Errorf("ran %q exit %d", attached(w.m), rep.ExitCode())
	}
	if it := itemOf(t, rep.Items, "git"); !strings.Contains(it.Reason, "approv") {
		t.Errorf("git %+v", it)
	}
	// Once everything is approved the same id runs.
	approve(t, w, repoReq(f, "dev"))
	p2, err := w.host.Prepare(context.Background(), w.svc, repoReq(f, "base", "dev"), Options{Unattended: true, ExpectPlan: plan.ID()})
	if err != nil {
		t.Fatal(err)
	}
	if rep := p2.Run(context.Background(), Terminal{}); len(installedNames(rep)) != 3 {
		t.Errorf("approved run: %+v", rep.Items)
	}
}

// m3: keys must be exact; keys equal ignoring case are refused.
func TestStateKeysAreExact(t *testing.T) {
	for name, doc := range map[string]string{
		"Version":           `{"Version":1,"groups":["a"]}`,
		"GROUPS":            `{"version":1,"GROUPS":["a"]}`,
		"groups and Groups": `{"version":1,"groups":["a"],"Groups":["b"]}`,
	} {
		if _, err := parseGroups([]byte(doc)); err == nil {
			t.Errorf("groups %s: accepted", name)
		}
	}
	good := `{"version":1,"groups":["a"]}`
	if _, err := parseGroups([]byte(good)); err != nil {
		t.Fatal(err)
	}
	hash := strings.Repeat("ab", 32)
	rec := func(path string) string {
		return `"` + path + `":{"sha256":"` + hash + `","approved":"2026-11-29T00:00:00Z","entries":[{"name":"jq","kind":"command","manager":"apt","bucket":"","id":"jq","elevated":true}]}`
	}
	p := strings.ReplaceAll(filepath.Join(t.TempDir(), "p.yaml"), `\`, `\\`)
	base := `{"version":1,"files":{` + rec(p) + `}}`
	if _, err := parseApprovals([]byte(base)); err != nil {
		t.Fatalf("good approvals: %v", err)
	}
	for name, doc := range map[string]string{
		"Files":                 strings.Replace(base, `"files"`, `"Files"`, 1),
		"SHA256":                strings.Replace(base, `"sha256"`, `"SHA256"`, 1),
		"Name":                  strings.Replace(base, `"name"`, `"Name"`, 1),
		"paths equal but case":  `{"version":1,"files":{` + rec(p) + `,` + rec(strings.ToUpper(p)) + `}}`,
		"version twice by case": strings.Replace(base, `"version":1`, `"version":1,"VERSION":1`, 1),
	} {
		if _, err := parseApprovals([]byte(doc)); err == nil {
			t.Errorf("approvals %s: accepted", name)
		}
	}
}

// m4: every lock problem is a refusal (exit 2); a deadline is a failure (1).
func TestLockProblemsAreRefusals(t *testing.T) {
	dir := t.TempDir()
	notDir := filepath.Join(dir, "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := takeLock(notDir); ErrorCode(err) != exitcode.Refused {
		t.Errorf("home is a file: %v", err)
	}
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(filepath.Join(home, LockFile), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := takeLock(home)
	if ErrorCode(err) != exitcode.Refused || errors.Is(err, ErrLocked) {
		t.Errorf("lock is a folder: %v", err)
	}
	if _, err := takeLock(""); ErrorCode(err) != exitcode.Refused {
		t.Errorf("no home: %v", err)
	}
	w := debianWorld(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err = w.host.Prepare(ctx, w.svc, names("jq"), Options{})
	if !errors.Is(err, context.DeadlineExceeded) || ErrorCode(err) != exitcode.Failed {
		t.Errorf("deadline: %v -> %d", err, ErrorCode(err))
	}
}

// m5: choco's folder is judged again before the verification query.
func TestChocoFolderCheckedBeforeVerification(t *testing.T) {
	w := winWorld(t, elevated(winMachine))
	w.m.onAttach = func(s proc.Spec) {
		if slices.Contains(s.Args, "ripgrep") {
			w.chocoErr = errors.New("Users may now change C:\\ProgramData\\chocolatey")
		}
	}
	rep := w.run(w.prepare(winRequest(w), Options{AcceptAgreements: true}))
	log := w.m.eventLog()
	at := strings.Index(log, "install choco ripgrep")
	if at < 0 {
		t.Fatalf("choco did not run:\n%s", log)
	}
	if strings.Contains(log[at:], "query choco") {
		t.Errorf("choco was queried after its folder became untrusted:\n%s", log[at:])
	}
	if it := itemOf(t, rep.Items, "ripgrep"); it.Outcome != NeedsPerson || !strings.Contains(it.Reason, "did not ask choco") {
		t.Errorf("%+v", it)
	}
}

var _ = packages.Request{}
