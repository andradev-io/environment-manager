package manager

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
	"github.com/andradev-io/environment-manager/internal/proc"
)

const helperVar = "ENVMGR_MANAGER_QUERY_HELPER"

// TestQueryHelperProcess is not a test: the test binary runs itself as a
// stand-in program (no package manager) for TestRealRunnerCapturesStderr.
func TestQueryHelperProcess(t *testing.T) {
	switch os.Getenv(helperVar) {
	case "":
		return
	case "not-found":
		fmt.Fprint(os.Stdout, "")
		fmt.Fprint(os.Stderr, "error: package 'ripgrep' was not found\n")
		os.Exit(1)
	case "flood":
		fmt.Fprint(os.Stdout, "bash\n")
		fmt.Fprint(os.Stderr, strings.Repeat("e", maxQueryStderr+10))
		os.Exit(0)
	}
	os.Exit(3)
}

// TestRealRunnerCapturesStderr: with the real runner, a query's standard
// error reaches the driver complete when Query returns, and an over-long
// standard error makes the answer unknown.
func TestRealRunnerCapturesStderr(t *testing.T) {
	self, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	env := []string{}
	for _, name := range []string{"SystemRoot", "PATH", "TMP", "TEMP"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	q := Query{Runner: proc.OS(), Env: env, Dir: t.TempDir()}
	args := []string{"-test.run=^TestQueryHelperProcess$"}

	res, e := q.run(context.Background(), pkgid.Pacman, self, args, append(append([]string(nil), env...), helperVar+"=not-found"))
	if e != nil {
		t.Fatalf("run: %v", e)
	}
	if res.ExitCode != 1 || !onlyLines(res.Stderr, pacmanNotFound("ripgrep")) || !blank(res.Stdout) {
		t.Fatalf("exit %d stdout %q stderr %q", res.ExitCode, res.Stdout, res.Stderr)
	}

	if _, e := q.run(context.Background(), pkgid.Pacman, self, args, append(append([]string(nil), env...), helperVar+"=flood")); e == nil || !strings.Contains(e.Error(), "too long") {
		t.Fatalf("flooded stderr: %v", e)
	}
}
