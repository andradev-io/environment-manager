package dotfiles

// E7 fix round, L-ea2: a dry run whose plan id cannot be computed still
// answers. It prints its actions, then "plan id: unavailable (<reason>)" on
// stderr, and exits as a dry run with an id would (0 unless an entry
// failed). A real link with --expect-plan still refuses.

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	idot "github.com/andradev-io/environment-manager/internal/dotfiles"
)

// noPlanID makes the plan id of repository r impossible to compute without
// any git being run: r gets a .git (so the id must cover its HEAD), PATH
// holds only a git that is never started, and the empty hooks folder the
// hardened run needs holds a file, so it is refused before git would start.
func noPlanID(t *testing.T, r string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(r, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	name := "git"
	if runtime.GOOS == "windows" {
		name = "git.exe"
	}
	if err := os.WriteFile(filepath.Join(bin, name), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	hooks := filepath.Join(os.Getenv("ENVMGR_HOME"), idot.NoHooksDir)
	if err := os.MkdirAll(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "post-checkout"), []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// backupTime is the time in a backup name, which a second dry run may give
// another second.
var backupTime = regexp.MustCompile(`\.envmgr-bak-[0-9]{8}-[0-9]{6}(-[0-9]+)?`)

func sameActions(out string) string { return backupTime.ReplaceAllString(out, ".envmgr-bak-<time>") }

// unavailableLine checks that errOut is exactly one "plan id: unavailable
// (...)" line.
func unavailableLine(t *testing.T, errOut string) {
	t.Helper()
	line, ok := strings.CutSuffix(errOut, "\n")
	if !ok || strings.Contains(line, "\n") || !strings.HasPrefix(line, "plan id: unavailable (") || !strings.HasSuffix(line, ")") || len(line) <= len("plan id: unavailable ()") {
		t.Fatalf("stderr is not one plan id: unavailable (<reason>) line:\n%s", errOut)
	}
}

func TestLinkDryRunPlanIDUnavailable(t *testing.T) {
	sandbox(t)
	r, home := repo(t), t.TempDir()
	os.WriteFile(filepath.Join(home, ".zshrc"), []byte("# mine"), 0o644)
	must(t, "register", r)

	// with an id: the id on stdout after the actions, nothing on stderr
	out, errOut, err := run(t, "link", "--home", home, "--dry-run", "--copy")
	if id := planIDOf(out); err != nil || !idot.ValidPlanID(id) || !strings.HasSuffix(out, "plan id: "+id+"\n") || errOut != "" {
		t.Fatalf("with an id: %v\n%s---\n%s", err, out, errOut)
	}
	withID := sameActions(strings.TrimSuffix(out, "plan id: "+planIDOf(out)+"\n"))

	// without: the same actions, then the reason on stderr, exit 0
	noPlanID(t, r)
	homeBefore := tree(t, home)
	out, errOut, err = run(t, "link", "--home", home, "--dry-run", "--copy")
	if err != nil {
		t.Fatalf("no id: the dry run failed: %v\n%s---\n%s", err, out, errOut)
	}
	if sameActions(out) != withID || planIDOf(out) != "" || !strings.Contains(out, "(backup: ") {
		t.Fatalf("no id: stdout is not the dry run's actions:\n%s---\nwant\n%s", out, withID)
	}
	unavailableLine(t, errOut)

	// a real link with --expect-plan still refuses, writing nothing
	if out, errOut, err = run(t, "link", "--home", home, "--copy", "--expect-plan", strings.Repeat("a", 64)); err == nil || !strings.Contains(err.Error(), "plan id") {
		t.Fatalf("expect-plan without an id: %v\n%s---\n%s", err, out, errOut)
	}
	sameTree(t, "home after a link without an id", homeBefore, tree(t, home))
}

func TestLinkDryRunPlanIDUnavailableFailedEntry(t *testing.T) {
	sandbox(t)
	r, home := manifestRepo(t, `{"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "gone", "dest": "~/gone"}`), t.TempDir()
	must(t, "register", r)
	noPlanID(t, r)

	// an entry that fails still fails the dry run; the reason is still said
	out, errOut, err := run(t, "link", "--home", home, "--dry-run")
	if err == nil || err.Error() != "1 of 2 entries failed" {
		t.Fatalf("a failed entry: %v\n%s---\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "would-linked") || !strings.Contains(out, "failed") || planIDOf(out) != "" {
		t.Fatalf("a failed entry: stdout\n%s", out)
	}
	unavailableLine(t, errOut)
}
