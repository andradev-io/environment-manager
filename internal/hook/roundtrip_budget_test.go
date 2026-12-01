package hook

// Done-when 5 of phase 2: a real bash and PowerShell prompt with a hanging
// fake gopass gets its prompt back within the hook budget, the shell keeps
// its profile, and the next prompt starts no process. Reuses the helpers of
// roundtrip_test.go (testBinary, setupHome, cleanEnv, findBash,
// findPowerShell, psQuote).

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
)

// budgetRoundTrip is the hook budget of these tests. The fake gopass has to
// get through three runs and start its grandchild before the budget ends: on a
// busy Windows machine one second was not always enough for that.
const budgetRoundTrip = 3 * time.Second

// promptBound is how long the slow prompt may take: the budget plus one
// second (done-when 1), plus half a second for starting envmgr itself,
// which the bound does not count.
const promptBound = budgetRoundTrip + 1500*time.Millisecond

var (
	fakeOnce  sync.Once
	fakeBuilt resolvetest.FakeGopass
	fakeErr   error
)

// budgetFake builds the fake gopass once, next to the test binary (removed
// by TestMain). Call it before anything changes PATH.
func budgetFake(t *testing.T) resolvetest.FakeGopass {
	t.Helper()
	exe := testBinary(t)
	fakeOnce.Do(func() {
		dir := filepath.Join(filepath.Dir(exe), "fakegopass")
		if fakeErr = os.MkdirAll(dir, 0o700); fakeErr == nil {
			fakeBuilt, fakeErr = resolvetest.Build(dir)
		}
	})
	if fakeErr != nil {
		t.Fatal(fakeErr)
	}
	return fakeBuilt
}

// budgetHome is setupHome plus "prod", whose API_KEY is a gopass reference
// that never answers. It returns the home, the script and the pid file of
// the grandchild the fake starts (it holds gopass's pipes).
func budgetHome(t *testing.T, fake resolvetest.FakeGopass) (string, *resolvetest.Script, string) {
	t.Helper()
	home := setupHome(t)
	st := &profile.Store{Dir: home}
	if err := st.SetVar("prod", "URL", "prodprod"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("prod", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/prod"}); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	script := fake.Use(t, resolvetest.Version(), resolvetest.List("work/prod"),
		resolvetest.Password("work/prod", "NEVER-RETURNED").Hang().WithGrandchild("hold-pipes", pidFile))
	return home, script, pidFile
}

// shellEnv is cleanEnv with the PATH from before fake.Use: the shell starts
// normally and its script switches PATH to the fake alone before the first
// prompt, so no installed gopass can be found.
func shellEnv(path string) []string {
	out := []string{}
	for _, e := range cleanEnv() {
		if k, _, _ := strings.Cut(e, "="); strings.EqualFold(k, "PATH") {
			continue
		}
		out = append(out, e)
	}
	return append(out, "PATH="+path)
}

var elapsedLine = regexp.MustCompile(`(?m)^ELAPSED_(\w+)=(\d+)\r?$`)

// elapsed returns the prompt durations the scripts printed, in microseconds
// (bash) or milliseconds (PowerShell) as named by unit.
func elapsed(out string, unit time.Duration) map[string]time.Duration {
	got := map[string]time.Duration{}
	for _, m := range elapsedLine.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.Atoi(m[2])
		got[m[1]] = time.Duration(n) * unit
	}
	return got
}

// checkBudgetRun checks what both shells must show.
func checkBudgetRun(t *testing.T, out, stderr string, took map[string]time.Duration, wallClock time.Duration, script *resolvetest.Script, pidFile, follow string) {
	t.Helper()
	for _, want := range []string{"1:aa:a\n", "2:aa:a\n", "3:aa:a\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q (the shell must keep profile a):\n%s\nstderr:\n%s", want, out, stderr)
		}
	}
	slow, ok := took["SLOW"]
	if !ok {
		// No sub-second clock in this shell (bash before 5.0): bound the
		// whole run instead, allowing a few seconds for the other commands.
		t.Logf("no in-shell clock; whole run took %s", wallClock)
		if limit := promptBound + 5*time.Second; wallClock > limit {
			t.Fatalf("the run took %s, more than %s", wallClock, limit)
		}
	} else if slow > promptBound {
		t.Fatalf("the prompt with the hanging gopass took %s, more than %s", slow, promptBound)
	}
	t.Logf("prompt durations: %v", took)
	for _, part := range []string{`envmgr: profile "prod" NOT applied (gave up after ` + budgetRoundTrip.String(), `this shell still has "a"`, follow} {
		if !strings.Contains(stderr, part) {
			t.Errorf("stderr misses %q:\n%s", part, stderr)
		}
	}
	if strings.Contains(out+stderr, "NEVER-RETURNED") {
		t.Fatal("a value leaked")
	}
	// One sync attempt (version, ls, show), none at the next prompt.
	if shows := script.Shows(); len(shows) != 1 {
		t.Fatalf("gopass show ran %d times, want once: %+v", len(shows), script.Calls())
	}
	if calls := script.Calls(); len(calls) != 3 {
		t.Fatalf("gopass ran %d times, want 3 (the next prompt starts no process)", len(calls))
	}
	script.AllGone(10 * time.Second)
	pid := resolvetest.ReadPID(t, pidFile, 5*time.Second)
	if pid == 0 {
		t.Fatal("the fake never started its grandchild")
	}
	resolvetest.WaitGone(t, pid, 10*time.Second)
}

