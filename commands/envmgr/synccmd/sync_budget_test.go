package synccmd_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/commands/envmgr/synccmd"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/internal/selected"
)

// testBudget is the hook budget of these tests; done-when 1 allows one more
// second (process start-up is not counted: the command runs in-process).
const testBudget = time.Second

const bashFollow = `Run: eval "$(envmgr follow --shell bash)"`

// budgetSelection is setupSecretSelection with a 1s hook budget.
func budgetSelection(t *testing.T) {
	t.Helper()
	setupSecretSelection(t)
	t.Setenv(synccmd.EnvHookTimeout, testBudget.String())
	t.Setenv(synccmd.EnvHookResolve, "")
	t.Setenv(configsrc.EnvAPIKey, "")
}

// syncTimed runs `envmgr sync --shell bash` and returns how long it took.
func syncTimed(t *testing.T) (string, string, error, time.Duration) {
	t.Helper()
	begin := time.Now()
	out, errOut, err := execute("sync", "--shell", "bash")
	return out, errOut, err, time.Since(begin)
}

// assertGaveUp checks done-when 1 and 2: on time, empty stdout, an error
// (exit code 1) naming the profile, what the shell still has and the retry.
func assertGaveUp(t *testing.T, out, errOut string, err error, elapsed time.Duration, reason string) {
	t.Helper()
	if limit := testBudget + time.Second; elapsed > limit {
		t.Fatalf("sync took %s, more than %s", elapsed, limit)
	}
	if err == nil || out != "" {
		t.Fatalf("err=%v stdout=%q", err, out)
	}
	msg := err.Error()
	t.Logf("stderr: %s%s", errOut, msg)
	for _, part := range []string{`envmgr: profile "prod" NOT applied (`, reason, `this shell still has "dev"`, bashFollow} {
		if !strings.Contains(msg, part) {
			t.Fatalf("%q missing in %q", part, msg)
		}
	}
	if strings.Contains(msg+errOut, prodSecret) || strings.Contains(msg+errOut, "NEVER-RETURNED") {
		t.Fatal("a value leaked")
	}
}

func hangingPassword(t *testing.T, mode string) (rule resolvetest.Rule, pidFile string) {
	t.Helper()
	rule = resolvetest.Password("work/prod", "NEVER-RETURNED").Hang()
	if mode != "" {
		pidFile = filepath.Join(t.TempDir(), "grandchild.pid")
		rule = rule.WithGrandchild(mode, pidFile)
	}
	return rule, pidFile
}

// Done-when 1 and 2 with a hang in each gopass step, including a grandchild
// that holds gopass's pipes: on time, and no gopass process is left.
func TestSyncGivesUpOnAHangingGopass(t *testing.T) {
	cases := map[string]func(t *testing.T) ([]resolvetest.Rule, string){
		"version": func(t *testing.T) ([]resolvetest.Rule, string) {
			return []resolvetest.Rule{resolvetest.Version().Hang()}, ""
		},
		"ls": func(t *testing.T) ([]resolvetest.Rule, string) {
			return []resolvetest.Rule{resolvetest.Version(), resolvetest.List("work/prod").Hang()}, ""
		},
		"show": func(t *testing.T) ([]resolvetest.Rule, string) {
			r, _ := hangingPassword(t, "")
			return []resolvetest.Rule{resolvetest.Version(), resolvetest.List("work/prod"), r}, ""
		},
		"grandchild holding the pipes": func(t *testing.T) ([]resolvetest.Rule, string) {
			r, pidFile := hangingPassword(t, "hold-pipes")
			return []resolvetest.Rule{resolvetest.Version(), resolvetest.List("work/prod"), r}, pidFile
		},
		"detached grandchild": func(t *testing.T) ([]resolvetest.Rule, string) {
			r, pidFile := hangingPassword(t, "detached")
			return []resolvetest.Rule{resolvetest.Version(), resolvetest.List("work/prod"), r}, pidFile
		},
	}
	for name, rules := range cases {
		t.Run(name, func(t *testing.T) {
			budgetSelection(t)
			rs, pidFile := rules(t)
			script := fakeGopass.Use(t, rs...)
			out, errOut, err, elapsed := syncTimed(t)
			assertGaveUp(t, out, errOut, err, elapsed, "gave up after 1s")
			if len(script.Calls()) == 0 {
				t.Fatal("gopass never ran")
			}
			for _, c := range script.Calls() {
				if !c.NeverPrompt() {
					t.Fatalf("sync prompted: %v", c.Args)
				}
			}
			script.AllGone(10 * time.Second)
			if pidFile != "" {
				pid := resolvetest.ReadPID(t, pidFile, 5*time.Second)
				if pid == 0 {
					t.Fatal("the fake never started its grandchild")
				}
				resolvetest.WaitGone(t, pid, 10*time.Second)
			}
		})
	}
}

