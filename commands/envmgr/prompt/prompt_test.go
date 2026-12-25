package promptcmd

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/hook"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

func TestCommand(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	run := func(args ...string) (string, error) {
		root := &cobra.Command{Use: "envmgr"}
		CreateCommand(&context.EnvContext{}, root)
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs(append([]string{"prompt"}, args...))
		err := root.Execute()
		return out.String(), err
	}
	for _, sh := range []string{"zsh", "bash", "fish", "powershell"} {
		out, err := run(sh)
		if err != nil || !strings.Contains(out, filepath.Base(home)) || strings.Contains(out, "@HOME@") || strings.Contains(out, "@READ@") {
			t.Errorf("%s: err=%v\n%s", sh, err, out)
		}
	}
	for _, args := range [][]string{{"cmd"}, {"tcsh"}, {}} {
		if out, err := run(args...); err == nil || strings.Contains(out, "__envmgr") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
}

func TestSnippetHomeQuoting(t *testing.T) {
	const home = `C:\it's $(x) @CHARS@\e`
	for k, want := range map[shell.Kind]string{
		shell.Bash:       `__envmgr_prompt_home='C:/it'\''s $(x) @CHARS@/e'`,
		shell.Zsh:        `__envmgr_prompt_home='C:/it'\''s $(x) @CHARS@/e'`,
		shell.PowerShell: `$global:__envmgr_prompt_home = 'C:\it''s $(x) @CHARS@\e'`,
	} {
		out, err := snippet(k, home, "windows")
		if err != nil || !strings.Contains(out, want+"\n") {
			t.Errorf("%s: err=%v, want %s in\n%s", k, err, want, out)
		}
	}
	if out, _ := snippet(shell.Bash, `/a\b`, "linux"); !strings.Contains(out, `='/a\b'`) {
		t.Errorf("a backslash is a plain character outside Windows:\n%s", out)
	}
	if _, err := snippet(shell.Bash, "/a\nb", "linux"); err == nil {
		t.Error("a newline in the path must be refused")
	}
}

// A shell test prints one line "<case>=<prompt text>" per case. The driver
// functions are the same in each shell: show runs the prompt as the shell does.
type shellRun struct {
	home, other string // home: default home; other: used through ENVMGR_HOME
	snippet     string // path of the snippet
	hook        string // path of the envmgr hook
}

func setup(t *testing.T, k shell.Kind, ext string) shellRun {
	t.Helper()
	dir := t.TempDir()
	r := shellRun{home: filepath.Join(dir, "it's a $(home)"), other: filepath.Join(dir, "other")}
	for d, content := range map[string]string{r.home: "home-admin write\n", r.other: "home read\n"} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(d, configsrc.CurrentServerFile), content)
	}
	code, err := snippet(k, r.home, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	// The hook's envmgr does not exist, so a hook that syncs would be seen; an
	// absent selection and no change means it stays quiet after the first time.
	hookCode, err := hook.Script(k, hook.Params{Exe: "true", DefaultSelection: filepath.Join(dir, "none", "selected.json")})
	if err != nil {
		t.Fatal(err)
	}
	if k == shell.PowerShell {
		hookCode = strings.Replace(hookCode, "$global:__envmgr_exe = 'true'", "function global:fakesync { }\n$global:__envmgr_exe = 'fakesync'", 1)
	}
	r.snippet, r.hook = filepath.Join(dir, "snippet"+ext), filepath.Join(dir, "hook"+ext)
	writeFile(t, r.snippet, code)
	writeFile(t, r.hook, hookCode)
	return r
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runShell(t *testing.T, r shellRun, driver, ext string, argv ...string) string {
	t.Helper()
	file := filepath.Join(filepath.Dir(r.snippet), "driver"+ext)
	writeFile(t, file, driver)
	cmd := exec.Command(argv[0], append(argv[1:], filepath.ToSlash(file))...)
	for _, kv := range os.Environ() {
		if n, _, _ := strings.Cut(kv, "="); !strings.HasPrefix(strings.ToUpper(n), "ENVMGR_") && n != "PROMPT_COMMAND" && n != "PS1" {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "T_SNIPPET="+filepath.ToSlash(r.snippet), "T_HOOK="+filepath.ToSlash(r.hook),
		"T_HOME="+filepath.ToSlash(r.home), "T_OTHER="+filepath.ToSlash(r.other))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return strings.ReplaceAll(string(out), "\r\n", "\n")
}

func check(t *testing.T, got string, want ...string) {
	t.Helper()
	if w := strings.Join(want, "\n") + "\n"; got != w {
		t.Errorf("got:\n%q\nwant:\n%q", got, w)
	}
}

func findBash(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("bash")
	if runtime.GOOS == "windows" {
		// bash.exe on PATH may be the WSL one.
		p, err = filepath.Join(os.Getenv("ProgramFiles"), "Git", "bin", "bash.exe"), nil
		if _, serr := os.Stat(p); serr != nil {
			err = serr
		}
	}
	if err != nil {
		t.Skip("no bash")
	}
	return p
}

func TestBash(t *testing.T) {
	bash := findBash(t)
	r := setup(t, shell.Bash, ".sh")
	const driver = `set -u
PS1='\$?=$? > '
old() { return $?; }
PROMPT_COMMAND='old; '
. "$T_SNIPPET"
. "$T_HOOK"
. "$T_SNIPPET"
show() { # name, status
  (exit $2)
  local st=$? c
  for c in "${PROMPT_COMMAND[@]}"; do (exit $st); eval "$c"; done
  st=$?
  local e=${__envmgr_ps1//$'\001\e[31m\002'/<red>}
  printf '%s=%s|%s|%s\n' "$1" "$st" "${e//$'\001\e[0m\002'/<off>}" "$PS1"
}
show write 3
export ENVMGR_PROFILE=homel4b
show both 0
ENVMGR_CONFIG_SERVER=mine; show override 0; unset ENVMGR_CONFIG_SERVER
ENVMGR_HOME=$T_OTHER
show read 0
PS1='theme> '; show theme 0
ENVMGR_PROFILE='a$(touch pwned)` + "`id`" + `\w%n*é b'; ENVMGR_CONFIG_SERVER='$(x)!\u'; show evil 0
unset ENVMGR_PROFILE ENVMGR_CONFIG_SERVER; ENVMGR_HOME=$T_OTHER/none; show none 0
`
	ref := "${__envmgr_ps1-}"
	base := `\$?=$? > ` + ref
	check(t, runShell(t, r, driver, ".sh", bash, "--noprofile", "--norc"),
		"write=3|<red>cfg:home-admin!<off> |"+base,
		"both=0|envmgr:homel4b <red>cfg:home-admin!<off> |"+base,
		"override=0|envmgr:homel4b cfg:mine |"+base,
		"read=0|envmgr:homel4b cfg:home |"+base,
		"theme=0|envmgr:homel4b cfg:home |theme> "+ref,
		"evil=0|envmgr:atouchpwnedidwnb cfg:xu |theme> "+ref,
		"none=0||theme> "+ref,
	)
}

func TestZsh(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("no zsh")
	}
	r := setup(t, shell.Zsh, ".zsh")
	const driver = `setopt prompt_subst ksh_arrays sh_word_split no_unset
RPROMPT='%T'
. "$T_SNIPPET"
. "$T_HOOK"
. "$T_SNIPPET"
show() {
  local f st
  for f in "${precmd_functions[@]}"; do (exit $2); $f; st=$?; done
  print -r -- "$1=$st|${RPROMPT//\%\{\%\}/}"
}
show write 3
export ENVMGR_PROFILE=homel4b
show both 0
ENVMGR_CONFIG_SERVER=mine; show override 0; unset ENVMGR_CONFIG_SERVER
ENVMGR_HOME=$T_OTHER
show read 0
RPROMPT="new $RPROMPT end"; show theme 0
RPROMPT=
ENVMGR_PROFILE='a$(touch pwned)` + "`id`" + `\w%n*é b'; ENVMGR_CONFIG_SERVER='$(x)!%F'; show evil 0
unset ENVMGR_PROFILE ENVMGR_CONFIG_SERVER; ENVMGR_HOME=$T_OTHER/none; show none 0
print -r -- "${precmd_functions[*]}"
setopt prompt_bang
ENVMGR_HOME=$T_HOME; show bang 0
print -rP -- "shown=$RPROMPT" | sed $'s/\e\\[[0-9;]*m//g'
`
	check(t, runShell(t, r, driver, ".zsh", zsh, "-f"),
		"write=3|%T %F{red}cfg:home-admin!%f",
		"both=0|%T envmgr:homel4b %F{red}cfg:home-admin!%f",
		"override=0|%T envmgr:homel4b cfg:mine",
		"read=0|%T envmgr:homel4b cfg:home",
		"theme=0|new %T end envmgr:homel4b cfg:home",
		"evil=0|envmgr:atouchpwnedidwnb cfg:xF",
		"none=0|",
		"__envmgr_hook __envmgr_prompt",
		"bang=0|%F{red}cfg:home-admin!!%f",
		"shown=cfg:home-admin!",
	)
}

func TestPowerShell(t *testing.T) {
	const load = `
$s = { Get-Content -Raw -LiteralPath $env:T_SNIPPET | Invoke-Expression }
$h = { Get-Content -Raw -LiteralPath $env:T_HOOK | Invoke-Expression }
`
	const driver = `
function show($n) { [Console]::Out.Write("$n=" + ((prompt) -replace [char]27, 'ESC') + "` + "`n" + `") }
$global:LASTEXITCODE = 7
Get-Item nosuchfile -ErrorAction SilentlyContinue; $a = prompt
[Console]::Out.Write("status=$($a -replace [char]27, 'ESC')` + "`n" + `")
$env:ENVMGR_PROFILE = 'homel4b'; show both
$env:ENVMGR_CONFIG_SERVER = 'mine'; show override; $env:ENVMGR_CONFIG_SERVER = $null
$env:ENVMGR_HOME = $env:T_OTHER; show read
$env:ENVMGR_PROFILE = 'a$(x)` + "`" + `n"b c'; $env:ENVMGR_CONFIG_SERVER = ';$(y)!'; show evil
$env:ENVMGR_PROFILE = $null; $env:ENVMGR_CONFIG_SERVER = $null; $env:ENVMGR_HOME = $env:T_OTHER + 'none'; show none
`
	const orig = "Set-StrictMode -Version Latest\nfunction global:prompt { \"$?,$global:LASTEXITCODE> \" }\n"
	found := false
	for _, exe := range []string{"powershell", "pwsh"} {
		if _, err := exec.LookPath(exe); err != nil {
			continue
		}
		found = true
		for name, order := range map[string]string{
			"alone":      ". $s; . $s",
			"hook first": ". $h; . $s; . $h; . $s",
			"hook last":  ". $s; . $h; . $s; . $h",
			"wrapped":    ". $s; $global:w = $function:prompt; function global:prompt { & $global:w }; . $s",
		} {
			t.Run(exe+" "+name, func(t *testing.T) {
				r := setup(t, shell.PowerShell, ".ps1")
				got := runShell(t, r, orig+load+order+driver, ".ps1", exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File")
				// Colour depends on what the host says it supports.
				got = strings.NewReplacer("ESC[31m", "", "ESC[0m", "").Replace(got)
				check(t, got,
					"status=False,7> cfg:home-admin! ",
					"both=True,7> envmgr:homel4b cfg:home-admin! ",
					"override=True,7> envmgr:homel4b cfg:mine ",
					"read=True,7> envmgr:homel4b cfg:home ",
					"evil=True,7> envmgr:axnbc cfg:y ",
					"none=True,7> ",
				)
			})
		}
	}
	if !found {
		t.Skip("no PowerShell")
	}
}
