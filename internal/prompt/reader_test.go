package prompt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a child process that reads one line from its
// stdin and prints it: the stand-in for sudo, git or gopass reading the
// terminal after the wizard asked its question.
func TestMain(m *testing.M) {
	if os.Getenv("ENVMGR_PROMPT_TEST_CHILD") == "1" {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		fmt.Printf("child got %q err=%v", strings.TrimRight(line, "\r\n"), err)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// childReads starts the child on stdin and returns what it printed.
func childReads(t *testing.T, stdin *os.File) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "ENVMGR_PROMPT_TEST_CHILD=1")
	cmd.Stdin = stdin
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("child: %v", err)
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("child did not finish")
	}
	return out.String()
}

func pipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, w
}

// Two lines arrive at once; the wizard asks once; the child must receive the
// second line (no read-ahead, no buffered reader).
func TestTwoLinesPipedOneAnswerChildGetsSecond(t *testing.T) {
	r, w := pipe(t)
	if _, err := w.WriteString("first\nsecond\n"); err != nil {
		t.Fatal(err)
	}
	rd := NewReader(r)
	line, err := rd.ReadLine(context.Background())
	if err != nil || line != "first" {
		t.Fatalf("ReadLine = %q, %v", line, err)
	}
	if rd.Pending() {
		t.Fatal("a read is pending after a complete answer")
	}
	w.Close()
	if got := childReads(t, r); got != `child got "second" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}

// Cancel while blocked on the read: ReadLine returns at once with ctx.Err,
// and the line typed afterwards goes to the child, not to a leftover read.
func TestCancelWhileBlockedLeavesNoPendingRead(t *testing.T) {
	r, w := pipe(t)
	rd := NewReader(r)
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
		t.Fatal("ReadLine did not honour the cancel")
	}
	if rd.Pending() {
		t.Fatal("a read is still pending after the cancel")
	}
	if _, err := w.WriteString("for the child\n"); err != nil {
		t.Fatal(err)
	}
	w.Close()
	if got := childReads(t, r); got != `child got "for the child" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}

func TestCancelledBeforeReadReadsNothing(t *testing.T) {
	r, w := pipe(t)
	w.WriteString("keep\n")
	w.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := NewReader(r).ReadLine(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if got := childReads(t, r); got != `child got "keep" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}

func TestEOF(t *testing.T) {
	r, w := pipe(t)
	w.WriteString("partial")
	w.Close()
	rd := NewReader(r)
	line, err := rd.ReadLine(context.Background())
	if !errors.Is(err, io.EOF) || line != "partial" {
		t.Fatalf("ReadLine = %q, %v", line, err)
	}
	if _, err := rd.ReadLine(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("second ReadLine err = %v", err)
	}
}

func TestCRLFAndLongLine(t *testing.T) {
	r, w := pipe(t)
	go func() {
		w.WriteString("dos\r\n")
		w.WriteString(strings.Repeat("x", MaxLine+10) + "\n")
		w.WriteString("after\n")
		w.Close()
	}()
	rd := NewReader(r)
	if l, err := rd.ReadLine(context.Background()); l != "dos" || err != nil {
		t.Fatalf("got %q %v", l, err)
	}
	if _, err := rd.ReadLine(context.Background()); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("long line err = %v", err)
	}
	if l, err := rd.ReadLine(context.Background()); l != "after" || err != nil {
		t.Fatalf("after long line: %q %v", l, err)
	}
}

// The goroutine fallback (systems without select or peek, and the Windows
// console): a cancelled read that cannot be aborted stays pending, and the
// byte it gets later is kept for this Reader, never lost or doubled.
func TestAsyncFallbackKeepsLateByte(t *testing.T) {
	r, w := pipe(t)
	rd := NewReader(r)
	rd.forceAsync = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := rd.ReadLine(ctx)
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if !rd.Pending() {
		t.Fatal("expected the un-abortable read to be pending")
	}
	w.WriteString("late\n")
	l, err := rd.ReadLine(context.Background())
	if l != "late" || err != nil {
		t.Fatalf("next ReadLine = %q, %v", l, err)
	}
	if rd.Pending() {
		t.Fatal("still pending")
	}
}

func TestPrintable(t *testing.T) {
	cases := map[string]string{
		"plain text":      "plain text",
		"a\x1b[2Jb":       `a\x1b[2Jb`,
		"line\nnext":      `line\x0anext`,
		"cr\rover":        `cr\x0dover`,
		"rtl\u202eabc":    `rtl\u202eabc`,
		"bad\xffutf8":     `bad\xffutf8`,
		"ünïcödé ok":      "ünïcödé ok",
		"c1\u009bcsi":     `c1\x9bcsi`,
		"zero\u200bwidth": `zero\u200bwidth`,
	}
	for in, want := range cases {
		if got := Printable(in); got != want {
			t.Errorf("Printable(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsTerminalOnPipeAndNil(t *testing.T) {
	r, _ := pipe(t)
	if IsTerminal(r) || IsTerminal(nil) || IsCygwinTerminal(nil) {
		t.Fatal("a pipe or nil is not a terminal")
	}
}
