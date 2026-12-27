package subshell

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/shell"
)

func set(n, v string) shell.Op { return shell.Op{Name: n, Value: v} }
func unset(n string) shell.Op  { return shell.Op{Name: n, Unset: true} }

func sorted(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func TestChildEnviron(t *testing.T) {
	environ := []string{`=C:=C:\x`, "KEEP=k", "Path=old", "OLD=x", "ENVMGR_VARS=OLD",
		"ENVMGR_SHELL_SET_LEAK=secret", "envmgr_shell_set_low=secret", "ENVMGR_SHELL_ZDOTDIR=/z"}
	ops := []shell.Op{
		set("OLD", "restored"), unset("GONE"),
		unset("ENVMGR_PREV_PATH"), set("ENVMGR_PREV_PATH", "old"), set("PATH", "new"), set("A", "a=b c"),
		set(shell.EnvProfile, "dev"), set(shell.EnvRev, "r1"), set(shell.EnvVars, "A,PATH"), set(shell.EnvPinned, "1"),
	}
	common := []string{`=C:=C:\x`, "KEEP=k", "OLD=restored", "ENVMGR_PREV_PATH=old", "PATH=new", "A=a=b c",
		"ENVMGR_PROFILE=dev", "ENVMGR_REV=r1", "ENVMGR_VARS=A,PATH", "ENVMGR_PINNED=1"}
	shadows := []string{"ENVMGR_SHELL_SET_A=a=b c", "ENVMGR_SHELL_SET_PATH=new", "ENVMGR_SHELL_SET_ENVMGR_PROFILE=dev",
		"ENVMGR_SHELL_SET_ENVMGR_REV=r1", "ENVMGR_SHELL_SET_ENVMGR_VARS=A,PATH", "ENVMGR_SHELL_SET_ENVMGR_PINNED=1",
		"ENVMGR_SHELL_PREV_PATH=old"}

	// Windows: one spelling of PATH, and no inherited shadow in any case.
	env, names, err := childEnviron(environ, ops, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := append(append([]string{}, common...), shadows...); !reflect.DeepEqual(sorted(env), sorted(want)) {
		t.Errorf("folded:\n got %q\nwant %q", sorted(env), sorted(want))
	}
	if want := []string{"A", "PATH", "ENVMGR_PROFILE", "ENVMGR_REV", "ENVMGR_VARS", "ENVMGR_PINNED"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %q", names)
	}

	// Elsewhere Path and PATH are two variables. Without shadows (cmd) none is added.
	env, names, err = childEnviron(environ, ops, false, false)
	if err != nil || names != nil {
		t.Fatalf("names %q, err %v", names, err)
	}
	if want := append([]string{"Path=old", "envmgr_shell_set_low=secret"}, common...); !reflect.DeepEqual(sorted(env), sorted(want)) {
		t.Errorf("unfolded:\n got %q\nwant %q", sorted(env), sorted(want))
	}
}

func TestChildEnvironRefusesBadOps(t *testing.T) {
	for _, op := range []shell.Op{set("A;rm", "x"), set("A", "s3cret\x00")} {
		if _, _, err := childEnviron(nil, []shell.Op{op}, true, false); err == nil || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%q: err = %v", op.Name, err)
		}
	}
	// A name in ENVMGR_VARS that is not one is dropped.
	_, names, err := childEnviron(nil, []shell.Op{set("OK", "1"), set(shell.EnvVars, "OK,$(id),A B,ENVMGR_HOME")}, true, false)
	if err != nil || !reflect.DeepEqual(names, []string{"OK", "ENVMGR_VARS"}) {
		t.Errorf("names = %q, %v", names, err)
	}
	if _, err := launchFor(shell.Bash, []string{"$(id)"}, "linux"); err == nil {
		t.Error("launchFor accepted an invalid name")
	}
}

func TestZshEnviron(t *testing.T) {
	for _, c := range []struct{ in, want []string }{
		{[]string{"A=1"}, []string{"A=1", "ZDOTDIR=/tmp/x"}},
		{[]string{"ZDOTDIR=/home/me/z", "A=1"}, []string{"A=1", "ENVMGR_SHELL_ZDOTDIR=/home/me/z", "ZDOTDIR=/tmp/x"}},
		{[]string{"ZDOTDIR="}, []string{"ENVMGR_SHELL_ZDOTDIR=", "ZDOTDIR=/tmp/x"}},
	} {
		if got := zshEnviron(c.in, "/tmp/x", false); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %q", c.in, got)
		}
	}
}

// Values are in the child's environment only: never in an argument or a file.
func TestPrepareWritesNoValues(t *testing.T) {
	tmp := t.TempDir()
	for _, n := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(n, tmp)
	}
	const secret = "s3cret-value"
	p := profile.Profile{Name: "dev", Vars: map[string]string{"API_KEY": secret}}
	ops, err := shell.UseOps(shell.MapLookup(map[string]string{"API_KEY": secret + "-before"}), p)
	if err != nil {
		t.Fatal(err)
	}
	for kind, files := range map[shell.Kind]int{shell.Bash: 1, shell.Zsh: 2, shell.Fish: 0, shell.PowerShell: 0, shell.Cmd: 0} {
		child, err := Prepare(Choice{kind, "/x"}, []string{"API_KEY=" + secret + "-before"}, ops)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		text := strings.Join(child.Args, "\n")
		if strings.Contains(text, `"`) && kind == shell.PowerShell {
			t.Error("powershell: a double quote in the command line")
		}
		found := 0
		if child.Dir != "" {
			info, err := os.Stat(child.Dir)
			if err != nil {
				t.Fatal(err)
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
				t.Errorf("%s: folder mode %v", kind, info.Mode())
			}
			entries, _ := os.ReadDir(child.Dir)
			for _, e := range entries {
				b, err := os.ReadFile(filepath.Join(child.Dir, e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				text += string(b)
				found++
			}
		}
		if found != files {
			t.Errorf("%s: %d files, want %d", kind, found, files)
		}
		if strings.Contains(text, secret) {
			t.Errorf("%s: a value outside the environment:\n%s", kind, text)
		}
		if named := strings.Contains(text, "API_KEY"); named != (kind != shell.Cmd) {
			t.Errorf("%s: API_KEY in the init code: %v", kind, named)
		}
		env := strings.Join(child.Env, "\n") + "\n"
		if !strings.Contains(env, "API_KEY="+secret+"\n") || !strings.Contains(env, "ENVMGR_PREV_API_KEY="+secret+"-before\n") {
			t.Errorf("%s: env %q", kind, child.Env)
		}
		if has := strings.Contains(env, shadowPrefix); has != (kind != shell.Cmd) {
			t.Errorf("%s: shadows present: %v", kind, has)
		}
		child.Cleanup()
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("left in the temp folder: %v", left)
	}
}
