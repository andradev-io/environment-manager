package agent

import (
	"bytes"
	ctx "context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/hosts"
	remote "github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// newRoot attaches `agent` to a bare root, the way the binary does.
func newRoot() *cobra.Command {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	return root
}

// execute runs args against a fresh root and returns stdout, stderr and the
// error. Nothing real runs through it: `agent service install`, `uninstall`
// and `status` run here only with a service.FakeManager swapped in (see
// fakeServiceManager), never against a real service; other tests run only the
// help and unknown-subcommand paths.
func execute(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	root := newRoot()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

// Every command under `agent` must be attached to it. The service group is
// built by hand, and a group that is only returned is unreachable: `envmgr
// agent service install` then resolves to `agent` itself.
func TestAgentCommandsReachable(t *testing.T) {
	root := newRoot()
	for _, path := range [][]string{
		{"agent", "run"},
		{"agent", "status"},
		{"agent", "leave"},
		{"agent", "allow"},
		{"agent", "deny"},
		{"agent", "service"},
		{"agent", "service", "install"},
		{"agent", "service", "uninstall"},
		{"agent", "service", "status"},
	} {
		// Find only resolves the command; nothing runs.
		found, rest, err := root.Find(path)
		if err != nil {
			t.Fatalf("%v: %v", path, err)
		}
		if want := "envmgr " + strings.Join(path, " "); found.CommandPath() != want || len(rest) != 0 {
			t.Errorf("%v resolves to %q with %q left over, want %q", path, found.CommandPath(), rest, want)
		}
	}
}

// A misspelled service subcommand is an error, never the group's help with
// exit 0 that a script would take for a successful install.
func TestAgentServiceRejectsUnknownSubcommand(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, typo := range []string{"instal", "uninstal", "stauts"} {
		_, _, err := execute(t, "agent", "service", typo)
		if err == nil || !strings.Contains(err.Error(), `unknown command "`+typo+`"`) || !strings.Contains(err.Error(), "envmgr agent service") {
			t.Errorf("agent service %s: %v", typo, err)
		}
	}
	// Without a subcommand the group shows its own help and succeeds.
	out, _, err := execute(t, "agent", "service")
	if err != nil || !strings.Contains(out, "envmgr agent service") || !strings.Contains(out, "install") {
		t.Errorf("agent service help: %v %q", err, out)
	}
}

// stubLoop replaces how RunLoop runs the agent (it records the agent and
// returns at once: no network) and what the privilege detection says.
func stubLoop(t *testing.T, privileged bool) *[]*remote.Agent {
	t.Helper()
	oldRun, oldPriv := runAgent, detectPrivileged
	var got []*remote.Agent
	runAgent = func(_ ctx.Context, a *remote.Agent) error {
		got = append(got, a)
		return nil
	}
	detectPrivileged = func() bool { return privileged }
	t.Cleanup(func() { runAgent, detectPrivileged = oldRun, oldPriv })
	return &got
}

// RunLoop, as `envmgr join` calls it, gives the agent the folder its
// binding was saved in (BindingDir: without it every dotfiles job is
// refused) and the privilege detected at start; its connect line and the
// agent's state reports print the parent's texts escaped.
func TestRunLoopWiresBindingDirAndPrivileged(t *testing.T) {
	for _, privileged := range []bool{false, true} {
		home := t.TempDir()
		t.Setenv("ENVMGR_HOME", home)
		got := stubLoop(t, privileged)
		p := newFakeParent(t)
		b := p.binding(hostileLabel)
		b.Name = "kid\x1b[31m"
		cmd := &cobra.Command{}
		var errOut bytes.Buffer
		cmd.SetErr(&errOut)
		cmd.SetOut(&bytes.Buffer{})
		if err := RunLoop(cmd, b); err != nil {
			t.Fatal(err)
		}
		if len(*got) != 1 {
			t.Fatalf("the agent ran %d times", len(*got))
		}
		a := (*got)[0]
		if want := filepath.Join(home, "agent"); a.BindingDir != want {
			t.Fatalf("BindingDir %q, want %q", a.BindingDir, want)
		}
		if a.Privileged != privileged {
			t.Fatalf("Privileged %v, want %v", a.Privileged, privileged)
		}
		if a.OnState == nil {
			t.Fatal("no state reports")
		}
		a.OnState("disconnected: " + hostileLabel)
		checkEscaped(t, "the connect line and the state report", errOut.String())
		if strings.Contains(errOut.String(), "\x1b[31m") {
			t.Fatalf("the name was printed unescaped: %q", errOut.String())
		}
		if !strings.Contains(errOut.String(), "connecting to parent") || !strings.Contains(errOut.String(), "stopped") {
			t.Fatalf("stderr %q", errOut.String())
		}
	}
}

// `envmgr agent run` runs the loop for the folder it read the binding from,
// and says what an allowed dotfiles grant means for this agent: usable (only
// checking with a read-only binding), or refused because the agent is
// privileged.
func TestAgentRunSaysWhatTheDotfilesGrantDoes(t *testing.T) {
	for _, tc := range []struct {
		name       string
		allowed    bool
		privileged bool
		readOnly   bool
		want, not  string
	}{
		{name: "not allowed", not: "dotfiles"},
		{name: "allowed", allowed: true, want: "this parent may check, pull, link and unlink the registered dotfiles repository", not: "refuses every dotfiles job"},
		{name: "allowed, read-only", allowed: true, readOnly: true, want: "this parent may only check the registered dotfiles repository", not: "pull, link and unlink"},
		{name: "allowed but privileged", allowed: true, privileged: true, want: "runs as root, elevated or as a service, so it refuses every dotfiles job", not: "may check, pull"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", t.TempDir())
			got := stubLoop(t, tc.privileged)
			p := newFakeParent(t)
			b := p.binding("hub")
			if tc.readOnly {
				b.Role = remote.RoleReadOnly
			}
			var dir string
			if tc.allowed {
				dir = withAllowance(t, b, time.Now().Add(-time.Hour))
			} else {
				dir = bound(t, b)
			}
			out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "run")
			if err != nil {
				t.Fatal(err)
			}
			if len(*got) != 1 || (*got)[0].BindingDir != dir || (*got)[0].Privileged != tc.privileged {
				t.Fatalf("agent %+v, want BindingDir %q", *got, dir)
			}
			if out != "" {
				t.Fatalf("stdout %q", out)
			}
			if tc.want != "" && !strings.Contains(errOut, tc.want) {
				t.Fatalf("stderr %q, want %q", errOut, tc.want)
			}
			if strings.Contains(errOut, tc.not) {
				t.Fatalf("stderr %q has %q", errOut, tc.not)
			}
		})
	}
}

