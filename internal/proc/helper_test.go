package proc

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests run the test binary itself as the child ("helper"). The helper
// only acts when helperEnv is set; its arguments start with -test.run=^$ so
// that a child started without that variable runs no test at all.
const helperEnv = "ENVMGR_PROC_TEST_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		os.Exit(helperMain(helperArgs()))
	}
	os.Exit(m.Run())
}

func helperArgs() []string {
	for i, a := range os.Args {
		if a == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return n
}

// helperMain is the child. Modes:
//
//	exit N                       exit with N
//	print TEXT                   write TEXT to stdout
//	bytes N                      write N bytes to stdout
//	stdin                        copy stdin to stdout
//	env                          print the environment, one per line
//	touch PATH                   create PATH
//	sleep MS                     sleep
//	sleepexit MS N               sleep, then exit with N
//	spawn PIDFILE HOLD N MS      start a grandchild sleeping 60 s (HOLD 1:
//	                             it inherits stdout and stderr), write its
//	                             pid to PIDFILE, sleep MS, exit with N
//	files                        print what stdin, stdout and stderr are,
//	                             copy stdin to stdout, write err-data to stderr
//	pgrp                         print the process group (Unix)
//	selfkill                     end by SIGKILL (Unix)
func helperMain(args []string) int {
	if len(args) == 0 {
		return 90
	}
	switch args[0] {
	case "exit":
		return atoi(args[1])
	case "print":
		fmt.Print(args[1])
	case "bytes":
		chunk := []byte(strings.Repeat("x", 64<<10))
		for left := atoi(args[1]); left > 0; left -= len(chunk) {
			if left < len(chunk) {
				chunk = chunk[:left]
			}
			if _, err := os.Stdout.Write(chunk); err != nil {
				return 91
			}
		}
	case "stdin":
		_, _ = io.Copy(os.Stdout, os.Stdin)
	case "env":
		fmt.Print(strings.Join(os.Environ(), "\n"))
	case "touch":
		if err := os.WriteFile(args[1], nil, 0o600); err != nil {
			return 92
		}
	case "sleep":
		time.Sleep(time.Duration(atoi(args[1])) * time.Millisecond)
	case "sleepexit":
		time.Sleep(time.Duration(atoi(args[1])) * time.Millisecond)
		return atoi(args[2])
	case "spawn":
		if err := spawnGrandchild(args[1], args[2] == "1"); err != nil {
			fmt.Fprintln(os.Stderr, "helper:", err)
			return 93
		}
		time.Sleep(time.Duration(atoi(args[4])) * time.Millisecond)
		return atoi(args[3])
	case "files":
		fmt.Printf("stdin=%s stdout=%s stderr=%s\n", fileKind(os.Stdin), fileKind(os.Stdout), fileKind(os.Stderr))
		_, _ = io.Copy(os.Stdout, os.Stdin)
		fmt.Fprint(os.Stderr, "err-data")
	case "pgrp":
		fmt.Print(processGroup())
	case "selfkill":
		selfKill()
		return 94
	default:
		return 95
	}
	return 0
}

func spawnGrandchild(pidFile string, hold bool) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, "-test.run=^$", "--", "sleep", "60000")
	cmd.Env = os.Environ()
	if hold {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	} else {
		hideWindow(cmd)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	tmp := pidFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, pidFile)
}

func fileKind(f *os.File) string {
	info, err := f.Stat()
	switch {
	case err != nil:
		return "error"
	case info.Mode().IsRegular():
		return "file"
	case info.Mode()&os.ModeNamedPipe != 0:
		return "pipe"
	case info.Mode()&os.ModeCharDevice != 0:
		return "char"
	default:
		return "other"
	}
}

// helperSpec runs the helper with a minimal complete environment.
func helperSpec(t *testing.T, args ...string) Spec {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := []string{helperEnv + "=1"}
	if runtime.GOOS == "windows" {
		env = append(env, "SystemRoot="+os.Getenv("SystemRoot"))
	}
	return Spec{Path: exe, Args: append([]string{"-test.run=^$", "--"}, args...), Env: env}
}

// waitForPID reads a pid file the helper writes and registers a kill of that
// process, so no test leaves it behind.
func waitForPID(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(path); err == nil {
			pid := atoi(string(data))
			t.Cleanup(func() { killProcess(pid) })
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no pid file %s", path)
	return 0
}

// pidFileSoon reports whether the helper wrote path within the wait.
func pidFileSoon(path string, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func killProcess(pid int) {
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Kill()
		_ = p.Release()
	}
}

func waitUntilGone(t *testing.T, pid int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process %d is still running", pid)
}

func tempFile(t *testing.T, name, content string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}
