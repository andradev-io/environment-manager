package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// envmgr's view of a Git Bash session: PATH and FOO rewritten to Windows form.
func msysSeen() map[string]string {
	return map[string]string{"MSYSTEM": "MINGW64", "PATH": `C:\Git\usr\bin;C:\x`, "FOO": "C:/Git/usr/local/foo"}
}

func TestMsysCodeCopiesInTheShell(t *testing.T) {
	replaceHost := func(v bool) {
		old := msysHost
		msysHost = v
		t.Cleanup(func() { msysHost = old })
	}
	replaceHost(true)
	p := profile.Profile{Name: "p", Vars: map[string]string{"FOO": "x"}}
	env := msysSeen()
	use, err := Use(Bash, MapLookup(env), p)
	if err != nil {
		t.Fatal(err)
	}
	want := `if [ -n "${FOO+x}" ]; then export ENVMGR_PREV_FOO="$FOO"; else export ENVMGR_PREV_FOO='C:/Git/usr/local/foo'; fi`
	if !strings.Contains(use, want+"\n") {
		t.Errorf("use:\n%s", use)
	}
	ops, err := UseOps(MapLookup(env), p)
	if err != nil {
		t.Fatal(err)
	}
	Apply(env, ops)
	off, err := Deactivate(Zsh, MapLookup(env))
	if err != nil {
		t.Fatal(err)
	}
	want = `if [ -n "${ENVMGR_PREV_FOO+x}" ]; then export FOO="$ENVMGR_PREV_FOO"; else`
	if !strings.Contains(off, want) {
		t.Errorf("deactivate:\n%s", off)
	}
	// Without MSYSTEM, and off Windows, the code holds the values.
	for _, host := range []bool{true, false} {
		replaceHost(host)
		env := msysSeen()
		if host {
			delete(env, "MSYSTEM")
		}
		if out, _ := Use(Bash, MapLookup(env), p); strings.Contains(out, "if [") {
			t.Errorf("host %v:\n%s", host, out)
		}
	}
}

// The real thing: envmgr's code, made from the rewritten values, run by Git Bash.
func TestRoundTripGitBashRestoresUnixPaths(t *testing.T) {
	bash := `C:\Program Files\Git\usr\bin\bash.exe`
	if runtime.GOOS != "windows" {
		t.Skip("Git Bash only")
	}
	if _, err := os.Stat(bash); err != nil {
		t.Skip("Git Bash is not installed")
	}
	env := msysSeen()
	p := profile.Profile{Name: "p", Vars: map[string]string{"PATH": "/c/envmgr-extra:/usr/bin", "FOO": "/opt/x"}}
	use, err := Use(Bash, MapLookup(env), p)
	if err != nil {
		t.Fatal(err)
	}
	ops, err := UseOps(MapLookup(env), p)
	if err != nil {
		t.Fatal(err)
	}
	Apply(env, ops)
	off, err := Deactivate(Bash, MapLookup(env))
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "s.sh")
	text := "set -eu\nPATH=/usr/bin:/bin; FOO=/usr/local/foo\n" + use + off + "echo \"$PATH|$FOO\"\n"
	if err := os.WriteFile(script, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(bash, "--noprofile", "--norc", script).CombinedOutput()
	if err != nil || string(out) != "/usr/bin:/bin|/usr/local/foo\n" {
		t.Errorf("%v: %q", err, out)
	}
}
