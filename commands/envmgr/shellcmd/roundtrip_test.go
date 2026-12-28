package shellcmd

// Round trips: "envmgr shell" starts the real shell, with startup files in a
// temporary home, and commands on its stdin print the environment it ended up
// with. Each test skips when its shell is not installed.

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// The profile of the round trips. The startup files export WINS and SAME (with
// the profile's own value), remove GONE and set ONLY_RC.
var tripVars = map[string]string{
	"WINS":  "it's \"quoted\" $HOME `id` %PATH% \\ ;& end",
	"GONE":  "  two  words ",
	"UNI":   "h\u00e9llo \u2713 \u65e5\u672c \u2019",
	"MULTI": "a\nb",
	"SAME":  "same",
	"PLAIN": "plain",
}

func trip(t *testing.T) (home, tmp string) {
	t.Helper()
	store, home, tmp := setup(t)
	save(t, store, "dev", tripVars)
	for n, v := range map[string]string{"WINS": "before", "GONE": "before", "SAME": "before"} {
		t.Setenv(n, v)
	}
	return home, tmp
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// enter runs "envmgr shell dev --shell <name>" with script on stdin, which
// must end with "exit 7", and returns its output.
func enter(t *testing.T, name, script string) string {
	t.Helper()
	code := -1
	replace(t, &exit, func(c int) { code = c })
	run := start
	replace(t, &start, func(c *exec.Cmd) error { detach(c); return run(c) })
	out, errOut, err := execute(strings.NewReader(script), "dev", "--shell", name)
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	if code != 7 {
		t.Fatalf("exit code %d, want the shell's 7\nstdout:\n%s\nstderr:\n%s", code, out, errOut)
	}
	return out
}

func parseEnv0(out string) map[string]string {
	env := map[string]string{}
	for _, e := range strings.Split(out, "\x00") {
		if n, v, ok := strings.Cut(e, "="); ok {
			env[n] = v
		}
	}
	return env
}

func checkTrip(t *testing.T, env map[string]string) {
	t.Helper()
	for n, want := range tripVars {
		if env[n] != want {
			t.Errorf("%s = %q, want the profile's %q", n, env[n], want)
		}
	}
	for n, want := range map[string]string{
		"ONLY_RC": "rc", "ENVMGR_PROFILE": "dev", "ENVMGR_PINNED": "1",
		"ENVMGR_VARS": "GONE,MULTI,PLAIN,SAME,UNI,WINS",
	} {
		if env[n] != want {
			t.Errorf("%s = %q, want %q", n, env[n], want)
		}
	}
	for n := range env {
		if strings.HasPrefix(strings.ToUpper(n), "ENVMGR_SHELL_") || strings.HasPrefix(n, "__envmgr_shell") {
			t.Errorf("%s is left in the shell", n)
		}
	}
	// deactivate: every variable gets the value from before the profile,
	// whatever the startup file did to it; one that had none is removed.
	shell.Apply(env, shell.DeactivateOps(shell.MapLookup(env)))
	for _, n := range []string{"WINS", "SAME", "GONE"} {
		if env[n] != "before" {
			t.Errorf("after deactivate %s = %q, want %q", n, env[n], "before")
		}
	}
	for _, n := range []string{"PLAIN", "UNI", "MULTI", "ENVMGR_PROFILE"} {
		if v, ok := env[n]; ok {
			t.Errorf("after deactivate %s = %q", n, v)
		}
	}
}

func checkTempGone(t *testing.T, tmp, inShell string) {
	t.Helper()
	if inShell != "" {
		t.Errorf("while the shell ran, the temp folder still had %q", inShell)
	}
	entries, _ := os.ReadDir(tmp)
	var left []string
	for _, e := range entries {
		// PowerShell's .NET runtime makes this one in $TMPDIR (macOS), not envmgr.
		if e.Name() != ".dotnet" {
			left = append(left, e.Name())
		}
	}
	if len(left) != 0 {
		t.Errorf("left in the temp folder: %v", left)
	}
}

// posixRC is hostile on purpose: strict options, and aliases and functions
// over the commands the init code needs.
const posixRC = `export WINS='from rc' SAME=same ONLY_RC=rc
unset GONE
alias unset=false export=false rm=false local=false
export() { return 1; }
unset() { return 1; }
set -eu
`

const posixDump = `TMP_LEFT=$(command ls -A "$TMPDIR")
builtin export TMP_LEFT
command env -0
exit 7
`

// needBash skips without a bash. On Windows it puts Git Bash behind the
// Windows folders in PATH, so the WSL launcher comes first and must be skipped.
func needBash(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		dir := `C:\Program Files\Git\usr\bin`
		if _, err := os.Stat(filepath.Join(dir, "bash.exe")); err != nil {
			t.Skip("Git Bash is not installed")
		}
		t.Setenv("PATH", os.Getenv("PATH")+";"+dir)
		t.Setenv("MSYSTEM", "MINGW64") // its prompt needs it under set -u
		return
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
}

func TestRoundTripBash(t *testing.T) {
	needBash(t)
	home, tmp := trip(t)
	write(t, filepath.Join(home, ".bashrc"), posixRC)
	env := parseEnv0(enter(t, "bash", posixDump))
	checkTempGone(t, tmp, env["TMP_LEFT"])
	checkTrip(t, env)
}

func TestRoundTripBashWithoutStartupFile(t *testing.T) {
	needBash(t)
	_, tmp := trip(t)
	env := parseEnv0(enter(t, "bash", posixDump))
	checkTempGone(t, tmp, env["TMP_LEFT"])
	if env["WINS"] != tripVars["WINS"] || env["ENVMGR_PREV_WINS"] != "before" || env["ENVMGR_PREV_GONE"] != "before" {
		t.Errorf("env %q", env)
	}
}

// A startup file that builds on the profile's value, or removes its backup:
// the backup is still the value from before the profile, none when it had none.
func TestRoundTripBashStartupFileBuildsOnValue(t *testing.T) {
	needBash(t)
	home, _ := trip(t)
	write(t, filepath.Join(home, ".bashrc"), "export WINS=\"/rc:$WINS\" PLAIN=\"/rc:$PLAIN\"\nunset ENVMGR_PREV_SAME\n")
	env := parseEnv0(enter(t, "bash", posixDump))
	shell.Apply(env, shell.DeactivateOps(shell.MapLookup(env)))
	if env["WINS"] != "before" || env["SAME"] != "before" {
		t.Errorf("after deactivate WINS=%q SAME=%q", env["WINS"], env["SAME"])
	}
	if v, ok := env["PLAIN"]; ok {
		t.Errorf("after deactivate PLAIN=%q", v)
	}
}

// A startup file that activates another profile does not leave its name on
// this profile's values.
func TestRoundTripBashStartupFileActivates(t *testing.T) {
	needBash(t)
	home, _ := trip(t)
	write(t, filepath.Join(home, ".bashrc"), "export ENVMGR_PROFILE=other ENVMGR_VARS=X,WINS WINS=o X=o\nunset ENVMGR_PINNED ENVMGR_REV\n")
	env := parseEnv0(enter(t, "bash", posixDump))
	if env["ENVMGR_PROFILE"] != "dev" || env["ENVMGR_PINNED"] != "1" || env["ENVMGR_REV"] == "" || !strings.Contains(env["ENVMGR_VARS"], "PLAIN") || env["WINS"] != tripVars["WINS"] {
		t.Errorf("env %q", env)
	}
}

// Git Bash rewrites PATH to its own form on start; setting it again must not
// bring the Windows form back.
func TestRoundTripGitBashPath(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Git Bash only")
	}
	needBash(t)
	store, home, _ := setup(t)
	save(t, store, "dev", map[string]string{"PATH": `C:\envmgr test;` + os.Getenv("PATH")})
	write(t, filepath.Join(home, ".bashrc"), "PATH=/rc:$PATH\n")
	out := enter(t, "bash", "echo \"PATH=$PATH\"\ncommand env | command grep -ic '^path='\necho \"PREV=$ENVMGR_PREV_PATH\"\nexit 7\n")
	// Git's bin\bash.exe, the bash found first on some machines (CI), is a wrapper
	// that puts its own folders in front of whatever PATH it gets.
	path, _, _ := strings.Cut(strings.TrimPrefix(out, "PATH="), "\n")
	// What "deactivate" gives back is in Git Bash's form too.
	out, prev, _ := strings.Cut(out, "PREV=")
	if !strings.HasPrefix(prev, "/") || strings.Contains(prev, ";") {
		t.Errorf("ENVMGR_PREV_PATH %q", prev)
	}
	if !strings.Contains(":"+path, ":/c/envmgr test:/c/") || strings.Contains(":"+path, ":/rc:") || !strings.HasSuffix(out, "\n1\n") {
		t.Errorf("out %q", out)
	}
}