// The agent's log goes through printableLines: each line escaped, its
// newline kept, an inner newline escaped so the parent's text cannot start
// a line of its own.
func TestPrintableLines(t *testing.T) {
	var buf bytes.Buffer
	w := printableLines{w: &buf}
	in := "inventory upload failed: " + hostileLabel + "\n"
	n, err := w.Write([]byte(in))
	if err != nil || n != len(in) {
		t.Fatalf("Write: %d %v", n, err)
	}
	if !strings.HasSuffix(buf.String(), "\n") || strings.Count(buf.String(), "\n") != 1 {
		t.Fatalf("lines: %q", buf.String())
	}
	checkEscaped(t, "the agent log", buf.String())
	buf.Reset()
	if _, err := w.Write([]byte("plain line\n")); err != nil || buf.String() != "plain line\n" {
		t.Fatalf("a clean line changed: %q %v", buf.String(), err)
	}
}

// syncBuffer is a bytes.Buffer the agent loop's writers may share with the
// test reading it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeSignals stands in for the system's signal delivery (signalNotify,
// signalStop): it keeps the channels registered with the signals each asked
// for and delivers a signal by hand, as the system does, only to the channels
// registered for it. No real signal reaches the test process.
type fakeSignals struct {
	mu   sync.Mutex
	regs map[chan<- os.Signal][]os.Signal
	// registered gets a value for each registration.
	registered chan struct{}
}

// fakeSystemSignals makes the commands of this package register their stop
// signals with a new fakeSignals until the test ends.
func fakeSystemSignals(t *testing.T) *fakeSignals {
	t.Helper()
	f := &fakeSignals{regs: map[chan<- os.Signal][]os.Signal{}, registered: make(chan struct{}, 8)}
	notify, stop := signalNotify, signalStop
	signalNotify, signalStop = f.notify, f.stop
	t.Cleanup(func() { signalNotify, signalStop = notify, stop })
	return f
}

