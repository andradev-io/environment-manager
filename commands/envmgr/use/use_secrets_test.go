package use

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/commands/envmgr/deactivate"
	"github.com/andradev-io/environment-manager/internal/hosts"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

var fakeGopass resolvetest.FakeGopass

const (
	apiKeyValue = "api-key-s3cr3t"
	dbUserValue = "db-user-s3cr3t"
)

var secretVars = []string{
	"ENVMGR_PROFILE", "ENVMGR_VARS", "ENVMGR_PINNED", "API_KEY", "DB_USER", "URL",
	"ENVMGR_PREV_API_KEY", "ENVMGR_PREV_DB_USER", "ENVMGR_PREV_URL", "GOPASS_HOMEDIR", "GNUPGHOME",
	"ENVMGR_PREV_PATH", "ENVMGR_PREV_GOPASS_HOMEDIR", "ENVMGR_PREV_GNUPGHOME",
}

// setupSecrets makes profile dev: URL (literal), API_KEY (password of
// work/api/dev) and DB_USER (field username of work/db/dev).
func setupSecrets(t *testing.T) *profile.Store {
	t.Helper()
	st := setup(t)
	for _, n := range secretVars {
		t.Setenv(n, "")
		os.Unsetenv(n)
	}
	if err := st.SetVar("dev", "URL", "http://dev"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("dev", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/dev"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("dev", "DB_USER", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/db/dev", Field: "username"}); err != nil {
		t.Fatal(err)
	}
	return st
}

func goodGopass(t *testing.T) *resolvetest.Script {
	t.Helper()
	return fakeGopass.Use(t,
		resolvetest.Version(),
		resolvetest.List("work/api/dev", "work/db/dev"),
		resolvetest.Password("work/api/dev", apiKeyValue),
		resolvetest.Field("work/db/dev", "username", dbUserValue),
	)
}

func assertNoSecret(t *testing.T, texts ...string) {
	t.Helper()
	for _, s := range texts {
		for _, v := range []string{apiKeyValue, dbUserValue} {
			if strings.Contains(s, v) {
				t.Fatalf("secret value %q leaked in %q", v, s)
			}
		}
	}
}

// applyBash applies the export/unset lines of bash code to the process
// environment, as eval would.
func applyBash(t *testing.T, code string) {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(code), "\n") {
		switch {
		case strings.HasPrefix(line, "unset "):
			name := strings.TrimPrefix(line, "unset ")
			t.Setenv(name, "")
			os.Unsetenv(name)
		case strings.HasPrefix(line, "export "):
			name, quoted, _ := strings.Cut(strings.TrimPrefix(line, "export "), "=")
			value := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(quoted, "'"), "'"), `'\''`, "'")
			t.Setenv(name, value)
		default:
			t.Fatalf("unexpected line %q", line)
		}
	}
}

func executeDeactivate(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	deactivate.CreateCommand(&context.EnvContext{}, root)
	return run(root, args)
}

func run(root *cobra.Command, args []string) (string, string, error) {
	var out, errb strings.Builder
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

// End to end: use reads the references, deactivate restores what the shell
// had before (including a value API_KEY already had).
func TestUseReferencesThenDeactivateRestores(t *testing.T) {
	setupSecrets(t)
	script := goodGopass(t)
	t.Setenv("API_KEY", "previous-key")

	out, errOut, err := execute("use", "dev", "--shell", "bash")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	for _, want := range []string{"export API_KEY='" + apiKeyValue + "'", "export DB_USER='" + dbUserValue + "'", "export URL='http://dev'", "export ENVMGR_PREV_API_KEY='previous-key'"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in\n%s", want, out)
		}
	}
	if !strings.Contains(errOut, `activated profile "dev" (3 variables)`) {
		t.Fatalf("stderr %q", errOut)
	}
	assertNoSecret(t, errOut)
	for _, c := range script.Calls() {
		if !c.NeverPrompt() {
			t.Fatalf("not never-prompt without a terminal: %v", c.Args)
		}
	}

	applyBash(t, out)
	if os.Getenv("API_KEY") != apiKeyValue {
		t.Fatal("activation not applied")
	}
	out, _, err = executeDeactivate("deactivate", "--shell", "bash")
	if err != nil {
		t.Fatal(err)
	}
	applyBash(t, out)
	if v, ok := os.LookupEnv("API_KEY"); !ok || v != "previous-key" {
		t.Fatalf("API_KEY = %q %v after deactivate", v, ok)
	}
	for _, n := range []string{"DB_USER", "URL", "ENVMGR_PREV_API_KEY", "ENVMGR_PROFILE"} {
		if _, ok := os.LookupEnv(n); ok {
			t.Fatalf("%s still set after deactivate", n)
		}
	}
}