func TestRoundTripBashHookBudget(t *testing.T) {
	bash := findBash(t)
	fake := budgetFake(t)
	exe := filepath.ToSlash(testBinary(t))
	origPath := os.Getenv("PATH")
	home, script, pidFile := budgetHome(t, fake)
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	E := q(exe)
	sh := `set -u
export ENVMGR_HOME=` + q(filepath.ToSlash(home)) + `
export ENVMGR_HOOK_TIMEOUT=` + budgetRoundTrip.String() + `
export URL=orig
eval "$(` + E + ` hook bash)"
if command -v cygpath >/dev/null 2>&1; then __fake=$(cygpath -u ` + q(fake.BinDir) + `); else __fake=` + q(fake.BinDir) + `; fi
export PATH="$__fake"
prompt() { eval "$PROMPT_COMMAND"; }
s() { echo "$1:$URL:${ENVMGR_PROFILE-}"; }
now() { local t="${EPOCHREALTIME-}"; printf '%s' "${t/[.,]/}"; }
` + E + ` select a 2>/dev/null; prompt; s 1
` + E + ` select prod 2>/dev/null
t0=$(now); prompt; t1=$(now)
[ -n "$t0" ] && echo "ELAPSED_SLOW=$((t1 - t0))"
s 2
t0=$(now); prompt; t1=$(now)
[ -n "$t0" ] && echo "ELAPSED_NEXT=$((t1 - t0))"
s 3
`
	cmd := exec.Command(bash, "--norc", "--noprofile", "-s")
	cmd.Env = shellEnv(origPath)
	cmd.Stdin = strings.NewReader(sh)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	begin := time.Now()
	if err := cmd.Run(); err != nil {
		t.Fatalf("bash: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	out := strings.ReplaceAll(stdout.String(), "\r\n", "\n")
	checkBudgetRun(t, out, stderr.String(), elapsed(out, time.Microsecond), time.Since(begin), script, pidFile, `Run: eval "$(envmgr follow --shell bash)"`)
}

func TestRoundTripPowerShellHookBudget(t *testing.T) {
	ps := findPowerShell(t)
	fake := budgetFake(t)
	exe := testBinary(t)
	origPath := os.Getenv("PATH")
	home, script, pidFile := budgetHome(t, fake)
	E := psQuote(exe)
	sh := `$ErrorActionPreference = 'Continue'
$env:ENVMGR_HOME = ` + psQuote(home) + `
$env:ENVMGR_HOOK_TIMEOUT = '` + budgetRoundTrip.String() + `'
$env:URL = 'orig'
function global:prompt { 'MYPROMPT> ' }
& ` + E + ` hook powershell | Out-String | Invoke-Expression
$env:PATH = ` + psQuote(fake.BinDir) + `
function s($n) { "${n}:$($env:URL):$($env:ENVMGR_PROFILE)" }
& ` + E + ` select a 2>$null; $null = prompt; s 1
& ` + E + ` select prod 2>$null
$sw = [Diagnostics.Stopwatch]::StartNew(); $null = prompt; "ELAPSED_SLOW=$($sw.ElapsedMilliseconds)"
s 2
$sw = [Diagnostics.Stopwatch]::StartNew(); $null = prompt; "ELAPSED_NEXT=$($sw.ElapsedMilliseconds)"
s 3
`
	u := utf16.Encode([]rune(sh))
	b := make([]byte, 2*len(u))
	for i, r := range u {
		b[2*i], b[2*i+1] = byte(r), byte(r>>8)
	}
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	cmd.Env = shellEnv(origPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	begin := time.Now()
	if err := cmd.Run(); err != nil {
		t.Fatalf("powershell: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	out := strings.ReplaceAll(stdout.String(), "\r\n", "\n")
	errOut := stderr.String()
	if runtime.GOOS == "windows" {
		// Windows PowerShell may wrap a native command's stderr lines.
		errOut = strings.ReplaceAll(errOut, "\r\n", "")
	}
	checkBudgetRun(t, out, errOut, elapsed(out, time.Millisecond), time.Since(begin), script, pidFile, "Run: envmgr follow --shell powershell | Invoke-Expression")
}