// selectRemoteProd gives "prod" a config-server source at server.
func selectRemoteProd(t *testing.T, server string) {
	t.Helper()
	t.Setenv(configsrc.EnvTrustedServers, server) // the test key may go to this server
	st := &profile.Store{Dir: os.Getenv("ENVMGR_HOME")}
	p, err := st.Get("prod")
	if err != nil {
		t.Fatal(err)
	}
	p.Source = &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "prod"}
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
}

// hangingServer never answers until the client gives up; hits counts requests.
func hangingServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	t.Setenv(configsrc.EnvTimeout, "60s") // only the hook budget may end it
	var hits atomic.Int32
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(stop) })
	norm, err := configsrc.NormalizeServer(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return norm, &hits
}

func TestSyncGivesUpOnAHangingConfigServer(t *testing.T) {
	budgetSelection(t)
	server, hits := hangingServer(t)
	selectRemoteProd(t, server)
	t.Setenv(configsrc.EnvAPIKey, "test-key")
	script := fakeGopass.Use(t)
	out, errOut, err, elapsed := syncTimed(t)
	assertGaveUp(t, out, errOut, err, elapsed, "gave up after 1s")
	if hits.Load() == 0 {
		t.Fatal("the server was never asked")
	}
	if len(script.Calls()) != 0 {
		t.Fatal("gopass ran although the remote part failed")
	}
	if strings.Contains(err.Error()+errOut, "test-key") {
		t.Fatal("the API key leaked")
	}
}

// A key store that never answers and ignores the context (a locked Linux
// Secret Service waiting on its dialog).
func TestSyncGivesUpOnAHungKeyLookup(t *testing.T) {
	budgetSelection(t)
	selectRemoteProd(t, "http://127.0.0.1:1")
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	defer synccmd.SetSelectorHookForTest(func(s *selected.Selector) {
		s.Resolver.Key = func(string, string, string) (string, string, error) {
			<-release
			return "", "", configsrc.ErrNoKey
		}
	})()
	script := fakeGopass.Use(t)
	out, errOut, err, elapsed := syncTimed(t)
	assertGaveUp(t, out, errOut, err, elapsed, "gave up after 1s")
	if !strings.Contains(err.Error(), configsrc.EnvAPIKey) {
		t.Fatalf("no hint at %s: %v", configsrc.EnvAPIKey, err)
	}
	if len(script.Calls()) != 0 {
		t.Fatal("gopass ran")
	}
}

// ignoringProvider never returns until the test ends, whatever its context
// says: only the watchdog can end the sync.
type ignoringProvider struct{ release chan struct{} }

func (p ignoringProvider) Name() string { return profile.ProviderGopass }

func (p ignoringProvider) Read(context.Context, map[string]profile.SecretRef, secrets.Options) (map[string]string, error) {
	<-p.release
	return map[string]string{"API_KEY": prodSecret}, nil
}

func TestWatchdogEndsWorkThatIgnoresItsContext(t *testing.T) {
	budgetSelection(t)
	release := make(chan struct{})
	defer synccmd.SetSelectorHookForTest(func(s *selected.Selector) {
		s.Resolver.Secrets = ignoringProvider{release: release}
	})()
	out, errOut, err, elapsed := syncTimed(t)
	// A late result must never print code: release the provider after the
	// command gave up.
	close(release)
	assertGaveUp(t, out, errOut, err, elapsed, "gave up after 1s: reading it did not finish in time")
	if elapsed < testBudget {
		t.Fatalf("gave up before the budget: %s", elapsed)
	}
}

// Done-when 4: off never starts gopass, contacts no config server and reads
// no key store; the message says so at once.
func TestHookResolveOffReadsNothing(t *testing.T) {
	for _, withSource := range []bool{false, true} {
		name := "references"
		if withSource {
			name = "config server"
		}
		t.Run(name, func(t *testing.T) {
			budgetSelection(t)
			t.Setenv(synccmd.EnvHookResolve, "off")
			var hits *atomic.Int32
			if withSource {
				var server string
				server, hits = hangingServer(t)
				selectRemoteProd(t, server)
			}
			var keyCalls atomic.Int32
			defer synccmd.SetSelectorHookForTest(func(s *selected.Selector) {
				s.Resolver.Key = func(string, string, string) (string, string, error) {
					keyCalls.Add(1)
					return "k", "test", nil
				}
			})()
			script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Password("work/prod", prodSecret))
			out, errOut, err, elapsed := syncTimed(t)
			assertGaveUp(t, out, errOut, err, elapsed, "ENVMGR_HOOK_RESOLVE=off")
			if elapsed > 500*time.Millisecond {
				t.Fatalf("took %s; off must answer at once", elapsed)
			}
			if len(script.Calls()) != 0 || keyCalls.Load() != 0 || (hits != nil && hits.Load() != 0) {
				t.Fatalf("read something: gopass %d, key %d", len(script.Calls()), keyCalls.Load())
			}
			if strings.Contains(errOut, "reading profile") {
				t.Fatalf("progress line with off: %q", errOut)
			}
		})
	}
}

