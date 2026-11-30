package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// screen is what the person at the terminal sees: everything written to the
// pty, the terminal's own echo included.
type screen struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *screen) waitFor(t *testing.T, text string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(s.String(), text) {
		if time.Now().After(deadline) {
			t.Fatalf("never shown %q; screen %q", text, s.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// openPTY opens a pseudo terminal: the tty (a shell's stdin) and the side a
// person types into, whose output is the screen.
func openPTY(t *testing.T) (tty, typist *os.File, sc *screen) {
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
	sc = &screen{}
	go func() {
		var b [256]byte
		for {
			k, err := m.Read(b[:])
			sc.Write(b[:k])
			if err != nil {
				return
			}
		}
	}()
	return s, m, sc
}

func echoOn(t *testing.T, tty *os.File) bool {
	t.Helper()
	st, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	return st.Lflag&unix.ECHO != 0
}

// startLogin runs `envmgr config login` in a child process on the pty.
func startLogin(t *testing.T, tty *os.File) (*exec.Cmd, chan error) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "ENVMGR_CONFIG_TEST_CHILD=1", "ENVMGR_HOME="+t.TempDir(), "HOME="+t.TempDir(), "ENVMGR_CONFIG_API_KEY=")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = tty, tty, tty
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, done
}

func waitExit(t *testing.T, done chan error) int {
	t.Helper()
	select {
	case err := <-done:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode() // -1 when killed by a signal
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	case <-time.After(20 * time.Second):
		t.Fatal("login did not exit")
		return 0
	}
}

// On a real terminal the key is read with echo off, never shown, and echo is
// on again afterwards.
func TestLoginHiddenOnATerminal(t *testing.T) {
	tty, typist, sc := openPTY(t)
	if !echoOn(t, tty) {
		t.Fatal("pty starts with echo off")
	}
	_, done := startLogin(t, tty)
	sc.waitFor(t, "API key (input hidden): ")
	time.Sleep(100 * time.Millisecond) // the echo change follows the prompt
	if echoOn(t, tty) {
		t.Fatal("echo is on while the key is read")
	}
	typist.WriteString("s3cret-key\n")
	if code := waitExit(t, done); code != 0 {
		t.Fatalf("exit %d; screen %q", code, sc.String())
	}
	sc.waitFor(t, "saved in the OS credential store")
	if strings.Contains(sc.String(), "s3cret") {
		t.Fatalf("the key was shown: %q", sc.String())
	}
	if !echoOn(t, tty) {
		t.Fatal("echo left off after a successful login")
	}
}

// Fix 7 (plan 3.4): Ctrl-C at the hidden prompt. Before, term.ReadPassword
// with Go's default signal handling killed the process with echo still off,
// so the shell went on without echo. Now echo is restored and the exit code
// is 130.
func TestLoginCtrlCRestoresEcho(t *testing.T) {
	tty, typist, sc := openPTY(t)
	cmd, done := startLogin(t, tty)
	sc.waitFor(t, "API key (input hidden): ")
	time.Sleep(100 * time.Millisecond)
	if echoOn(t, tty) {
		t.Fatal("echo is on while the key is read")
	}
	typist.WriteString("half-typed")
	time.Sleep(50 * time.Millisecond)
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	code := waitExit(t, done)
	if !echoOn(t, tty) {
		t.Fatalf("echo left off after Ctrl-C (exit %d)", code)
	}
	if code != 130 {
		t.Fatalf("exit %d, want 130; screen %q", code, sc.String())
	}
	if strings.Contains(sc.String(), "half-typed") {
		t.Fatalf("typed text was shown: %q", sc.String())
	}
}

// A termination signal is handled the same way.
func TestLoginSIGTERMRestoresEcho(t *testing.T) {
	tty, _, sc := openPTY(t)
	cmd, done := startLogin(t, tty)
	sc.waitFor(t, "API key (input hidden): ")
	time.Sleep(100 * time.Millisecond)
	if err := cmd.Process.Signal(unix.SIGTERM); err != nil {
		t.Fatal(err)
	}
	waitExit(t, done)
	if !echoOn(t, tty) {
		t.Fatal("echo left off after SIGTERM")
	}
}

// End of input (Ctrl-D) at the prompt: nothing saved, echo restored, exit 1.
// Before, term.ReadPassword looped on the zero-byte read of a tty at end of
// input and never returned.
func TestLoginEndOfInputRestoresEcho(t *testing.T) {
	tty, typist, sc := openPTY(t)
	_, done := startLogin(t, tty)
	sc.waitFor(t, "API key (input hidden): ")
	time.Sleep(100 * time.Millisecond)
	typist.Write([]byte{4}) // VEOF on an empty line
	if code := waitExit(t, done); code != 1 {
		t.Fatalf("exit %d; screen %q", code, sc.String())
	}
	sc.waitFor(t, "end of input")
	if !echoOn(t, tty) {
		t.Fatal("echo left off after end of input")
	}
}
