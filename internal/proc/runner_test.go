package proc

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testLimit = 30 * time.Second

func TestQueryCapturesStdoutAndExitCode(t *testing.T) {
	res, err := OS().Query(context.Background(), helperSpec(t, "print", "hello"), testLimit)
	if err != nil || res.ExitCode != 0 || string(res.Stdout) != "hello" || res.Overflow {
		t.Fatalf("Query = %+v, %v", res, err)
	}
	res, err = OS().Query(context.Background(), helperSpec(t, "exit", "5"), testLimit)
	if err != nil || res.ExitCode != 5 {
		t.Fatalf("Query = %+v, %v; a non-zero exit is a result", res, err)
	}
}

func TestQueryStdinIsNullUnlessGiven(t *testing.T) {
	res, err := OS().Query(context.Background(), helperSpec(t, "stdin"), testLimit)
	if err != nil || len(res.Stdout) != 0 {
		t.Fatalf("Query = %q, %v; want empty stdin", res.Stdout, err)
	}
	s := helperSpec(t, "stdin")
	s.Stdin = tempFile(t, "in.txt", "given input")
	res, err = OS().Query(context.Background(), s, testLimit)
	if err != nil || string(res.Stdout) != "given input" {
		t.Fatalf("Query = %q, %v", res.Stdout, err)
	}
}

func TestQueryAndAttachUseExactlySpecEnv(t *testing.T) {
	t.Setenv("ENVMGR_PROC_PARENT_ONLY", "leaked")
	s := helperSpec(t, "env")
	s.Env = append(s.Env, "ENVMGR_PROC_GIVEN=yes")

	res, err := OS().Query(context.Background(), s, testLimit)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	s.Stdout = &buf
	if _, err := OS().Attach(s); err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"Query": string(res.Stdout), "Attach": buf.String()} {
		if !strings.Contains(out, "ENVMGR_PROC_GIVEN=yes") || strings.Contains(out, "ENVMGR_PROC_PARENT_ONLY") {
			t.Fatalf("%s child environment:\n%s", name, out)
		}
	}
}

func TestQueryOutputCapAndOverflow(t *testing.T) {
	res, err := OS().Query(context.Background(), helperSpec(t, "bytes", strconv.Itoa(QueryOutputCap+100)), testLimit)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Query = %v, %v; the program must not fail on a full pipe", res.ExitCode, err)
	}
	if len(res.Stdout) != QueryOutputCap || !res.Overflow {
		t.Fatalf("kept %d bytes, overflow %v; want %d and true", len(res.Stdout), res.Overflow, QueryOutputCap)
	}
	res, err = OS().Query(context.Background(), helperSpec(t, "bytes", "10"), testLimit)
	if err != nil || len(res.Stdout) != 10 || res.Overflow {
		t.Fatalf("Query = %d bytes, overflow %v, %v", len(res.Stdout), res.Overflow, err)
	}
}

func TestQueryTimeLimitKillsTheWholeTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	start := time.Now()
	_, err := OS().Query(context.Background(), helperSpec(t, "spawn", pidFile, "0", "0", "60000"), 3*time.Second)
	elapsed := time.Since(start)

	if !errors.Is(err, ErrTimeLimit) || errors.Is(err, ErrCanceled) {
		t.Fatalf("Query err = %v; want ErrTimeLimit", err)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("Query took %s", elapsed)
	}
	grandchild := waitForPID(t, pidFile)
	waitUntilGone(t, grandchild, 10*time.Second)
}

func TestQueryCancelKillsTheWholeTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		pidFileSoon(pidFile, 20*time.Second)
		cancel()
	}()

	start := time.Now()
	_, err := OS().Query(ctx, helperSpec(t, "spawn", pidFile, "0", "0", "60000"), time.Minute)
	elapsed := time.Since(start)

	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) || errors.Is(err, ErrTimeLimit) {
		t.Fatalf("Query err = %v; want ErrCanceled and context.Canceled", err)
	}
	if elapsed > 30*time.Second {
		t.Fatalf("Query took %s", elapsed)
	}
	grandchild := waitForPID(t, pidFile)
	waitUntilGone(t, grandchild, 10*time.Second)
}

func TestQueryCallerDeadlineIsACancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := OS().Query(ctx, helperSpec(t, "sleep", "60000"), time.Minute)
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrTimeLimit) {
		t.Fatalf("Query err = %v; want ErrCanceled wrapping the caller's deadline", err)
	}
}

func TestQueryCancelWithACauseStillMatchesContextCanceled(t *testing.T) {
	errMine := errors.New("caller's own reason")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errMine)
	_, err := OS().Query(ctx, helperSpec(t, "exit", "0"), testLimit)
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) || !errors.Is(err, errMine) {
		t.Fatalf("Query err = %v; want ErrCanceled, context.Canceled and the cause", err)
	}
}