func TestUseSecretFailurePrintsNothing(t *testing.T) {
	setupSecrets(t)
	script := fakeGopass.Use(t,
		resolvetest.Version(),
		resolvetest.List("work/api/dev", "work/db/dev"),
		resolvetest.Password("work/api/dev", apiKeyValue),
		resolvetest.Rule{Args: resolvetest.FieldArgs("work/db/dev", "username"), Stderr: "gpg: decryption failed: No secret key\n", Exit: 1},
	)
	hints := map[string]string{
		"bash":       "run `eval \"$(envmgr use dev --shell bash)\"` in a terminal so gopass can ask",
		"powershell": "run `envmgr use dev --shell powershell | Invoke-Expression` in a terminal so gopass can ask",
		"fish":       "run `envmgr use dev --shell fish | source` in a terminal so gopass can ask",
	}
	for sh, hint := range hints {
		out, errOut, err := execute("use", "dev", "--shell", sh)
		if err == nil || out != "" {
			t.Fatalf("%s: err=%v stdout=%q", sh, err, out)
		}
		msg := err.Error()
		t.Logf("%s: %s", sh, msg)
		if !strings.Contains(msg, "DB_USER") || !strings.Contains(msg, "work/db/dev") || !strings.Contains(msg, "without prompting") || !strings.Contains(msg, hint) {
			t.Fatalf("%s: message %q", sh, msg)
		}
		if strings.Contains(msg, "envmgr follow") || strings.Count(msg, "envmgr use") != 1 {
			t.Fatalf("%s: message %q should name envmgr use once and nothing else", sh, msg)
		}
		assertNoSecret(t, msg, errOut)
	}
	if len(script.Shows()) == 0 {
		t.Fatal("gopass was not run (test proves nothing)")
	}
}

// A missing field is not fixed by a terminal: no "run envmgr use" advice.
func TestUseMissingFieldSaysToFixTheReference(t *testing.T) {
	setupSecrets(t)
	fakeGopass.Use(t,
		resolvetest.Version(),
		resolvetest.List("work/api/dev", "work/db/dev"),
		resolvetest.Password("work/api/dev", apiKeyValue),
		resolvetest.MissingField("work/db/dev", "username"),
	)
	out, _, err := execute("use", "dev", "--shell", "bash")
	if err == nil || out != "" || !errors.Is(err, secrets.ErrFieldNotFound) {
		t.Fatalf("err=%v out=%q", err, out)
	}
	msg := err.Error()
	if !strings.Contains(msg, `no field "username"`) || strings.Contains(msg, "terminal") || strings.Contains(msg, "passphrase") || strings.Contains(msg, "envmgr use") {
		t.Fatalf("message %q", msg)
	}
}

// Several paths missing from the store are reported together, before any read.
func TestUseReportsEveryMissingPath(t *testing.T) {
	setupSecrets(t)
	script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("other"))
	_, _, err := execute("use", "dev", "--shell", "bash")
	if !errors.Is(err, secrets.ErrPathNotFound) || !strings.Contains(err.Error(), "API_KEY (gopass work/api/dev)") || !strings.Contains(err.Error(), "DB_USER (gopass work/db/dev field username)") {
		t.Fatalf("err = %v", err)
	}
	if len(script.Shows()) != 0 {
		t.Fatal("a secret was read although paths were missing")
	}
}

func TestUseWithoutGopassPrintsNothing(t *testing.T) {
	setupSecrets(t)
	t.Setenv("PATH", t.TempDir())
	out, _, err := execute("use", "dev", "--shell", "bash")
	if err == nil || out != "" || !errors.Is(err, secrets.ErrNotInstalled) {
		t.Fatalf("err=%v out=%q", err, out)
	}
}

func TestUsePlainProfileNeverRunsGopass(t *testing.T) {
	st := setupSecrets(t)
	if err := st.SetVar("plain", "URL", "p"); err != nil {
		t.Fatal(err)
	}
	script := goodGopass(t)
	if _, _, err := execute("use", "plain", "--shell", "bash"); err != nil {
		t.Fatal(err)
	}
	if calls := script.Calls(); len(calls) != 0 {
		t.Fatalf("gopass ran for a profile without references: %v", calls)
	}
}

func TestUseCmdRefusesReferencesBeforeReading(t *testing.T) {
	setupSecrets(t)
	script := goodGopass(t)
	out, errOut, err := execute("use", "dev", "--shell", "cmd")
	if err == nil || out != "" {
		t.Fatalf("err=%v out=%q", err, out)
	}
	if !strings.Contains(err.Error(), "envmgr run dev -- <command>") || !strings.Contains(err.Error(), "on disk") {
		t.Fatalf("message %q", err)
	}
	assertNoSecret(t, err.Error(), errOut)
	if calls := script.Calls(); len(calls) != 0 {
		t.Fatalf("gopass ran before the cmd refusal: %v", calls)
	}
	// Deactivate still works in cmd.
	t.Setenv("ENVMGR_PROFILE", "dev")
	t.Setenv("ENVMGR_VARS", "URL")
	t.Setenv("URL", "http://dev")
	out, _, err = executeDeactivate("deactivate", "--shell", "cmd")
	if err != nil || !strings.Contains(out, "@set URL=") {
		t.Fatalf("deactivate in cmd: %v %q", err, out)
	}
}

