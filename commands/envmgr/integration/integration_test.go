package integration_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

func print(t *testing.T, tool string, flags ...string) string {
	t.Helper()
	out, err := run(t, append([]string{"integration", "print", tool}, flags...)...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	all := [][]string{{"fish"}, {"oh-my-posh"}, {"oh-my-zsh"}, {"powerlevel10k"}, {"starship"}, {"tmux"},
		{"tmux", "--shell", "zsh"}, {"tmux", "--shell", "bash"}, {"tmux", "--shell", "fish"},
		{"fish", "--portable"}, {"oh-my-zsh", "--portable"}}
	for _, args := range all {
		tool := args[0]
		out := print(t, tool, args[1:]...)
		if strings.ContainsRune(out, '\r') {
			t.Errorf("%s: has CR line endings", tool)
		}
		// Appending in Windows PowerShell must not depend on an encoding.
		if tool == "starship" && strings.IndexFunc(out, func(r rune) bool { return r > 126 }) >= 0 {
			t.Errorf("%s: not ASCII", tool)
		}
		for _, p := range []string{"@INFO@", "@RPROMPT@", "@READ@", "@TEXT@", "@HOME@", "@SETHOME@", "@FISHCORE@", "@CHARS@", "@FILE@", "@SERVER@", "@URL@"} {
			if strings.Contains(out, p) {
				t.Errorf("%v: placeholder %s left:\n%s", args, p, out)
			}
		}
		portable := strings.Contains(strings.Join(args, " "), "--portable")
		embeds := strings.Contains(out, filepath.Base(home))
		if want := !portable && tool != "starship" && !(tool == "tmux" && len(args) == 1); embeds != want {
			t.Errorf("%v: embeds the home = %v, want %v", args, embeds, want)
		}
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("printing wrote to the envmgr home: %v %v", entries, err)
	}
	for _, args := range [][]string{{"bash"}, {}, {"starship", "x"}, {"starship", "--portable"}, {"oh-my-zsh", "--shell", "zsh"}, {"tmux", "--shell", "cmd"}} {
		if out, err := run(t, append([]string{"integration", "print"}, args...)...); err == nil || strings.Contains(out, "env_var") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
	out, err := run(t, "__complete", "integration", "print", "")
	if err != nil || !strings.HasPrefix(out, "fish\noh-my-posh\noh-my-zsh\npowerlevel10k\nstarship\ntmux\n:4\n") {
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

// The copies that plugin managers install from the repository are what the
// binary prints.
func TestCommittedFiles(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	root := filepath.Join("..", "..", "..", "integrations")
	completion, err := os.ReadFile(filepath.Join("files", "completion.fish"))
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]string{
		"zsh/envmgr.plugin.zsh":        print(t, "oh-my-zsh", "--portable"),
		"fish/conf.d/envmgr.fish":      print(t, "fish", "--portable"),
		"fish/completions/envmgr.fish": string(completion),
	} {
		got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			t.Fatal(err)
		}
		lf := func(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }
		if lf(string(got)) != lf(want) {
			t.Errorf("integrations/%s is not what the binary generates; print it again", file)
		}
	}
}

// The committed zsh plugin finds the home that the binary uses by default.
func TestZshPortableHome(t *testing.T) {
	r, zsh := newZsh(t)
	if runtime.GOOS != "linux" {
		t.Skip("the default home tried here is the Linux one")
	}
	portable := filepath.Join(r.dir, "portable.zsh")
	if err := os.WriteFile(portable, []byte(print(t, "oh-my-zsh", "--portable")), 0o600); err != nil {
		t.Fatal(err)
	}
	for dir, server := range map[string]string{".config": "by-home", "xdg": "by-xdg"} {
		d := filepath.Join(r.dir, dir, "envmgr")
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, configsrc.CurrentServerFile), []byte(server+" read\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	driver := `unset ENVMGR_HOME XDG_CONFIG_HOME
. ` + "'" + portable + "'" + `
print -r -- "$(envmgr_prompt_info)"
XDG_CONFIG_HOME=$HOME/xdg
. ` + "'" + portable + "'" + `
print -r -- "$(envmgr_prompt_info)"
`
	check(t, r.run(t, zsh, "/usr/bin:/bin", driver), "cfg:by-home", "cfg:by-xdg")
}

func TestPowerlevel10kSegment(t *testing.T) {
	r, zsh := newZsh(t)
	file := filepath.Join(r.dir, "p10k.zsh")
	if err := os.WriteFile(file, []byte(print(t, "powerlevel10k")), 0o600); err != nil {
		t.Fatal(err)
	}
	// p10k itself is replaced by a function that prints what it is given.
	driver := `p10k() { print -r -- "$*" }
. ` + "'" + file + "'" + `
prompt_envmgr
export ENVMGR_PROFILE='a%F{red}$(x)!b' ENVMGR_CONFIG_SERVER=mine
prompt_envmgr
unset ENVMGR_PROFILE ENVMGR_CONFIG_SERVER; ENVMGR_HOME=$HOME/none
prompt_envmgr
print -r -- end
`
	check(t, r.run(t, zsh, "/usr/bin:/bin", driver),
		"segment -s WRITE -f red -t cfg:home-admin!",
		"segment -f yellow -t envmgr:aFredxb",
		"segment -f yellow -t cfg:mine",
		"end",
	)
}

// The tmux parts run in interactive shells, with a tmux that only records.
func TestTmuxShellParts(t *testing.T) {
	for name, args := range map[string][]string{"zsh": {"-f", "+m", "-i"}, "bash": {"--noprofile", "--norc", "+m", "-i"}} {
		t.Run(name, func(t *testing.T) {
			sh, err := exec.LookPath(name)
			if err != nil || runtime.GOOS != "linux" {
				t.Skip("no " + name)
			}
			t.Setenv("ENVMGR_HOME", t.TempDir())
			dir := t.TempDir()
			part, log := filepath.Join(dir, "part"), filepath.Join(dir, "log")
			for path, content := range map[string]string{
				part:                       print(t, "tmux", "--shell", name),
				filepath.Join(dir, "tmux"): "#!/bin/sh\necho \"$*\" >>'" + log + "'\n",
			} {
				if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(sh, args...)
			cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir, "ZDOTDIR=" + dir,
				"ENVMGR_HOME=" + dir, "TMUX=x", "TMUX_PANE=%7", "PART=" + part, "LOG=" + log, "HISTFILE=/dev/null"}
			// Empty lines must start nothing; "false" checks the status is kept.
			cmd.Stdin = strings.NewReader(`. "$PART"
export ENVMGR_PROFILE=dev

echo mark-empty >>"$LOG"


echo mark-status >>"$LOG"
false

echo "status $?" >>"$LOG"
unset ENVMGR_PROFILE
echo mark-unset >>"$LOG"
exit
`)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			got, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			const set, clear = "set-option -p -t %7 @envmgr envmgr:dev", "set-option -p -u -t %7 @envmgr"
			check(t, string(got),
				clear, // after sourcing: nothing to show
				set,   // after "export"
				clear, "mark-empty", set,
				// the two empty lines start nothing
				clear, "mark-status", set,
				clear, set, // around "false"; the empty line starts nothing
				clear, "status 1", set,
				clear, // before "unset"
				clear, // nothing to show after it
				"mark-unset", clear,
			)
		})
	}
}

// The oh-my-posh segment, drawn by a real oh-my-posh, shows what `prompt status`
// shows.
func TestOhMyPoshSegment(t *testing.T) {
	omp, err := exec.LookPath("oh-my-posh")
	if err != nil {
		t.Skip("no oh-my-posh")
	}
	dir := t.TempDir()
	home, other := filepath.Join(dir, "it's a $(home)"), filepath.Join(dir, "other")
	for d, content := range map[string]string{home: "home-admin write\r\nsecond\n", other: "home read\n"} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, configsrc.CurrentServerFile), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("ENVMGR_HOME", home)
	config := filepath.Join(dir, "config.json")
	text := `{"version":3,"blocks":[{"type":"prompt","alignment":"left","segments":[` + print(t, "oh-my-posh") + `]}]}`
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	colors := regexp.MustCompile("\x1b\\[[0-9;]*m")
	for name, env := range map[string][4]string{ // profile, server, url, home
		"file":     {},
		"profile":  {"dev"},
		"evil":     {"a$(x){{y}}<red>\"b"},
		"server":   {"dev", "mine"},
		"url":      {"", "", "https://example.invalid"},
		"other":    {"dev", "", "", other},
		"nothing":  {"", "", "", filepath.Join(dir, "none")},
		"filtered": {"!!!", "$", "", ""},
	} {
		for i, v := range []string{"ENVMGR_PROFILE", "ENVMGR_CONFIG_SERVER", "ENVMGR_CONFIG_URL", "ENVMGR_HOME"} {
			t.Setenv(v, env[i])
		}
		if env[3] == "" {
			t.Setenv("ENVMGR_HOME", home)
		}
		want, err := run(t, "prompt", "status")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(omp, "print", "primary", "--config", config, "--shell", "pwsh", "--force")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+dir, "USERPROFILE="+dir, "APPDATA="+dir, "LOCALAPPDATA="+dir, "XDG_CACHE_HOME="+dir, "POSH_THEME=")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		got := strings.TrimSpace(colors.ReplaceAllString(string(out), ""))
		if got != strings.TrimSpace(want) {
			t.Errorf("%s: oh-my-posh shows %q, prompt status %q", name, got, strings.TrimSpace(want))
		}
	}
}