func (f *fakeSignals) notify(c chan<- os.Signal, sigs ...os.Signal) {
	f.mu.Lock()
	f.regs[c] = append(f.regs[c], sigs...)
	f.mu.Unlock()
	select {
	case f.registered <- struct{}{}:
	default:
	}
}

func (f *fakeSignals) stop(c chan<- os.Signal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.regs, c)
}

// send delivers sig to every channel registered for it, without blocking (a
// full channel misses it, as with signal.Notify). It reports whether any
// channel was registered for sig: when none is, the real signal has its
// default effect, and SIGTERM ends the process on the spot.
func (f *fakeSignals) send(sig os.Signal) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	caught := false
	for c, sigs := range f.regs {
		if !slices.Contains(sigs, sig) {
			continue
		}
		caught = true
		select {
		case c <- sig:
		default:
		}
	}
	return caught
}

// caught reports whether a channel is registered for sig.
func (f *fakeSignals) caught(sig os.Signal) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, sigs := range f.regs {
		if slices.Contains(sigs, sig) {
			return true
		}
	}
	return false
}

// A service stop sends SIGTERM (systemd, launchd; on Windows Go reports a
// closed console window, a logoff and a shutdown as SIGTERM), and agent run
// must take it like Ctrl+C: the loop stops at once, even in the middle of its
// long-poll, says "stopped" and returns nil, and the signals are let go. The
// signal is delivered by hand to the channel the command registered
// (fakeSignals): the test process gets no real signal. The parent is a hub on
// a loopback port the system picks, everything else is in temporary folders,
// and the hosts file is never touched.
func TestAgentRunStopsCleanlyOnSIGTERM(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	t.Setenv(hosts.EnvFile, filepath.Join(t.TempDir(), "hosts"))
	const deadline = 30 * time.Second // generous for a loaded machine; a healthy run takes milliseconds

	// The parent: a hub holding each long-poll about 25 s (the default).
	st := remote.NewHubState(filepath.Join(t.TempDir(), "parent"))
	rh, err := remote.StartHub(remote.HubConfig{State: st}, "127.0.0.1:0", remote.WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rh.Close() })
	code, _, err := remote.CreateJoinCode(st, rh.Identity.Fingerprint, rh.PublicAddr, "kid", remote.RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := remote.AgentDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Join(ctx.Background(), dir, code, "", false); err != nil {
		t.Fatal(err)
	}

	sigs := fakeSystemSignals(t)
	runCtx, stopRun := ctx.WithCancel(ctx.Background())
	var errOut syncBuffer
	done := make(chan error, 1)
	finished := make(chan struct{})
	go func() {
		root := newRoot()
		root.SetOut(io.Discard)
		root.SetErr(&errOut)
		root.SetArgs([]string{"agent", "run"})
		done <- root.ExecuteContext(runCtx)
		close(finished)
	}()
	// Whatever happens below, the loop is stopped and gone before the test
	// ends.
	t.Cleanup(func() {
		stopRun()
		select {
		case <-finished:
		case <-time.After(deadline):
		}
	})
	select {
	case <-sigs.registered:
	case err := <-done:
		t.Fatalf("agent run ended early: %v\n%s", err, errOut.String())
	case <-time.After(deadline):
		t.Fatalf("agent run never asked for its stop signals\n%s", errOut.String())
	}
	// Connected: the loop is long-polling its parent.
	for until := time.Now().Add(deadline); !strings.Contains(errOut.String(), "envmgr agent: connected\n"); {
		select {
		case err := <-done:
			t.Fatalf("agent run ended early: %v\n%s", err, errOut.String())
		default:
		}
		if time.Now().After(until) {
			t.Fatalf("agent run never connected\n%s", errOut.String())
		}
		time.Sleep(20 * time.Millisecond)
	}

	if !sigs.send(syscall.SIGTERM) {
		t.Fatalf("agent run does not catch SIGTERM (it asked for %v): a service stop ends it without its clean stop", stopSignals)
	}
	// Well within the 25 s the hub would hold the poll: the poll is cut, not
	// waited for.
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("agent run: %v\n%s", err, errOut.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("agent run did not stop on SIGTERM\n%s", errOut.String())
	}
	if !strings.HasSuffix(errOut.String(), "stopped\n") {
		t.Errorf("agent run output %q, want it to end with \"stopped\"", errOut.String())
	}
	if sigs.caught(os.Interrupt) || sigs.caught(syscall.SIGTERM) {
		t.Error("the stop signals are still caught after agent run returned")
	}
}
