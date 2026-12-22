package shell

// Round trips for names that differ only by case (profile A sets API_KEY,
// profile B sets Api_Key), evaluated by a real shell. On Windows envmgr sees
// the environment case-insensitively (os.LookupEnv), whatever the shell.

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// envRunner evaluates code chunks in a fresh shell and returns its whole
// environment, names spelled as the shell holds them.
type envRunner func(t *testing.T, chunks []string) map[string]string

func caseTracked(name string) bool {
	u := strings.ToUpper(name)
	return u == "API_KEY" || u == EnvProfile || u == EnvRev || u == EnvVars || u == EnvPinned || strings.HasPrefix(u, PrevPrefix)
}

func runCaseRoundTrip(t *testing.T, kind Kind, run envRunner) {
	fold := runtime.GOOS == "windows"
	key := nameKey(fold)
	lookupOf := func(env map[string]string) LookupFunc {
		if fold {
			return foldEnv(env).lookup
		}
		return MapLookup(env)
	}
	tracked := func(env map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range env {
			if caseTracked(k) {
				out[key(k)] = v
			}
		}
		return out
	}
	a := profile.Profile{Name: "a", Vars: map[string]string{"API_KEY": "a-secret"}}
	b := profile.Profile{Name: "b", Vars: map[string]string{"Api_Key": "b-value"}}
	clear := []Op{}
	for _, n := range []string{"API_KEY", "Api_Key", EnvProfile, EnvRev, EnvVars, EnvPinned, PrevPrefix + "API_KEY", PrevPrefix + "Api_Key"} {
		clear = append(clear, unsetOp(n))
	}
	for _, initial := range []map[string]string{{}, {"API_KEY": "original"}} {
		prelude := append(append([]Op{}, clear...), opsSetting(initial)...)
		chunks := []string{mustRender(t, kind, prelude)}
		env := run(t, chunks)
		want := tracked(initial)
		if got := tracked(env); !reflect.DeepEqual(got, want) {
			t.Fatalf("prelude: got %q want %q", got, want)
		}
		for _, p := range []profile.Profile{a, b} {
			ops, err := useOps(lookupOf(env), p, true, fold)
			if err != nil {
				t.Fatal(err)
			}
			chunks = append(chunks, mustRender(t, kind, ops))
			env = run(t, chunks)
		}
		if v, _ := lookupOf(env)("Api_Key"); v != "b-value" {
			t.Fatalf("after use b: %q", tracked(env))
		}
		if names := holdsValue(env, "a-secret"); len(names) > 0 {
			t.Fatalf("a's secret kept in %v after use b: %q", names, tracked(env))
		}
		chunks = append(chunks, mustRender(t, kind, DeactivateOps(lookupOf(env))))
		env = run(t, chunks)
		if got := tracked(env); !reflect.DeepEqual(got, want) {
			t.Fatalf("after deactivate: got %q want %q", got, want)
		}
	}
}

func opsSetting(env map[string]string) []Op {
	ops := []Op{}
	for k, v := range env {
		ops = append(ops, setOp(k, v))
	}
	return ops
}

func mustRender(t *testing.T, kind Kind, ops []Op) string {
	t.Helper()
	code, err := Render(kind, ops)
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestRoundTripCaseVariantsPowerShell(t *testing.T) {
	ps, ok := findPowerShell()
	if !ok {
		t.Skip("powershell/pwsh not on PATH")
	}
	runCaseRoundTrip(t, PowerShell, func(t *testing.T, chunks []string) map[string]string {
		dir := t.TempDir()
		var s strings.Builder
		s.WriteString("$ErrorActionPreference = 'Stop'\n$ProgressPreference = 'SilentlyContinue'\n")
		for i, c := range chunks {
			f := filepath.Join(dir, fmt.Sprintf("step%d.ps1", i))
			if err := os.WriteFile(f, []byte(c), 0o600); err != nil {
				t.Fatal(err)
			}
			s.WriteString("Get-Content -LiteralPath " + PowerShellArg(f) + " | Invoke-Expression\n")
		}
		s.WriteString("Get-ChildItem env: | ForEach-Object { $_.Name + '=' + [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($_.Value)) }\n")
		cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-EncodedCommand", psEncoded(s.String()))
		out := map[string]string{}
		for _, l := range strings.Split(string(runCaptured(t, cmd)), "\n") {
			l = strings.TrimSpace(l)
			i := strings.IndexByte(l, '=')
			if i <= 0 {
				continue
			}
			v, err := base64.StdEncoding.DecodeString(l[i+1:])
			if err != nil {
				t.Fatalf("bad dump line %q", l)
			}
			out[l[:i]] = string(v)
		}
		return out
	})
}

// On Windows this is Git Bash: case-sensitive shell variables over a
// case-insensitive process environment.
func TestRoundTripCaseVariantsBash(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not on PATH")
	}
	probe(t, bash, "echo ok\n", "-s")
	runCaseRoundTrip(t, Bash, func(t *testing.T, chunks []string) map[string]string {
		var s strings.Builder
		s.WriteString("set -u\n")
		for _, c := range chunks {
			s.WriteString("eval \"$(cat <<'ENVMGR_EOF'\n" + c + "ENVMGR_EOF\n)\"\n")
		}
		s.WriteString("env -0\n")
		cmd := exec.Command(bash, "-s")
		cmd.Stdin = strings.NewReader(s.String())
		return parseNulEnv(runCaptured(t, cmd))
	})
}
