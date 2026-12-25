package integration_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/commands/envmgr"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/profile"
)

// asEnvmgr makes the test binary behave as envmgr, so that the shell tests run
// the real commands.
const asEnvmgr = "INTEGRATION_TEST_AS_ENVMGR"

func TestMain(m *testing.M) {
	if os.Getenv(asEnvmgr) == "1" {
		os.Exit(exitcode.Report(os.Stderr, envmgr.CreateCommand().Execute()))
	}
	os.Exit(m.Run())
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root := envmgr.CreateCommand()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func print(t *testing.T, tool string) string {
	t.Helper()
	out, err := run(t, "integration", "print", tool)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	for _, tool := range []string{"starship", "oh-my-zsh"} {
		out := print(t, tool)
		if strings.ContainsRune(out, '\r') {
			t.Errorf("%s: has CR line endings", tool)
		}
		// Appending in Windows PowerShell must not depend on an encoding.
		if tool == "starship" && strings.IndexFunc(out, func(r rune) bool { return r > 126 }) >= 0 {
			t.Errorf("%s: not ASCII", tool)
		}
		if strings.Contains(out, "@") && (strings.Contains(out, "@INFO@") || strings.Contains(out, "@RPROMPT@") || strings.Contains(out, "@READ@") || strings.Contains(out, "@TEXT@") || strings.Contains(out, "@HOME@")) {
			t.Errorf("%s: placeholder left:\n%s", tool, out)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("printing wrote to the envmgr home: %v %v", entries, err)
	}
	for _, args := range [][]string{{"fish"}, {}, {"starship", "x"}} {
		if out, err := run(t, append([]string{"integration", "print"}, args...)...); err == nil || strings.Contains(out, "env_var") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
	out, err := run(t, "__complete", "integration", "print", "")
	if err != nil || !strings.HasPrefix(out, "oh-my-zsh\nstarship\n:4\n") {
		t.Errorf("completion: %q %v", out, err)
	}
}

func TestStarshipFile(t *testing.T) {
	out := print(t, "starship")
	active, commented, found := strings.Cut(out, "# [custom.envmgr]\n")
	if !found || !strings.Contains(active, "\n[env_var.ENVMGR_PROFILE]\n") || strings.Contains(active, "\n[custom.") {
		t.Fatalf("env_var active and custom commented:\n%s", out)
	}
	for _, want := range []string{`# shell = ["envmgr", "prompt", "status"]`, "# when = true"} {
		if !strings.Contains(commented, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(commented, "\n"), "\n") {
		if !strings.HasPrefix(line, "# ") {
			t.Errorf("custom block line not commented: %q", line)
		}
	}
}

func TestPluginReusesPrompt(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	snippet, err := run(t, "prompt", "zsh")
	if err != nil {
		t.Fatal(err)
	}
	if out := print(t, "oh-my-zsh"); !strings.Contains(out, "rprompt; then\n"+snippet+"fi\n") {
		t.Errorf("the right prompt is not the prompt zsh snippet:\n%s", out)
	}
}

type zshRun struct{ dir, home, plugin, bin string }

// newZsh makes a temporary home with the printed plugin and an "envmgr" that is
// this test binary.
func newZsh(t *testing.T) (zshRun, string) {
	t.Helper()
	zsh, err := exec.LookPath("zsh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("no zsh")
	}
	dir := t.TempDir()
	r := zshRun{dir: dir, home: filepath.Join(dir, "it's a $(home)"), plugin: filepath.Join(dir, "envmgr.plugin.zsh"), bin: filepath.Join(dir, "bin")}
	store := &profile.Store{Dir: r.home}
	for name, value := range map[string]string{"dev": "from-dev", "prod": "from-prod"} {
		// MY_VAR and a variable named like a local of the plugin.
		for _, v := range []string{"MY_VAR", "code"} {
			if err := store.SetVar(name, v, value); err != nil {
				t.Fatal(err)
			}
		}
	}
	write := func(path, content string, mode os.FileMode) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(r.home, configsrc.CurrentServerFile), "home-admin write\n", 0o600)
	t.Setenv("ENVMGR_HOME", r.home)
	write(r.plugin, print(t, "oh-my-zsh"), 0o600)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(r.bin, "envmgr"), "#!/bin/sh\nexec '"+exe+"' \"$@\"\n", 0o700)
	return r, zsh
}

func (r zshRun) run(t *testing.T, zsh, path, driver string) string {
	t.Helper()
	file := filepath.Join(r.dir, "driver.zsh")
	if err := os.WriteFile(file, []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(zsh, "-f", file)
	cmd.Env = []string{
		"PATH=" + path, "HOME=" + r.dir, "ZDOTDIR=" + r.dir,
		"XDG_CONFIG_HOME=" + filepath.Join(r.dir, "config"), "XDG_CACHE_HOME=" + filepath.Join(r.dir, "cache"),
		"ENVMGR_HOME=" + r.home, asEnvmgr + "=1", "P=" + r.plugin, "CACHE=" + filepath.Join(r.dir, "cache"),
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return string(out)
}

func check(t *testing.T, got string, want ...string) {
	t.Helper()
	if w := strings.Join(want, "\n") + "\n"; got != w {
		t.Errorf("got:\n%q\nwant:\n%q", got, w)
	}
}

func TestZshDefaults(t *testing.T) {
	r, zsh := newZsh(t)
	const driver = `autoload -Uz compinit && compinit -u -D
RPROMPT='%T'
. $P
print -r -- "comp=${_comps[envmgr]} file=$(head -n1 $CACHE/envmgr/completions/_envmgr)"
print -r -- "off=$RPROMPT|${precmd_functions[*]}|${+functions[emu]}${+aliases[em]}${+functions[__envmgr_hook]}"
print -r -- "info=$(envmgr_prompt_info)"
export ENVMGR_PROFILE='a%F{red}$(touch pwned)!b'
print -r -- "evil=$(envmgr_prompt_info)"
setopt prompt_bang prompt_subst
x=$(envmgr_prompt_info); print -r -- "bang=$x"
print -rP -- "shown=$x" | sed $'s/\e\\[[0-9;]*m//g'
unset ENVMGR_PROFILE; ENVMGR_HOME=$HOME/none
(exit 3); envmgr_prompt_info; print -r -- "none=$?"
# A cached completion is kept while the binary is not newer.
print -r -- '#compdef envmgr' >| $CACHE/envmgr/completions/_envmgr
touch -t 203001010000 $CACHE/envmgr/completions/_envmgr
. $P
print -r -- "kept=$(wc -l < $CACHE/envmgr/completions/_envmgr | tr -d ' ')"
`
	check(t, r.run(t, zsh, r.bin+":/usr/bin:/bin", driver),
		"comp=_envmgr file=#compdef envmgr",
		"off=%T||000",
		"info=%F{red}cfg:home-admin!%f",
		"evil=envmgr:aFredtouchpwnedb %F{red}cfg:home-admin!%f",
		"bang=envmgr:aFredtouchpwnedb %F{red}cfg:home-admin!!%f",
		"shown=envmgr:aFredtouchpwnedb cfg:home-admin!",
		"none=3",
		"kept=1",
	)
}

func TestZshOptions(t *testing.T) {
	r, zsh := newZsh(t)
	const driver = `zstyle ':omz:plugins:envmgr' rprompt yes
zstyle ':omz:plugins:envmgr' hook yes
zstyle ':omz:plugins:envmgr' aliases yes
. $P
print -r -- "on=${precmd_functions[*]}|${aliases[em]}"
emu dev 2>/dev/null; print -r -- "use=$? $ENVMGR_PROFILE $MY_VAR $code"
emu prod 2>/dev/null; print -r -- "switch=$ENVMGR_PROFILE $MY_VAR"
emu nope 2>/dev/null; print -r -- "unknown=$? $ENVMGR_PROFILE"
help=$(emu --help); print -r -- "help=$? ${help[(f)1]} $ENVMGR_PROFILE"
for f in $precmd_functions; do $f; done
print -r -- "rprompt=${RPROMPT//\%\{\%\}/}"
emd 2>/dev/null; print -r -- "off=$? ${ENVMGR_PROFILE-unset} ${MY_VAR-unset}"
`
	got := r.run(t, zsh, r.bin+":/usr/bin:/bin", driver)
	check(t, got,
		"on=__envmgr_prompt __envmgr_hook|envmgr",
		"use=0 dev from-dev from-dev",
		"switch=prod from-prod",
		"unknown=1 prod",
		"help=0 Print shell code that activates a profile in the current shell session. prod",
		"rprompt=envmgr:prod %F{red}cfg:home-admin!%f",
		"off=0 unset unset",
	)
}

func TestZshWithoutEnvmgr(t *testing.T) {
	r, zsh := newZsh(t)
	old := filepath.Join(r.dir, "old")
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	// An envmgr that knows none of this and prints help with exit code 0.
	if err := os.WriteFile(filepath.Join(old, "envmgr"), []byte("#!/bin/sh\necho 'Usage: envmgr; touch pwned'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	const driver = `setopt err_return
zstyle ':omz:plugins:envmgr' rprompt yes
zstyle ':omz:plugins:envmgr' hook yes
zstyle ':omz:plugins:envmgr' aliases yes
. $P
print -r -- "ok=$? $(envmgr_prompt_info)"
`
	for name, path := range map[string]string{"missing": "/usr/bin:/bin", "old": old + ":/usr/bin:/bin"} {
		t.Run(name, func(t *testing.T) {
			check(t, r.run(t, zsh, path, driver), "ok=0 %F{red}cfg:home-admin!%f")
		})
	}
}