func needZsh(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("zsh"); err != nil {
		t.Skip("zsh not on PATH")
	}
}

const zshDump = `builtin export SEEN_ZDOTDIR="${ZDOTDIR-unset}" SEEN_HISTFILE="$HISTFILE" SEEN_NAMES="${(k)parameters[(I)__envmgr_*]}${(k)functions[(I)__envmgr_*]}"
` + posixDump

func TestRoundTripZsh(t *testing.T) {
	needZsh(t)
	home, tmp := trip(t)
	write(t, filepath.Join(home, ".zshrc"), posixRC)
	env := parseEnv0(enter(t, "zsh", zshDump))
	checkTempGone(t, tmp, env["TMP_LEFT"])
	if env["SEEN_ZDOTDIR"] != "unset" || strings.HasPrefix(env["SEEN_HISTFILE"], tmp) || env["SEEN_NAMES"] != "" {
		t.Errorf("ZDOTDIR %q HISTFILE %q names %q", env["SEEN_ZDOTDIR"], env["SEEN_HISTFILE"], env["SEEN_NAMES"])
	}
	checkTrip(t, env)
}

// The user's .zshenv moves ZDOTDIR and turns strict options on. HISTFILE is set
// as macOS's /etc/zshrc does it, inside the temporary ZDOTDIR.
func TestRoundTripZshOwnZdotdir(t *testing.T) {
	needZsh(t)
	home, tmp := trip(t)
	own := filepath.Join(home, "zsh config")
	write(t, filepath.Join(home, ".zshenv"), "ZDOTDIR=\"$HOME/zsh config\"\nHISTFILE=$__envmgr_shell_dir/.zsh_history\nset -eu\n")
	write(t, filepath.Join(home, ".zshrc"), "export WRONG_FILE=1\n")
	write(t, filepath.Join(own, ".zshrc"), "export RC_SAW=\"$ZDOTDIR|$HISTFILE\"\n"+posixRC)
	env := parseEnv0(enter(t, "zsh", zshDump))
	checkTempGone(t, tmp, env["TMP_LEFT"])
	if hist := own + "/.zsh_history"; env["SEEN_ZDOTDIR"] != own || env["SEEN_HISTFILE"] != hist || env["RC_SAW"] != own+"|"+hist || env["WRONG_FILE"] != "" {
		t.Errorf("ZDOTDIR %q HISTFILE %q rc saw %q", env["SEEN_ZDOTDIR"], env["SEEN_HISTFILE"], env["RC_SAW"])
	}
	checkTrip(t, env)
}

