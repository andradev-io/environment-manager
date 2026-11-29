package installcmd

import (
	"bytes"
	gocontext "context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/proc"
)

// Ctrl-C while the managers are asked (Prepare's queries): nothing more
// starts, nothing is installed, exit 130.
func TestSignalDuringQueries(t *testing.T) {
	w := newWorld(t)
	sent := false
	w.r.onQuery = func(proc.Spec) {
		if !sent {
			sent = true
			w.signal()
		}
	}
	r := w.run("jq", "ripgrep")
	if r.code != 130 || !strings.Contains(r.stderr, "Interrupted: starting nothing more") {
		t.Fatalf("code %d %q\n%s", r.code, r.msg(), r.stderr)
	}
	if q, a := w.r.counts(); q != 1 || a != 0 || len(w.asked) != 0 {
		t.Fatalf("%d queries, %d installs, asked %q", q, a, w.asked)
	}
}

// Ctrl-C at the question: exit 130, nothing runs. A second Ctrl-C while
// nothing is held ends envmgr at once (exit 130).
func TestSignalAtConfirmation(t *testing.T) {
	w := newWorld(t)
	w.confirmHook = func(ctx gocontext.Context) (bool, error) {
		w.signal()
		<-ctx.Done()
		return false, ctx.Err()
	}
	r := w.run("jq")
	if r.code != 130 || len(w.exits) != 0 {
		t.Fatalf("code %d %q exits %v", r.code, r.msg(), w.exits)
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("an installer ran after Ctrl-C at the question")
	}

	w.discards, w.asked = 0, nil
	w.confirmHook = func(ctx gocontext.Context) (bool, error) {
		w.signal()
		w.signal()
		return false, ctx.Err()
	}
	r = w.run("jq")
	if len(w.exits) != 1 || w.exits[0] != 130 || !strings.Contains(r.stderr, "Stopped.") {
		t.Fatalf("second signal: exits %v\n%s", w.exits, r.stderr)
	}
	if _, a := w.r.counts(); a != 0 {
		t.Fatal("an installer ran")
	}
}

// Ctrl-C during an install: the installer is waited for (never killed) and
// verified, a second Ctrl-C does not end envmgr while it is held, the rest is
// not run, exit 130.
func TestSignalsDuringInstall(t *testing.T) {
	w := newWorld(t)
	n := 0
	w.r.onAttach = func(proc.Spec) {
		n++
		if n == 1 {
			w.signal()
			w.signal()
		}
	}
	r := w.run("--yes", "jq", "ripgrep")
	if r.code != 130 {
		t.Fatalf("code %d %q\n%s", r.code, r.msg(), r.stderr)
	}
	if len(w.exits) != 0 {
		t.Fatalf("envmgr ended while an installer was held: %v", w.exits)
	}
	if !strings.Contains(r.stderr, "Waiting for installing jq to finish") {
		t.Fatalf("no waiting message:\n%s", r.stderr)
	}
	if _, a := w.r.counts(); a != 1 || !w.r.installed["brew:jq"] || w.r.installed["brew:ripgrep"] {
		t.Fatalf("%d installs; installed %v", a, w.r.installed)
	}
	if !strings.Contains(r.stdout, "installed 1") || !strings.Contains(r.stdout, "not run") {
		t.Fatalf("summary:\n%s", r.stdout)
	}
}

func TestSignalsHoldAndRelease(t *testing.T) {
	ch := make(chan os.Signal, 1)
	handled := make(chan int, 4)
	var out bytes.Buffer
	var exits []int
	cancelled := false
	s := startSignals(ch, func() { cancelled = true }, &syncWriter{w: &out}, func(c int) { exits = append(exits, c) }, handled)
	defer s.stop()
	wait := func() {
		select {
		case <-handled:
		case <-time.After(5 * time.Second):
			t.Fatal("not handled")
		}
	}
	release := s.hold("installing \x1b[2Jx")
	ch <- os.Interrupt
	wait()
	ch <- os.Interrupt
	wait()
	if !cancelled || len(exits) != 0 || strings.ContainsRune(out.String(), 0x1b) {
		t.Fatalf("held: cancelled %v exits %v\n%q", cancelled, exits, out.String())
	}
	release()
	release()
	ch <- os.Interrupt
	wait()
	if len(exits) != 1 || exits[0] != 130 {
		t.Fatalf("released: exits %v", exits)
	}
}