func TestQueryCanceledBeforeStartRunsNothing(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "ran")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := OS().Query(ctx, helperSpec(t, "touch", marker), testLimit)
	if !errors.Is(err, ErrCanceled) || !errors.Is(err, context.Canceled) || errors.Is(err, ErrStart) {
		t.Fatalf("Query err = %v; want ErrCanceled, not ErrStart", err)
	}
	if _, statErr := os.Stat(marker); statErr == nil {
		t.Fatal("the program ran after the context was cancelled")
	}
}

func TestQuerySuccessLeavesStartedProcessesRunning(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "agent.pid")
	res, err := OS().Query(context.Background(), helperSpec(t, "spawn", pidFile, "0", "0", "0"), testLimit)
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("Query = %+v, %v", res, err)
	}
	agent := waitForPID(t, pidFile)
	time.Sleep(300 * time.Millisecond)
	if !processAlive(agent) {
		t.Fatal("a process started by a successful query was killed")
	}
}

func TestQueryOutputKeptOpenIsAnErrorWithTheExitCode(t *testing.T) {
	for _, code := range []int{0, 3} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "holder.pid")
			s := helperSpec(t, "spawn", pidFile, "1", strconv.Itoa(code), "0")
			s.WaitDelay = 300 * time.Millisecond

			start := time.Now()
			res, err := OS().Query(context.Background(), s, testLimit)
			elapsed := time.Since(start)

			if !errors.Is(err, ErrOutputKeptOpen) || res.ExitCode != code {
				t.Fatalf("Query = %+v, %v; want ErrOutputKeptOpen with exit %d", res, err, code)
			}
			if elapsed > 10*time.Second {
				t.Fatalf("Query took %s; the held pipe was waited on", elapsed)
			}
			waitForPID(t, pidFile)
		})
	}
}

func TestStartFailureIsErrStart(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing"+exeSuffix())
	s := Spec{Path: missing, Env: []string{}}
	if _, err := OS().Query(context.Background(), s, testLimit); !errors.Is(err, ErrStart) || errors.Is(err, ErrInvalidSpec) {
		t.Fatalf("Query err = %v; want ErrStart", err)
	}
	if code, err := OS().Attach(s); code != -1 || !errors.Is(err, ErrStart) {
		t.Fatalf("Attach = %d, %v; want -1, ErrStart", code, err)
	}
}