// ZDOTDIR from the environment, startup files that fail half way and a
// read-only variable: the other values are still set.
func TestRoundTripZshBrokenStartupFile(t *testing.T) {
	needZsh(t)
	home, tmp := trip(t)
	own := filepath.Join(home, "z")
	t.Setenv("ZDOTDIR", own)
	write(t, filepath.Join(own, ".zshrc"), "typeset -r PLAIN=fixed\n"+posixRC+"echo /no/such/glob*\nexport AFTER=1\n")
	env := parseEnv0(enter(t, "zsh", zshDump))
	checkTempGone(t, tmp, env["TMP_LEFT"])
	if env["SEEN_ZDOTDIR"] != own || env["ZDOTDIR"] != own || env["WINS"] != tripVars["WINS"] || env["UNI"] != tripVars["UNI"] || env["ENVMGR_PREV_WINS"] != "before" {
		t.Errorf("env %q", env)
	}
}

// setopt no_rcs in .zshenv turns .zshrc off: the values are set all the same.
func TestRoundTripZshNoRcs(t *testing.T) {
	needZsh(t)
	home, tmp := trip(t)
	write(t, filepath.Join(home, ".zshenv"), posixRC+"setopt no_rcs\n")
	env := parseEnv0(enter(t, "zsh", zshDump))
	checkTempGone(t, tmp, env["TMP_LEFT"])
	if env["SEEN_ZDOTDIR"] != "unset" || env["SEEN_NAMES"] != "" {
		t.Errorf("ZDOTDIR %q names %q", env["SEEN_ZDOTDIR"], env["SEEN_NAMES"])
	}
	checkTrip(t, env)
}

