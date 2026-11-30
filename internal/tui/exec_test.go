package tui

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestExecChildHelper: when ENVMGR_TUI_EXEC_CHILD is set, the test binary
// acts as the handed-over program: it writes to stdout and stderr and exits
// with the given code; "interrupted" ends it as Ctrl-C or a signal would.
func TestExecChildHelper(t *testing.T) {
	code := os.Getenv("ENVMGR_TUI_EXEC_CHILD")
	if code == "" {
		t.Skip("helper process only")
	}
	if code == "interrupted" {
		interruptSelf()
	}
	fmt.Fprintln(os.Stdout, "child-stdout")
	fmt.Fprintln(os.Stderr, "child-stderr")
	n, _ := strconv.Atoi(code)
	os.Exit(n)
}

func childCommand(t *testing.T, exitCode int) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestExecChildHelper$")
	cmd.Env = append(os.Environ(), "ENVMGR_TUI_EXEC_CHILD="+strconv.Itoa(exitCode))
	return cmd
}

func readTerm(t *testing.T, f *os.File) string {
	t.Helper()
	b, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTerminalCommand(t *testing.T) {
	for _, code := range []int{0, 7} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			term, err := os.CreateTemp(t.TempDir(), "term")
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			tc, err := newTerminalCommand(childCommand(t, code), term, "gopass setup", "running gopass setup")
			if err != nil {
				t.Fatal(err)
			}
			// What Bubble Tea passes: its input, its output (stderr in envmgr,
			// a stand-in here) and os.Stderr.
			in, keys, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			defer keys.Close()
			var programOut bytes.Buffer
			tc.SetStdin(in)
			tc.SetStdout(&programOut)
			tc.SetStderr(&programOut)

			done := make(chan error, 1)
			go func() { done <- tc.Run() }()
			// It waits for Enter after the child ended, also after a failure.
			deadline := time.Now().Add(10 * time.Second)
			for !strings.Contains(readTerm(t, term), "press Enter") {
				if time.Now().After(deadline) {
					t.Fatalf("no pause line:\n%s", readTerm(t, term))
				}
				time.Sleep(20 * time.Millisecond)
			}
			select {
			case err := <-done:
				t.Fatalf("returned before Enter: %v", err)
			case <-time.After(300 * time.Millisecond):
			}
			if _, err := keys.Write([]byte("typed\nafter")); err != nil {
				t.Fatal(err)
			}
			var runErr error
			select {
			case runErr = <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("Enter did not end the pause")
			}
			out := readTerm(t, term)
			for _, want := range []string{"envmgr: running gopass setup", "child-stdout", "child-stderr"} {
				if !strings.Contains(out, want) {
					t.Fatalf("%q missing:\n%s", want, out)
				}
			}
			if programOut.Len() != 0 {
				t.Fatalf("child wrote to the program's output: %q", programOut.String())
			}
			var exit *exec.ExitError
			switch code {
			case 0:
				if runErr != nil || !strings.Contains(out, "gopass setup finished") {
					t.Fatalf("err %v\n%s", runErr, out)
				}
			default:
				if !errors.As(runErr, &exit) || exit.ExitCode() != code || !strings.Contains(out, "gopass setup ended with exit code 7") {
					t.Fatalf("err %v\n%s", runErr, out)
				}
			}
			// Only the line was read: what follows stays for Bubble Tea.
			rest := make([]byte, 5)
			if n, _ := in.Read(rest); string(rest[:n]) != "after" {
				t.Fatalf("pause read past the line: %q", rest[:n])
			}
		})
	}
}

func TestTerminalCommandEndOfInputReturns(t *testing.T) {
	term, err := os.CreateTemp(t.TempDir(), "term")
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	tc, _ := newTerminalCommand(childCommand(t, 0), term, "gopass setup")
	in, keys, _ := os.Pipe()
	defer in.Close()
	tc.SetStdin(in)
	keys.Close()
	done := make(chan error, 1)
	go func() { done <- tc.Run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("end of input did not end the pause")
	}
}

func TestTerminalCommandNeedsATerminal(t *testing.T) {
	if _, err := newTerminalCommand(exec.Command("gopass"), nil, "gopass setup"); !errors.Is(err, errNoTerminal) {
		t.Fatalf("err %v", err)
	}
}
