package promptcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/shell"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// segmentCase is one state of the environment and the text that `prompt status`
// and every snippet must show for it.
type segmentCase struct {
	name                 string
	profile, server, url string
	file                 string // content of the current-server file; "" writes none
	dir                  bool   // the current-server path is a folder (unreadable)
	want                 status
}

func segment(text, name, server string, write bool) status {
	return status{Segment: text, Profile: name, Server: server, Write: write}
}

var segmentCases = []segmentCase{
	{name: "none"},
	{name: "profile", profile: "homel4b", want: segment("envmgr:homel4b", "homel4b", "", false)},
	{name: "write", file: "home-admin write\n", want: segment("cfg:home-admin!", "", "home-admin", true)},
	{name: "read", profile: "p", file: "home read\n", want: segment("envmgr:p cfg:home", "p", "home", false)},
	{name: "noaccess", file: "home", want: segment("cfg:home", "", "home", false)},
	{name: "crlf", file: "home write\r\n", want: segment("cfg:home!", "", "home", true)},
	{name: "spaces", file: " \thome \t write \n", want: segment("cfg:home!", "", "home", true)},
	{name: "extra", file: "home write more\n", want: segment("cfg:home!", "", "home", true)},
	{name: "case", file: "home WRITE\n", want: segment("cfg:home", "", "home", false)},
	{name: "name", server: "mine", url: "https://u.example.invalid", file: "home write\n", want: segment("cfg:mine", "", "mine", false)},
	{name: "url", url: "https://u.example.invalid", file: "home write\n", want: segment("cfg:env-url", "", "env-url", false)},
	{name: "filter", profile: "a$(x)`\"b é_.-", server: ";$(y)!%F", want: segment("envmgr:axb_.- cfg:yF", "axb_.-", "yF", false)},
	{name: "filtered-away", profile: "$ !", server: "()", file: "home write\n"},
	{name: "empty", file: "\n"},
	{name: "garbled", file: "\x01\x02{}!! write\n"},
	{name: "unreadable", profile: "p", dir: true, want: segment("envmgr:p", "p", "", false)},
}

// caseHomes makes one envmgr home per case.
func caseHomes(t *testing.T) []string {
	t.Helper()
	root := t.TempDir()
	homes := make([]string, len(segmentCases))
	for i, c := range segmentCases {
		homes[i] = filepath.Join(root, strconv.Itoa(i))
		if err := os.Mkdir(homes[i], 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(homes[i], configsrc.CurrentServerFile)
		if c.dir {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		} else if c.file != "" {
			writeFile(t, path, c.file)
		}
	}
	return homes
}

func runStatus(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(&context.EnvContext{}, root)
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"prompt", "status"}, args...))
	err = root.Execute()
	return out.String(), errOut.String(), err
}

func TestStatus(t *testing.T) {
	homes := caseHomes(t)
	for i, c := range segmentCases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ENVMGR_HOME", homes[i])
			t.Setenv("ENVMGR_PROFILE", c.profile)
			t.Setenv(configsrc.EnvServerName, c.server)
			t.Setenv(configsrc.EnvServer, c.url)
			text := ""
			if c.want.Segment != "" {
				text = c.want.Segment + "\n"
			}
			for _, args := range [][]string{nil, {"--format", "text"}} {
				out, errOut, err := runStatus(t, args...)
				if err != nil || errOut != "" || out != text {
					t.Errorf("%v: err=%v stderr=%q out=%q, want %q", args, err, errOut, out, text)
				}
			}
			out, errOut, err := runStatus(t, "--format", "json")
			if err != nil || errOut != "" {
				t.Fatalf("json: err=%v stderr=%q", err, errOut)
			}
			if c.want.Segment == "" {
				if out != "" {
					t.Errorf("json: out=%q, want nothing", out)
				}
				return
			}
			var got status
			if err := json.Unmarshal([]byte(out), &got); err != nil || got != c.want {
				t.Errorf("json: err=%v got %+v, want %+v", err, got, c.want)
			}
		})
	}
}

