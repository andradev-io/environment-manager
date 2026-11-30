package prompt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// openPTY opens a pseudo terminal: the reader side (what a shell's stdin is)
// and the side a person types into.
func openPTY(t *testing.T) (tty, typist *os.File) {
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
	// Drain the echo so the terminal never blocks on output.
	go io.Copy(io.Discard, m)
	return s, m
}

// The same two contracts as with a pipe, on a real terminal device (line
// discipline, echo): no read-ahead, and no read left after a cancel.
func TestTTYTwoLinesChildGetsSecond(t *testing.T) {
	tty, typist := openPTY(t)
	typist.WriteString("first\nsecond\n")
	rd := NewReader(tty)
	l, err := rd.ReadLine(context.Background())
	if l != "first" || err != nil {
		t.Fatalf("ReadLine = %q, %v", l, err)
	}
	if got := childReads(t, tty); got != `child got "second" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}

func TestTTYCancelLeavesNoPendingRead(t *testing.T) {
	tty, typist := openPTY(t)
	rd := NewReader(tty)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := rd.ReadLine(ctx)
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancel not honoured on a tty")
	}
	if rd.Pending() {
		t.Fatal("read pending on a tty")
	}
	typist.WriteString("typed later\n")
	if got := childReads(t, tty); got != `child got "typed later" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}