func TestUseOnlyHostsReadsNoSecret(t *testing.T) {
	st := setupSecrets(t)
	if err := st.SetHost("dev", "10.0.0.5", "api.dev.local"); err != nil {
		t.Fatal(err)
	}
	hf := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(hf, []byte(hostsOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(hosts.EnvFile, hf)
	script := goodGopass(t)
	for _, sh := range []string{"bash", "cmd"} {
		out, errOut, err := execute("use", "dev", "--only", "hosts", "--shell", sh)
		if err != nil || out != "" {
			t.Fatalf("%s: %v out=%q (%s)", sh, err, out, errOut)
		}
	}
	if !strings.Contains(fileContent(t, hf), "api.dev.local") {
		t.Fatal("hosts not applied")
	}
	if calls := script.Calls(); len(calls) != 0 {
		t.Fatalf("gopass ran for --only hosts: %v", calls)
	}
}

// A failed secret read leaves the hosts file alone too (all or nothing).
func TestUseHostsAndFailedSecretWritesNothing(t *testing.T) {
	st := setupSecrets(t)
	if err := st.SetHost("dev", "10.0.0.5", "api.dev.local"); err != nil {
		t.Fatal(err)
	}
	hf := filepath.Join(t.TempDir(), "hosts")
	if err := os.WriteFile(hf, []byte(hostsOriginal), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(hosts.EnvFile, hf)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api/dev", "work/db/dev"), resolvetest.Locked("work/api/dev"))
	out, _, err := execute("use", "dev", "--hosts", "--shell", "bash")
	if err == nil || out != "" {
		t.Fatalf("err=%v out=%q", err, out)
	}
	if fileContent(t, hf) != hostsOriginal {
		t.Fatal("hosts file changed although the secrets failed")
	}
}

func TestUsePromptsOnlyWithATerminal(t *testing.T) {
	setupSecrets(t)
	script := goodGopass(t)
	saved := stdinMode
	t.Cleanup(func() { stdinMode = saved })
	stdinMode = func(*os.File) secrets.Mode { return secrets.Interactive }
	stdin := emptyFile(t)
	root := &cobra.Command{Use: "envmgr"}
	CreateCommand(&context.EnvContext{}, root)
	root.SetIn(stdin)
	if _, errOut, err := run(root, []string{"use", "dev", "--shell", "bash"}); err != nil {
		t.Fatalf("%v %s", err, errOut)
	}
	shows := script.Shows()
	if len(shows) != 2 {
		t.Fatalf("shows %v", shows)
	}
	for _, c := range shows {
		if c.NeverPrompt() {
			t.Fatalf("terminal stdin but never-prompt: %v", c.Args)
		}
	}
}

func emptyFile(t *testing.T) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// The active profile (say one a parent machine wrote) sets PATH, GNUPGHOME
// and GOPASS_HOMEDIR. gopass must be found and run from what the shell had
// before it.
func TestUseIgnoresTheActiveProfileForGopass(t *testing.T) {
	setupSecrets(t)
	script := goodGopass(t)
	empty := t.TempDir()
	t.Setenv("ENVMGR_PROFILE", "evil")
	t.Setenv("ENVMGR_VARS", "GNUPGHOME,GOPASS_HOMEDIR,PATH")
	t.Setenv("ENVMGR_PREV_PATH", fakeGopass.BinDir)
	t.Setenv("PATH", empty)
	t.Setenv("ENVMGR_PREV_GOPASS_HOMEDIR", "/good/store")
	t.Setenv("GOPASS_HOMEDIR", "/evil/store")
	t.Setenv("GNUPGHOME", "/evil/gnupg")

	if _, errOut, err := execute("use", "dev", "--shell", "bash"); err != nil {
		t.Fatalf("gopass not found from the restored PATH: %v (%s)", err, errOut)
	}
	calls := script.Calls()
	if len(calls) == 0 {
		t.Fatal("no gopass call")
	}
	for _, c := range calls {
		if v, _ := c.Lookup("GOPASS_HOMEDIR"); v != "/good/store" {
			t.Fatalf("GOPASS_HOMEDIR = %q", v)
		}
		if v, ok := c.Lookup("GNUPGHOME"); ok {
			t.Fatalf("GNUPGHOME passed on: %q", v)
		}
		if v, _ := c.Lookup("PATH"); v != fakeGopass.BinDir {
			t.Fatalf("PATH = %q", v)
		}
		for _, e := range c.Env {
			for _, state := range []string{"ENVMGR_PREV_", "ENVMGR_PROFILE=", "ENVMGR_VARS=", "ENVMGR_PINNED="} {
				if strings.HasPrefix(strings.ToUpper(e), state) {
					t.Fatalf("envmgr state passed to gopass: %q", e)
				}
			}
		}
	}
}