func TestStatusDefaultHome(t *testing.T) {
	base := t.TempDir()
	for _, n := range []string{"HOME", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(n, base)
	}
	for _, n := range []string{"ENVMGR_HOME", "ENVMGR_PROFILE", configsrc.EnvServerName, configsrc.EnvServer} {
		t.Setenv(n, "")
	}
	config, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(config, "envmgr")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, configsrc.CurrentServerFile), "def read\n")
	if out, _, err := runStatus(t); err != nil || out != "cfg:def\n" {
		t.Errorf("err=%v out=%q", err, out)
	}
}

func TestStatusUsage(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	for _, args := range [][]string{{"--format", "yaml"}, {"extra"}} {
		// A usage error may print the usage, never a segment.
		if out, _, err := runStatus(t, args...); err == nil || strings.Contains(out, "cfg:") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
}

// snippetSegments runs every case through the snippet of shell k and compares
// the text it shows, without color, with the text `status` must print.
func snippetSegments(t *testing.T, k shell.Kind, ext, prelude string, quote func(string) string,
	set func(name, value string) string, show func(name string) string, argv ...string) {
	t.Helper()
	homes := caseHomes(t)
	r := setup(t, k, ext)
	var driver strings.Builder
	driver.WriteString(prelude)
	var want []string
	for i, c := range segmentCases {
		for _, kv := range [][2]string{
			{"ENVMGR_HOME", filepath.ToSlash(homes[i])},
			{"ENVMGR_PROFILE", c.profile},
			{configsrc.EnvServerName, c.server},
			{configsrc.EnvServer, c.url},
		} {
			driver.WriteString(set(kv[0], quote(kv[1])) + "\n")
		}
		driver.WriteString(show(c.name) + "\n")
		want = append(want, c.name+"="+c.want.Segment)
	}
	check(t, runShell(t, r, driver.String(), ext, argv...), want...)
}

func exportPosix(name, value string) string { return "export " + name + "=" + value }

func TestStatusMatchesBash(t *testing.T) {
	const prelude = `set -u
. "$T_SNIPPET"
show() {
  __envmgr_prompt
  local e=${__envmgr_ps1//$'\001\e[31m\002'/}
  e=${e//$'\001\e[0m\002'/}
  printf '%s=%s\n' "$1" "${e% }"
}
`
	snippetSegments(t, shell.Bash, ".sh", prelude, shell.BashQuote, exportPosix,
		func(n string) string { return "show " + n }, findBash(t), "--noprofile", "--norc")
}

func TestStatusMatchesZsh(t *testing.T) {
	zsh, err := exec.LookPath("zsh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("no zsh")
	}
	const prelude = `. "$T_SNIPPET"
show() {
  RPROMPT=
  __envmgr_prompt
  local e=${RPROMPT//\%\{\%\}/}
  e=${e//\%F\{red\}/}
  print -r -- "$1=${e//\%f/}"
}
`
	snippetSegments(t, shell.Zsh, ".zsh", prelude, shell.BashQuote, exportPosix,
		func(n string) string { return "show " + n }, zsh, "-f")
}

func TestStatusMatchesPowerShell(t *testing.T) {
	const prelude = `Get-Content -Raw -LiteralPath $env:T_SNIPPET | Invoke-Expression
function show($n) {
    $t = (__envmgr_prompt_text) -replace ([string][char]27 + '\[[0-9]+m'), ''
    [Console]::Out.Write("$n=" + "$t".TrimEnd() + [char]10)
}
`
	found := false
	for _, exe := range []string{"powershell", "pwsh"} {
		if _, err := exec.LookPath(exe); err != nil {
			continue
		}
		found = true
		t.Run(exe, func(t *testing.T) {
			snippetSegments(t, shell.PowerShell, ".ps1", prelude, shell.PowerShellQuote,
				func(name, value string) string { return "$env:" + name + " = " + value },
				func(n string) string { return "show " + n },
				exe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File")
		})
	}
	if !found {
		t.Skip("no PowerShell")
	}
}
