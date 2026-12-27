package synccmd_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/commands/envmgr/follow"
	"github.com/andradev-io/environment-manager/commands/envmgr/selectcmd"
	"github.com/andradev-io/environment-manager/commands/envmgr/synccmd"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) {
	// The tests compare the code without the Git Bash in-shell copies.
	os.Unsetenv("MSYSTEM")
	restore := synccmd.SetStdinModeForTest(func(*os.File) secrets.Mode { return secrets.NeverPrompt })
	code := resolvetest.Main(m, &fakeGopass)
	restore()
	os.Exit(code)
}

const prodSecret = "prod-s3cr3t"

// setupSecretSelection: "dev" (plain) is active in this shell, "prod" (with a
// reference) is selected machine-wide.
func setupSecretSelection(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	for _, k := range []string{"ENVMGR_PROFILE", "ENVMGR_VARS", "ENVMGR_PINNED", "URL", "API_KEY", "ENVMGR_PREV_URL", "ENVMGR_PREV_API_KEY"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	st := &profile.Store{Dir: home}
	if err := st.SetVar("dev", "URL", "devdev"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetVar("prod", "URL", "prodprod"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSecret("prod", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/prod"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute("select", "prod"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ENVMGR_PROFILE", "dev")
	t.Setenv("ENVMGR_VARS", "URL")
	t.Setenv("URL", "devdev")
}

func executeWithStdin(stdin *os.File, args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr"}
	ctx := &context.EnvContext{}
	selectcmd.CreateCommand(ctx, root)
	synccmd.CreateCommand(ctx, root)
	follow.CreateCommand(ctx, root)
	var out, errb bytes.Buffer
	root.SetIn(stdin)
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func emptyStdin(t *testing.T) *os.File {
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

// The hook's sync never prompts, even with a terminal on stdin, and a failed
// read says what this shell still has and how to retry for this shell.
func TestSyncSecretFailureKeepsTheShellAndSaysHowToRetry(t *testing.T) {
	setupSecretSelection(t)
	defer synccmd.SetStdinModeForTest(func(*os.File) secrets.Mode { return secrets.Interactive })()
	script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Locked("work/prod"))
	retry := map[string]string{
		"powershell": "Run: envmgr follow --shell powershell | Invoke-Expression",
		"bash":       `Run: eval "$(envmgr follow --shell bash)"`,
		"zsh":        `Run: eval "$(envmgr follow --shell zsh)"`,
		"fish":       "Run: envmgr follow --shell fish | source",
	}
	for sh, want := range retry {
		out, errOut, err := executeWithStdin(emptyStdin(t), "sync", "--shell", sh)
		if err == nil || out != "" {
			t.Fatalf("%s: err=%v stdout=%q", sh, err, out)
		}
		msg := err.Error()
		t.Logf("%s: %s", sh, msg)
		for _, part := range []string{`envmgr: profile "prod" NOT applied (API_KEY (gopass work/prod)`, `this shell still has "dev"`, want} {
			if !strings.Contains(msg, part) {
				t.Fatalf("%s: %q missing in %q", sh, part, msg)
			}
		}
		// Only follow: use would pin the shell.
		if strings.Contains(msg, "envmgr use") || strings.Count(msg, "envmgr follow") != 1 {
			t.Fatalf("%s: %q must suggest envmgr follow only, once", sh, msg)
		}
		if strings.Contains(msg+errOut, prodSecret) {
			t.Fatalf("%s: secret leaked", sh)
		}
	}
	for _, c := range script.Calls() {
		if !c.NeverPrompt() {
			t.Fatalf("sync prompted: %v", c.Args)
		}
	}
}

func TestSyncSecretFailureWithNothingActive(t *testing.T) {
	setupSecretSelection(t)
	for _, k := range []string{"ENVMGR_PROFILE", "ENVMGR_VARS", "URL"} {
		os.Unsetenv(k)
	}
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Locked("work/prod"))
	_, _, err := execute("sync", "--shell", "bash")
	if err == nil || !strings.Contains(err.Error(), "this shell has no envmgr profile active") {
		t.Fatalf("err = %v", err)
	}
}

func TestSyncAndFollowApplyReferences(t *testing.T) {
	setupSecretSelection(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Password("work/prod", prodSecret))
	out, errOut, err := execute("sync", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_KEY='"+prodSecret+"'") || !strings.Contains(out, "export URL='prodprod'") {
		t.Fatalf("sync: %v %q", err, out)
	}
	if strings.Contains(errOut, prodSecret) {
		t.Fatalf("secret on stderr %q", errOut)
	}
}

// follow is interactive when stdin is a terminal (it is how the user unlocks).
func TestFollowPromptsWithATerminal(t *testing.T) {
	setupSecretSelection(t)
	defer synccmd.SetStdinModeForTest(func(*os.File) secrets.Mode { return secrets.Interactive })()
	script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Password("work/prod", prodSecret))
	out, _, err := executeWithStdin(emptyStdin(t), "follow", "--shell", "bash")
	if err != nil || !strings.Contains(out, "export API_KEY=") {
		t.Fatalf("follow: %v %q", err, out)
	}
	shows := script.Shows()
	if len(shows) != 1 || shows[0].NeverPrompt() {
		t.Fatalf("follow did not prompt: %+v", shows)
	}
}

// A failure a terminal cannot fix tells the hook user to fix the reference
// before following.
func TestSyncMissingFieldSaysFixThenFollow(t *testing.T) {
	setupSecretSelection(t)
	st := &profile.Store{Dir: os.Getenv("ENVMGR_HOME")}
	if err := st.SetSecret("prod", "API_KEY", profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/prod", Field: "token"}); err != nil {
		t.Fatal(err)
	}
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.MissingField("work/prod", "token"))
	_, _, err := execute("sync", "--shell", "bash")
	if err == nil {
		t.Fatal("sync succeeded")
	}
	msg := err.Error()
	if !strings.Contains(msg, `no field "token"`) || !strings.Contains(msg, `Fix it, then run: eval "$(envmgr follow --shell bash)"`) || strings.Contains(msg, "passphrase") {
		t.Fatalf("message %q", msg)
	}
}

func TestFollowFailurePrintsNothing(t *testing.T) {
	setupSecretSelection(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Locked("work/prod"))
	out, _, err := execute("follow", "--shell", "bash")
	if err == nil || out != "" || strings.Contains(err.Error(), prodSecret) {
		t.Fatalf("err=%v out=%q", err, out)
	}
	if hint := "run `eval \"$(envmgr follow --shell bash)\"` in a terminal"; !strings.Contains(err.Error(), hint) || strings.Contains(err.Error(), "envmgr use") {
		t.Fatalf("follow error %q should say %q", err, hint)
	}
}

func TestSyncAndFollowRefuseReferencesInCmd(t *testing.T) {
	setupSecretSelection(t)
	script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/prod"), resolvetest.Password("work/prod", prodSecret))
	for _, c := range []string{"sync", "follow"} {
		out, _, err := execute(c, "--shell", "cmd")
		if err == nil || out != "" || !strings.Contains(err.Error(), "envmgr run prod -- <command>") {
			t.Fatalf("%s: err=%v out=%q", c, err, out)
		}
	}
	if calls := script.Calls(); len(calls) != 0 {
		t.Fatalf("gopass ran: %v", calls)
	}
}