func TestRoundTripFish(t *testing.T) {
	if _, err := exec.LookPath("fish"); err != nil {
		t.Skip("fish not on PATH")
	}
	home, tmp := trip(t)
	write(t, filepath.Join(home, ".config", "fish", "config.fish"), "set -gx WINS 'from rc'\nset -gx SAME same\nset -gx ONLY_RC rc\nset -e GONE\n")
	env := parseEnv0(enter(t, "fish", "command env -0\nexit 7\n"))
	checkTempGone(t, tmp, "")
	checkTrip(t, env)
}

// powershellProfile is strict and hides the cmdlets an init code might use.
const powershellProfile = `Set-StrictMode -Version Latest; $ErrorActionPreference = 'Stop'; ` +
	`$env:WINS = 'from rc'; $env:SAME = 'same'; $env:ONLY_RC = 'rc'; $env:GONE = $null; ` +
	`function Set-Item { throw 'mine' }; function Remove-Item { throw 'mine' }`

// powershellDump prints an empty line first: pwsh on Linux and macOS writes a
// terminal code in front of a command's first line, which would hide a variable
// (a random one, as .NET lists them in no fixed order).
const powershellDump = `''; foreach ($e in [Environment]::GetEnvironmentVariables().GetEnumerator()) { 'ENV:' + $e.Key + '=' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($e.Value)) }
exit 7
`

func roundTripPowerShell(t *testing.T, name string) {
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not on PATH", name)
	}
	home, tmp := trip(t)
	if runtime.GOOS == "windows" {
		// The profile files are in the Documents known folder, whatever HOME
		// says: never run the real user's. The same code runs just before the
		// init code instead.
		replace(t, &start, func(c *exec.Cmd) error {
			for i, a := range c.Args {
				if a == "-Command" {
					c.Args[i+1] = powershellProfile + "; " + c.Args[i+1]
					break
				}
			}
			c.Args = append([]string{c.Args[0], "-NoProfile"}, c.Args[1:]...)
			return c.Run()
		})
	} else {
		write(t, filepath.Join(home, ".config", "powershell", "profile.ps1"), powershellProfile+"\n")
	}
	env := map[string]string{}
	for _, l := range strings.Split(enter(t, name, powershellDump), "\n") {
		n, v, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(l), "ENV:"), "=")
		if !ok || !strings.HasPrefix(l, "ENV:") {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			t.Fatalf("bad line %q", l)
		}
		env[n] = string(b)
	}
	checkTempGone(t, tmp, "")
	checkTrip(t, env)
}

func TestRoundTripPwsh(t *testing.T) { roundTripPowerShell(t, "pwsh") }

func TestRoundTripWindowsPowerShell(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows PowerShell only on Windows")
	}
	roundTripPowerShell(t, "powershell")
}

// cmd has no startup file: the environment as it is. Its output is in the
// console's code page, so only the ASCII values are compared.
func TestRoundTripCmd(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cmd only on Windows")
	}
	_, tmp := trip(t)
	env := map[string]string{}
	for _, l := range strings.Split(strings.ReplaceAll(enter(t, "cmd", "set\r\nexit 7\r\n"), "\r\n", "\n"), "\n") {
		if n, v, ok := strings.Cut(l, "="); ok {
			env[strings.ToUpper(n)] = v
		}
	}
	checkTempGone(t, tmp, "")
	for n, want := range map[string]string{
		"WINS": tripVars["WINS"], "GONE": tripVars["GONE"], "ENVMGR_PROFILE": "dev", "ENVMGR_PINNED": "1", "ENVMGR_PREV_WINS": "before",
	} {
		if env[n] != want {
			t.Errorf("%s = %q, want %q", n, env[n], want)
		}
	}
	for n := range env {
		if strings.HasPrefix(n, "ENVMGR_SHELL_") {
			t.Errorf("%s reached cmd", n)
		}
	}
}
