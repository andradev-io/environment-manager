package secrets

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// Process control: these tests start real grandchild processes and check, by
// pid, that they are gone (or still alive) afterwards. Each one registers a
// kill of its grandchild, so none is left behind.

func TestTimeoutKillsTheWholeProcessTree(t *testing.T) {
	modes := []Mode{NeverPrompt}
	if runtime.GOOS == "windows" {
		// On Unix an Interactive read stays in the terminal's group, so only
		// gopass itself is killed (see internal/proc/tree_unix.go).
		modes = append(modes, Interactive)
	}
	for _, mode := range modes {
		t.Run(modeName(mode), func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
			f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{
				Args: passwordArgs("a"), Stdout: "NEVER-RETURNED", SleepMS: 60000,
				Grandchild: "detached", GrandchildSeconds: 60, PIDFile: pidFile,
			})
			g := testGopass()
			g.neverPromptCommandLimit = 2 * time.Second
			g.interactiveCommandLimit = 2 * time.Second

			start := time.Now()
			values, err := g.Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Mode: mode, Env: f.env()})
			elapsed := time.Since(start)

			var refErr *RefError
			if values != nil || !errors.Is(err, ErrTimeout) || !errors.As(err, &refErr) || refErr.Var != "A" {
				t.Fatalf("Read = %v, %v; want ErrTimeout for A", values, err)
			}
			if elapsed > 8*time.Second {
				t.Fatalf("Read took %s", elapsed)
			}
			assertNoValue(t, err, "NEVER-RETURNED")
			grandchild := waitForPID(t, pidFile)
			waitUntilGone(t, grandchild, 10*time.Second)
		})
	}
}

func TestSuccessfulReadLeavesStartedProcessesRunning(t *testing.T) {
	for _, mode := range []Mode{NeverPrompt, Interactive} {
		t.Run(modeName(mode), func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "agent.pid")
			f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{
				Args: passwordArgs("a"), Stdout: "v",
				Grandchild: "detached", GrandchildSeconds: 30, PIDFile: pidFile,
			})

			values, err := testGopass().Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Mode: mode, Env: f.env()})
			if err != nil || values["A"] != "v" {
				t.Fatalf("Read = %v, %v", values, err)
			}
			agent := waitForPID(t, pidFile)
			time.Sleep(300 * time.Millisecond)
			if !processAlive(agent) {
				t.Fatal("a process started by a successful read was killed")
			}
			killProcess(agent)
			waitUntilGone(t, agent, 10*time.Second)
		})
	}
}

func TestWaitDelayStopsAGrandchildHoldingThePipes(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "holder.pid")
	f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{
		Args: passwordArgs("a"), Stdout: "HELD-VALUE",
		Grandchild: "hold-pipes", GrandchildSeconds: 30, PIDFile: pidFile,
	})
	g := testGopass()
	g.waitDelay = 500 * time.Millisecond

	start := time.Now()
	values, err := g.Read(context.Background(), map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Env: f.env()})
	elapsed := time.Since(start)

	if values != nil || !errors.Is(err, ErrReadFailed) || !strings.Contains(err.Error(), "kept its output open") {
		t.Fatalf("Read = %v, %v; want ErrReadFailed", values, err)
	}
	if elapsed > 6*time.Second {
		t.Fatalf("Read took %s; the held pipe was waited on", elapsed)
	}
	assertNoValue(t, err, "HELD-VALUE")
	holder := waitForPID(t, pidFile)
	killProcess(holder)
	waitUntilGone(t, holder, 10*time.Second)
}

func TestBatchBudgetStopsANeverPromptBatch(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "b", "c"),
		fakeRule{Args: passwordArgs("a"), Stdout: "va", SleepMS: 700},
		fakeRule{Args: passwordArgs("b"), Stdout: "vb", SleepMS: 700},
		fakeRule{Args: passwordArgs("c"), Stdout: "vc", SleepMS: 700},
	)
	g := testGopass()
	g.neverPromptCommandLimit = 5 * time.Second
	g.neverPromptBatchLimit = 1500 * time.Millisecond
	refs := map[string]profile.SecretRef{"A": passwordRef("a"), "B": passwordRef("b"), "C": passwordRef("c")}

	start := time.Now()
	values, err := g.Read(context.Background(), refs, Options{Env: f.env()})
	elapsed := time.Since(start)

	if values != nil || !errors.Is(err, ErrBatchBudget) {
		t.Fatalf("Read = %v, %v; want ErrBatchBudget", values, err)
	}
	if !strings.Contains(err.Error(), "age") || !strings.Contains(err.Error(), "1.5s") {
		t.Fatalf("error %q should give the budget and the age hint", err)
	}
	if !PromptMayHelp(err) || strings.Contains(err.Error(), "envmgr use") {
		t.Fatalf("error %q: a terminal read has no budget (PromptMayHelp), and the provider names no command", err)
	}
	if elapsed > 4*time.Second {
		t.Fatalf("Read took %s", elapsed)
	}
	assertNoValue(t, err, "va", "vb")
}