func TestSpecRefusals(t *testing.T) {
	base := helperSpec(t, "exit", "0")
	cases := map[string]func(*Spec){
		"empty path":    func(s *Spec) { s.Path = "" },
		"bare name":     func(s *Spec) { s.Path = filepath.Base(s.Path) },
		"relative path": func(s *Spec) { s.Path = "." + string(filepath.Separator) + filepath.Base(s.Path) },
		"nil env":       func(s *Spec) { s.Env = nil },
	}
	if runtime.GOOS == "windows" {
		dir := t.TempDir()
		cases["batch .cmd"] = func(s *Spec) { s.Path = filepath.Join(dir, "x.cmd") }
		cases["batch .bat"] = func(s *Spec) { s.Path = filepath.Join(dir, "X.BAT") }
		cases["cmd.exe"] = func(s *Spec) { s.Path = filepath.Join(os.Getenv("SystemRoot"), "System32", "CMD.EXE") }
		cases["no extension"] = func(s *Spec) { s.Path = strings.TrimSuffix(s.Path, ".exe") }
		cases["drive relative"] = func(s *Spec) { s.Path = `\` + filepath.Base(s.Path) }
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s := base
			change(&s)
			if _, err := OS().Query(context.Background(), s, testLimit); !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("Query err = %v; want ErrInvalidSpec", err)
			}
			if code, err := OS().Attach(s); code != -1 || !errors.Is(err, ErrInvalidSpec) {
				t.Fatalf("Attach = %d, %v; want -1, ErrInvalidSpec", code, err)
			}
		})
	}
	for _, limit := range []time.Duration{0, -time.Second} {
		if _, err := OS().Query(context.Background(), base, limit); !errors.Is(err, ErrInvalidSpec) {
			t.Fatalf("Query with limit %s: err = %v; want ErrInvalidSpec", limit, err)
		}
	}
}

func TestCheckWindowsPath(t *testing.T) {
	cases := []struct {
		path, pathext string
		ok            bool
	}{
		{`C:\Program Files\x\winget.exe`, "", true},
		{`C:\x\choco.EXE`, ".COM;.EXE;.BAT", true},
		{`C:\x\choco.exe`, "COM;EXE", true},
		{`C:\x\choco.exe`, ".COM;.BAT;.CMD", false},
		{`C:\x\scoop.cmd`, "", false},
		{`C:\x\scoop.Bat`, "", false},
		{`C:\Windows\System32\cmd.exe`, "", false},
		{`C:/Windows/System32/Cmd.Exe`, "", false},
		{`C:\Windows\System32\cmd.exe.`, "", false},
		{`C:\Windows\System32\cmd.exe `, "", false},
		{`C:\x\tool.exe:stream`, "", false},
		{`C:\x.y\tool`, "", false},
		{`C:\x\scoop`, "", false},
		{`C:\x\scoop.ps1`, "", false},
		{`C:\x\tool.com`, "", false},
	}
	for _, tc := range cases {
		err := checkWindowsPath(tc.path, tc.pathext)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrInvalidSpec)) {
			t.Errorf("checkWindowsPath(%q, %q) = %v; want ok=%v", tc.path, tc.pathext, err, tc.ok)
		}
	}
}

func TestAttachPassesFilesUnwrapped(t *testing.T) {
	s := helperSpec(t, "files")
	s.Stdin = tempFile(t, "in.txt", "in-data")
	stdout := tempFile(t, "out.txt", "")
	stderr := tempFile(t, "err.txt", "")
	s.Stdout, s.Stderr = stdout, stderr

	code, err := OS().Attach(s)
	if code != 0 || err != nil {
		t.Fatalf("Attach = %d, %v", code, err)
	}
	out, _ := os.ReadFile(stdout.Name())
	errOut, _ := os.ReadFile(stderr.Name())
	if string(out) != "stdin=file stdout=file stderr=file\nin-data" || string(errOut) != "err-data" {
		t.Fatalf("stdout %q, stderr %q; the child must get the files themselves", out, errOut)
	}
}

func TestAttachNullStdinAndPipedWriters(t *testing.T) {
	var stdout, stderr bytes.Buffer
	s := helperSpec(t, "files")
	s.Stdout, s.Stderr = &stdout, &stderr
	code, err := OS().Attach(s)
	if code != 0 || err != nil {
		t.Fatalf("Attach = %d, %v", code, err)
	}
	report, rest, _ := strings.Cut(stdout.String(), "\n")
	if !strings.HasPrefix(report, "stdin=") || strings.Contains(report, "stdin=pipe") || strings.Contains(report, "stdin=file") ||
		!strings.HasSuffix(report, "stdout=pipe stderr=pipe") || stderr.String() != "err-data" {
		t.Fatalf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
	if rest != "" {
		t.Fatalf("stdin was not the null device: read %q", rest)
	}
}

func TestAttachHasNoTimeLimitAndReturnsTheExitCode(t *testing.T) {
	// Longer than the default wait delay: nothing in Attach times out.
	wait := DefaultWaitDelay + 500*time.Millisecond
	start := time.Now()
	code, err := OS().Attach(helperSpec(t, "sleepexit", strconv.Itoa(int(wait.Milliseconds())), "7"))
	if code != 7 || err != nil {
		t.Fatalf("Attach = %d, %v; want 7, nil", code, err)
	}
	if elapsed := time.Since(start); elapsed < wait {
		t.Fatalf("Attach returned after %s, before the program ended", elapsed)
	}
}

func TestAttachLeavesStartedProcessesRunning(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "service.pid")
	code, err := OS().Attach(helperSpec(t, "spawn", pidFile, "0", "0", "0"))
	if code != 0 || err != nil {
		t.Fatalf("Attach = %d, %v", code, err)
	}
	child := waitForPID(t, pidFile)
	time.Sleep(300 * time.Millisecond)
	if !processAlive(child) {
		t.Fatal("a process started by an attached program was killed")
	}
}

func TestAttachHeldPipe(t *testing.T) {
	t.Run("piped writer", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "holder.pid")
		var stdout bytes.Buffer
		s := helperSpec(t, "spawn", pidFile, "1", "4", "0")
		s.Stdout = &stdout
		s.WaitDelay = 300 * time.Millisecond
		start := time.Now()
		code, err := OS().Attach(s)
		if code != 4 || !errors.Is(err, ErrOutputKeptOpen) {
			t.Fatalf("Attach = %d, %v; want 4, ErrOutputKeptOpen", code, err)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Fatalf("Attach took %s", elapsed)
		}
		holder := waitForPID(t, pidFile)
		if !processAlive(holder) {
			t.Fatal("Attach killed the process holding the pipe")
		}
	})
	t.Run("file", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "holder.pid")
		s := helperSpec(t, "spawn", pidFile, "1", "4", "0")
		s.Stdout, s.Stderr = tempFile(t, "out.txt", ""), tempFile(t, "err.txt", "")
		s.WaitDelay = time.Minute
		start := time.Now()
		code, err := OS().Attach(s)
		if code != 4 || err != nil {
			t.Fatalf("Attach = %d, %v; a file is never waited for", code, err)
		}
		if elapsed := time.Since(start); elapsed > 30*time.Second {
			t.Fatalf("Attach took %s", elapsed)
		}
		waitForPID(t, pidFile)
	})
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}
