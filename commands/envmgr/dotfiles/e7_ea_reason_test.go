package dotfiles

// E7 fix round 2 (checker minor on dotfiles.go:242): the reason in "plan id:
// unavailable (<reason>)" is short: the first line of the cause, at most
// maxPlanIDReason characters, "..." marking a cut, escaped. git's captured
// stderr (up to 512 bytes, already escaped) no longer makes the line long.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	idot "github.com/andradev-io/environment-manager/internal/dotfiles"
)

func TestPlanIDReasonIsShort(t *testing.T) {
	long := strings.Repeat("fatal: something git said ", 40)
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"short, kept whole", fmt.Errorf("%w: git rev-parse: exit status 128", idot.ErrGitFailed), "git failed: git rev-parse: exit status 128"},
		{"sentinel", idot.ErrGitMissing, idot.ErrGitMissing.Error()},
		{"first line only", errors.New("git rev-parse: exit status 128\nfatal: second line\nthird"), "git rev-parse: exit status 128..."},
		{"carriage return ends the line", errors.New("first\r\nsecond"), "first..."},
		{"control character escaped", errors.New("bad\x1b[31m name"), `bad\x1b[31m name`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := planIDReason(c.err); got != c.want {
				t.Fatalf("planIDReason = %q, want %q", got, c.want)
			}
		})
	}

	t.Run("long cause cut", func(t *testing.T) {
		got := planIDReason(fmt.Errorf("git rev-parse: exit status 128 (%s)", long))
		if !strings.HasSuffix(got, "...") || utf8.RuneCountInString(got) != maxPlanIDReason+len("...") {
			t.Fatalf("not cut to %d characters and ...: %d %q", maxPlanIDReason, utf8.RuneCountInString(got), got)
		}
		if !strings.HasPrefix(got, "git rev-parse: exit status 128 (fatal: ") {
			t.Fatalf("the start of the cause is lost: %q", got)
		}
	})

	t.Run("cut keeps whole characters and invalid bytes escaped", func(t *testing.T) {
		got := planIDReason(errors.New(strings.Repeat("é", maxPlanIDReason+5) + "\xff"))
		if !utf8.ValidString(got) || got != strings.Repeat("é", maxPlanIDReason)+"..." {
			t.Fatalf("cut is not on a character: %q", got)
		}
		if got := planIDReason(errors.New("a\xffb")); got != `a\xffb` {
			t.Fatalf("invalid byte not escaped: %q", got)
		}
	})

	t.Run("empty first line", func(t *testing.T) {
		if got := planIDReason(errors.New("\nonly later")); got != "no reason given..." {
			t.Fatalf("planIDReason = %q", got)
		}
	})
}

// TestLinkDryRunPlanIDReasonIsCut runs the dry run whose plan id is refused
// by a hooks folder holding a file with a long name: the stderr line carries
// the cut reason, never the whole cause.
func TestLinkDryRunPlanIDReasonIsCut(t *testing.T) {
	sandbox(t)
	r, home := repo(t), t.TempDir()
	must(t, "register", r)
	noPlanID(t, r)
	hooks := filepath.Join(os.Getenv("ENVMGR_HOME"), idot.NoHooksDir)
	if err := os.Remove(filepath.Join(hooks, "post-checkout")); err != nil {
		t.Fatal(err)
	}
	long := "hook-" + strings.Repeat("x", 2*maxPlanIDReason) + "-end"
	if err := os.WriteFile(filepath.Join(hooks, long[:200]), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := run(t, "link", "--home", home, "--dry-run")
	if err != nil || planIDOf(out) != "" {
		t.Fatalf("the dry run: %v\n%s---\n%s", err, out, errOut)
	}
	unavailableLine(t, errOut)
	reason := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSuffix(errOut, "\n"), "plan id: unavailable ("), ")")
	if !strings.HasSuffix(reason, "...") || utf8.RuneCountInString(reason) != maxPlanIDReason+len("...") || strings.Contains(errOut, long[:200]) {
		t.Fatalf("the reason is not cut to %d characters (%d):\n%s", maxPlanIDReason, utf8.RuneCountInString(reason), errOut)
	}
	if !strings.HasPrefix(reason, idot.ErrHooksDirNotEmpty.Error()) {
		t.Fatalf("the reason does not start with the cause:\n%s", errOut)
	}
}