func TestInteractiveHasNoBatchBudget(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a", "b"),
		fakeRule{Args: passwordArgs("a"), Stdout: "va", SleepMS: 700},
		fakeRule{Args: passwordArgs("b"), Stdout: "vb", SleepMS: 700},
	)
	g := testGopass()
	g.neverPromptBatchLimit = 500 * time.Millisecond
	refs := map[string]profile.SecretRef{"A": passwordRef("a"), "B": passwordRef("b")}
	if _, err := g.Read(context.Background(), refs, Options{Mode: Interactive, Env: f.env()}); err != nil {
		t.Fatal(err)
	}
}

func TestCancelEndsARead(t *testing.T) {
	f := newFake(t, versionRule(goodVersion), listRule("a"), fakeRule{Args: passwordArgs("a"), SleepMS: 30000})
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(500*time.Millisecond, cancel)
	defer timer.Stop()

	start := time.Now()
	values, err := testGopass().Read(ctx, map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Mode: Interactive, Env: f.env()})

	if values != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("Read = %v, %v; want context.Canceled", values, err)
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("Read took %s after cancel", elapsed)
	}
}

// A limit that is already over when exec.Cmd.Start runs makes Start refuse to
// start gopass. That must be reported by its cause, not as a broken install.
// Negative limits expire the contexts before Start, so this is deterministic.
func TestLimitOverBeforeStartIsReportedByItsCause(t *testing.T) {
	const alreadyOver = -time.Second
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	pastDeadline, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(alreadyOver))
	defer cancelDeadline()

	cases := []struct {
		name      string
		ctx       context.Context
		mode      Mode
		configure func(*Gopass)
		want      error
	}{
		{"command limit", context.Background(), NeverPrompt, func(g *Gopass) { g.neverPromptCommandLimit = alreadyOver }, ErrTimeout},
		{"interactive command limit", context.Background(), Interactive, func(g *Gopass) { g.interactiveCommandLimit = alreadyOver }, ErrTimeout},
		{"batch budget", context.Background(), NeverPrompt, func(g *Gopass) { g.neverPromptBatchLimit = alreadyOver }, ErrBatchBudget},
		{"caller cancel", canceled, Interactive, func(*Gopass) {}, context.Canceled},
		{"caller deadline", pastDeadline, NeverPrompt, func(*Gopass) {}, context.DeadlineExceeded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, versionRule(goodVersion), listRule("a"), passwordRule("a", "v"))
			g := testGopass()
			tc.configure(g)

			values, err := g.Read(tc.ctx, map[string]profile.SecretRef{"A": passwordRef("a")}, Options{Mode: tc.mode, Env: f.env()})

			if values != nil || !errors.Is(err, tc.want) || errors.Is(err, ErrStartFailed) {
				t.Fatalf("Read = %v, %v; want %v and not ErrStartFailed", values, err, tc.want)
			}
			if strings.Contains(err.Error(), "check the gopass installation") {
				t.Fatalf("error %q blames the installation", err)
			}
			if calls := f.calls(); len(calls) != 0 {
				t.Fatalf("gopass ran %d times; the limit was over before the first start", len(calls))
			}
		})
	}
}

func TestStartErrorWithALiveContextIsStartFailed(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gopass"+exeSuffix())
	g := testGopass()
	b := g.newBatch(context.Background(), Options{}, missing, nil)
	defer b.finish()

	_, f := b.run([]string{"--version"}, false, maxListingBytes)

	if f == nil || f.cause != ErrStartFailed {
		t.Fatalf("run = %+v; want ErrStartFailed", f)
	}
}

func modeName(m Mode) string {
	if m == Interactive {
		return "interactive"
	}
	return "never-prompt"
}