func TestHookResolveOffStillAppliesPlainProfiles(t *testing.T) {
	setup(t)
	t.Setenv(synccmd.EnvHookResolve, "off")
	if _, _, err := execute("select", "a"); err != nil {
		t.Fatal(err)
	}
	out, _, err := execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export URL='aa'") {
		t.Fatalf("%v %q", err, out)
	}
}

// Done-when 3: one progress line when the read takes more than 1s, none
// when it is fast; the value is never on stderr.
func TestSyncProgressLineOnlyWhenSlow(t *testing.T) {
	budgetSelection(t)
	t.Setenv(synccmd.EnvHookTimeout, "6s")
	slow := resolvetest.Password("work/prod", prodSecret)
	slow.SleepMS = 1600
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), slow)
	out, errOut, err := execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_KEY='"+prodSecret+"'") {
		t.Fatalf("sync: %v %q", err, out)
	}
	const line = `envmgr: reading profile "prod" for this shell (never prompts, gives up after 6s; Ctrl-C skips)`
	if strings.Count(errOut, line) != 1 || strings.Contains(errOut, prodSecret) {
		t.Fatalf("stderr %q", errOut)
	}
	if strings.Contains(out, "reading profile") {
		t.Fatal("progress on stdout")
	}

	budgetSelection(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Password("work/prod", prodSecret))
	out, errOut, err = execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_KEY=") || strings.Contains(errOut, "reading profile") {
		t.Fatalf("fast sync: %v stderr %q", err, errOut)
	}
}

func TestHookSettings(t *testing.T) {
	cases := []struct {
		timeout, resolve string
		budget           time.Duration
		on               bool
		warn             string
	}{
		{"", "", 5 * time.Second, true, ""},
		{"3s", "on", 3 * time.Second, true, ""},
		{" 2500ms ", "OFF", 2500 * time.Millisecond, false, ""},
		{"1s", "0", time.Second, false, ""},
		{"15s", "false", 15 * time.Second, false, ""},
		{"0", "", 5 * time.Second, true, `ENVMGR_HOOK_TIMEOUT="0" is not a positive duration`},
		{"-2s", "", 5 * time.Second, true, "is not a positive duration"},
		{"abc", "", 5 * time.Second, true, `ENVMGR_HOOK_TIMEOUT="abc" is not a positive duration such as 5s; using 5s`},
		{"5", "", 5 * time.Second, true, "is not a positive duration"},
		{"500ms", "", time.Second, true, "is below 1s; using 1s"},
		{"10m", "", 15 * time.Second, true, `ENVMGR_HOOK_TIMEOUT="10m" is above 15s; using 15s`},
		{"", "maybe", 5 * time.Second, true, `ENVMGR_HOOK_RESOLVE="maybe" is not on or off; using on`},
	}
	for _, c := range cases {
		budget, on, warnings := synccmd.HookSettingsForTest(map[string]string{synccmd.EnvHookTimeout: c.timeout, synccmd.EnvHookResolve: c.resolve})
		joined := strings.Join(warnings, "\n")
		if budget != c.budget || on != c.on || (c.warn == "") != (joined == "") || !strings.Contains(joined, c.warn) {
			t.Errorf("%q/%q: budget %s on %v warnings %q", c.timeout, c.resolve, budget, on, joined)
		}
		for _, w := range warnings {
			if !strings.HasPrefix(w, "envmgr: warning: ") {
				t.Errorf("warning %q", w)
			}
		}
	}
}

// An invalid setting warns on stderr and sync still works with the default.
func TestInvalidHookTimeoutWarnsAndUsesTheDefault(t *testing.T) {
	budgetSelection(t)
	t.Setenv(synccmd.EnvHookTimeout, "abc")
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Password("work/prod", prodSecret))
	out, errOut, err := execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_KEY=") || !strings.Contains(errOut, `envmgr: warning: ENVMGR_HOOK_TIMEOUT="abc"`) {
		t.Fatalf("%v out=%q stderr=%q", err, out, errOut)
	}
	if strings.Contains(out, "warning") {
		t.Fatal("warning on stdout")
	}
}

// follow is not bounded by the hook budget (interactive, user-started).
func TestFollowIgnoresTheHookBudget(t *testing.T) {
	budgetSelection(t)
	slow := resolvetest.Password("work/prod", prodSecret)
	slow.SleepMS = 1500
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), slow)
	out, _, err := execute("follow", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_KEY=") {
		t.Fatalf("follow: %v %q", err, out)
	}
}
