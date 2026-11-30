package prompt

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPTYScreen is openPTY that keeps what the terminal shows (its echo
// included) instead of discarding it.
func openPTYScreen(t *testing.T) (tty, typist *os.File, screen *lockedBuffer) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	if err := unix.IoctlSetPointerInt(int(m.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Skipf("unlockpt: %v", err)
	}
	n, err := unix.IoctlGetInt(int(m.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Skipf("ptsname: %v", err)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("open pts: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	screen = &lockedBuffer{}
	go func() {
		var b [256]byte
		for {
			k, err := m.Read(b[:])
			screen.Write(b[:k])
			if err != nil {
				return
			}
		}
	}()
	return s, m, screen
}

func ttyEcho(t *testing.T, tty *os.File) bool {
	t.Helper()
	st, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return st.Lflag&unix.ECHO != 0
}

// ptySecret: a SecretReader on a real pty (real echo switching), prompting
// on the pty too, with the signal subscription captured.
func ptySecret(t *testing.T) (*SecretReader, *os.File, *os.File, *lockedBuffer, chan chan<- os.Signal) {
	t.Helper()
	tty, typist, screen := openPTYScreen(t)
	sr := NewSecretReader(NewReader(tty), tty)
	subs := make(chan chan<- os.Signal, 4)
	sr.notify = func(c chan<- os.Signal) { subs <- c }
	sr.stop = func(chan<- os.Signal) {}
	return sr, tty, typist, screen, subs
}

func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func startSecret(sr *SecretReader, ctx context.Context) chan secretResult {
	done := make(chan secretResult, 1)
	go func() {
		v, err := sr.ReadSecret(ctx, "API key")
		done <- secretResult{v, err}
	}()
	return done
}

func TestPTYSecretIsNotEchoedAndEchoComesBack(t *testing.T) {
	sr, tty, typist, screen, _ := ptySecret(t)
	if !ttyEcho(t, tty) {
		t.Fatal("pty starts without echo")
	}
	done := startSecret(sr, context.Background())
	waitFor(t, func() bool { return strings.Contains(screen.String(), "(input hidden): ") }, "the prompt")
	if ttyEcho(t, tty) {
		t.Fatal("echo on during the read")
	}
	typist.WriteString("s3cret-on-tty\nnext line\n")
	r := wait(t, done)
	if r.v != "s3cret-on-tty" || r.err != nil {
		t.Fatalf("%q %v", r.v, r.err)
	}
	if !ttyEcho(t, tty) {
		t.Fatal("echo not restored")
	}
	time.Sleep(50 * time.Millisecond)
	if strings.Contains(screen.String(), "s3cret") {
		t.Fatalf("the secret was shown: %q", screen.String())
	}
	// No read-ahead on a tty either: the child gets the next line.
	if got := childReads(t, tty); got != `child got "next line" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}

// A line typed before the hidden prompt appears is not taken as the key: it
// is discarded once echo is off, and the person is told.
func TestPTYSecretDiscardsTypedAhead(t *testing.T) {
	sr, _, typist, screen, _ := ptySecret(t)
	typist.WriteString("stray-typed-early\n")
	time.Sleep(100 * time.Millisecond) // the line is in the tty's queue
	done := startSecret(sr, context.Background())
	waitFor(t, func() bool { return strings.Contains(screen.String(), "(input hidden): ") }, "the prompt")
	typist.WriteString("real-key\n")
	r := wait(t, done)
	if r.v != "real-key" || r.err != nil {
		t.Fatalf("%q %v", r.v, r.err)
	}
	if !strings.Contains(screen.String(), "discarded") {
		t.Errorf("no note: %q", screen.String())
	}
}

// Over the tty's line limit the line is cut by the terminal: refused.
func TestPTYSecretTooLongIsRefused(t *testing.T) {
	sr, tty, typist, screen, _ := ptySecret(t)
	done := startSecret(sr, context.Background())
	waitFor(t, func() bool { return strings.Contains(screen.String(), "(input hidden): ") }, "the prompt")
	typist.WriteString(strings.Repeat("k", 5000) + "\n")
	r := wait(t, done)
	if !errors.Is(r.err, ErrLineTooLong) || r.v != "" || strings.Contains(r.err.Error(), "kkk") {
		t.Fatalf("%d bytes, %v", len(r.v), r.err)
	}
	if !ttyEcho(t, tty) {
		t.Fatal("echo not restored")
	}
}

func TestPTYSecretRestoresOnEveryWayOut(t *testing.T) {
	cases := map[string]func(t *testing.T, sr *SecretReader, typist *os.File, cancel context.CancelFunc, subs chan chan<- os.Signal) error{
		"cancel": func(t *testing.T, sr *SecretReader, typist *os.File, cancel context.CancelFunc, subs chan chan<- os.Signal) error {
			cancel()
			return context.Canceled
		},
		"ctrl-c": func(t *testing.T, sr *SecretReader, typist *os.File, cancel context.CancelFunc, subs chan chan<- os.Signal) error {
			c := <-subs
			c <- os.Interrupt
			return ErrInterrupted
		},
		"second ctrl-c restore hook": func(t *testing.T, sr *SecretReader, typist *os.File, cancel context.CancelFunc, subs chan chan<- os.Signal) error {
			sr.Restore()
			return ErrInterrupted
		},
		"end of input": func(t *testing.T, sr *SecretReader, typist *os.File, cancel context.CancelFunc, subs chan chan<- os.Signal) error {
			typist.Write([]byte{4})
			return ErrEndOfInput
		},
	}
	for name, act := range cases {
		t.Run(name, func(t *testing.T) {
			sr, tty, typist, screen, subs := ptySecret(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := startSecret(sr, ctx)
			waitFor(t, func() bool { return strings.Contains(screen.String(), "(input hidden): ") }, "the prompt")
			if ttyEcho(t, tty) {
				t.Fatal("echo on during the read")
			}
			want := act(t, sr, typist, cancel, subs)
			r := wait(t, done)
			if !errors.Is(r.err, want) {
				t.Fatalf("err %v, want %v", r.err, want)
			}
			if !ttyEcho(t, tty) {
				t.Fatal("echo not restored")
			}
			if sr.In.Pending() {
				t.Fatal("a read is pending on the tty")
			}
		})
	}
}
