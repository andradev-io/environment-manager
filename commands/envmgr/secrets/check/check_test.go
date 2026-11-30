package check_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/commands/envmgr/secrets"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

var fakeGopass resolvetest.FakeGopass

func TestMain(m *testing.M) { os.Exit(resolvetest.Main(m, &fakeGopass)) }

const (
	value1 = "FAKE-SECRET-VALUE-1"
	value2 = "FAKE-SECRET-VALUE-2"
)

func setup(t *testing.T) *profile.Store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	t.Setenv("ENVMGR_PROFILE", "")
	os.Unsetenv("ENVMGR_PROFILE")
	return &profile.Store{Dir: dir}
}

func execute(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	secrets.CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetIn(strings.NewReader(""))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func addRef(t *testing.T, st *profile.Store, name, key, path, field string) {
	t.Helper()
	if err := st.SetSecret(name, key, profile.SecretRef{Provider: profile.ProviderGopass, Path: path, Field: field}); err != nil {
		t.Fatal(err)
	}
}

func writeBroken(t *testing.T, st *profile.Store, name string) {
	t.Helper()
	dir := filepath.Join(st.Dir, "profiles")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), []byte("{\x1b[31m"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// profiles: dev (API_KEY listed, DB_USER field listed), prod (TOKEN missing),
// old (cannot be read), plain (no reference).
func profiles(t *testing.T) {
	st := setup(t)
	addRef(t, st, "dev", "API_KEY", "work/api/dev", "")
	addRef(t, st, "dev", "DB_USER", "work/db", "user")
	addRef(t, st, "prod", "TOKEN", "work/tok", "")
	if err := st.SetVar("plain", "A", "1"); err != nil {
		t.Fatal(err)
	}
	writeBroken(t, st, "old")
}

func assertClean(t *testing.T, out, errOut string, err error) {
	t.Helper()
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
	all := errOut
	if err != nil {
		all += err.Error()
	}
	if strings.Contains(all, value1) || strings.Contains(all, value2) {
		t.Fatalf("a secret value was printed: %q", all)
	}
	if strings.ContainsAny(all, "\x1b\x07\xe2\x80\xae") {
		t.Fatalf("unescaped text: %q", all)
	}
}

func TestCheckListsWithoutDecrypting(t *testing.T) {
	profiles(t)
	s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api/dev", "work/db"))
	out, errOut, err := execute("secrets", "check")
	assertClean(t, out, errOut, err)
	if err == nil {
		t.Fatal("a missing reference must fail the check")
	}
	for _, want := range []string{
		"envmgr: gopass 1.17.4 at ",
		"envmgr: dev API_KEY gopass \"work/api/dev\": listed\n",
		"envmgr: dev DB_USER gopass \"work/db\" field \"user\": listed\n",
		"envmgr: prod TOKEN gopass \"work/tok\": MISSING: ",
		"envmgr: old: cannot read the profile: ",
		"envmgr: 3 references: 2 listed, 1 missing; 1 profile cannot be read\n",
	} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr %q lacks %q", errOut, want)
		}
	}
	if len(s.Shows()) != 0 {
		t.Fatalf("decrypted without --decrypt: %+v", s.Shows())
	}
}

func TestCheckNamedProfilesAllFine(t *testing.T) {
	profiles(t)
	s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api/dev", "work/db"))
	out, errOut, err := execute("secrets", "check", "dev", "plain")
	assertClean(t, out, errOut, err)
	// Match line prefixes: a temp path may hold "old" (macOS: .../folders/).
	if err != nil || strings.Contains(errOut, "envmgr: prod ") || strings.Contains(errOut, "envmgr: old:") ||
		!strings.Contains(errOut, "2 references: 2 listed, 0 missing\n") {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	if len(s.Shows()) != 0 {
		t.Fatal("decrypted")
	}
}

func TestCheckUnknownProfile(t *testing.T) {
	profiles(t)
	s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List())
	out, errOut, err := execute("secrets", "check", "dev", "nope")
	assertClean(t, out, errOut, err)
	if err == nil || !strings.Contains(err.Error(), `"nope"`) {
		t.Fatalf("err %v", err)
	}
	if len(s.Calls()) != 0 {
		t.Fatalf("gopass ran for an unknown profile: %+v", s.Calls())
	}
}

func TestCheckDecryptNeverPromptWithoutATerminal(t *testing.T) {
	profiles(t)
	s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api/dev", "work/db"),
		resolvetest.Password("work/api/dev", value1),
		resolvetest.Field("work/db", "user", value2))
	out, errOut, err := execute("secrets", "check", "dev", "--decrypt")
	assertClean(t, out, errOut, err)
	if err != nil || !strings.Contains(errOut, "dev API_KEY gopass \"work/api/dev\": listed, readable\n") ||
		!strings.Contains(errOut, "2 readable, 0 unreadable") {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	if len(s.Shows()) != 2 {
		t.Fatalf("shows %+v", s.Shows())
	}
	for _, c := range s.Calls() {
		if !c.NeverPrompt() {
			t.Fatalf("prompting call %v without a terminal", c.Args)
		}
	}
}

func TestCheckDecryptReportsUnreadable(t *testing.T) {
	profiles(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api/dev", "work/db"),
		resolvetest.Locked("work/api/dev"), resolvetest.MissingField("work/db", "user"))
	out, errOut, err := execute("secrets", "check", "dev", "--decrypt", "--no-prompt")
	assertClean(t, out, errOut, err)
	if err == nil || !strings.Contains(errOut, "API_KEY gopass \"work/api/dev\": listed, UNREADABLE: ") ||
		!strings.Contains(errOut, "DB_USER gopass \"work/db\" field \"user\": listed, UNREADABLE: ") ||
		!strings.Contains(errOut, "0 readable, 2 unreadable") {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
	if !strings.Contains(errOut, "a passphrase prompt may help") {
		t.Fatalf("no prompt hint for a locked key: %q", errOut)
	}
}

func TestCheckNoPromptNeedsDecrypt(t *testing.T) {
	profiles(t)
	s := fakeGopass.Use(t)
	out, _, err := execute("secrets", "check", "--no-prompt")
	if err == nil || out != "" || len(s.Calls()) != 0 {
		t.Fatalf("err %v out %q calls %+v", err, out, s.Calls())
	}
}

func TestCheckGopassNotReady(t *testing.T) {
	profiles(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.Rule{Args: []string{"ls", "--flat"}, Exit: 1, Stderr: "boom\x1b]0;x\x07\xe2\x80\xae"})
	out, errOut, err := execute("secrets", "check", "--decrypt")
	assertClean(t, out, errOut, err)
	if err == nil || !strings.Contains(errOut, ": failed") || !strings.Contains(errOut, "dev API_KEY gopass \"work/api/dev\": not checked") ||
		!strings.Contains(errOut, "3 references: not checked, gopass is not ready; 1 profile cannot be read") {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
}

func TestCheckNotInstalled(t *testing.T) {
	profiles(t)
	t.Setenv("PATH", t.TempDir())
	out, errOut, err := execute("secrets", "check")
	assertClean(t, out, errOut, err)
	if err == nil || !strings.Contains(errOut, "gopass: not installed") || !strings.Contains(errOut, "different tool") {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
}

func TestCheckNoReferencesIsFine(t *testing.T) {
	st := setup(t)
	if err := st.SetVar("plain", "A", "1"); err != nil {
		t.Fatal(err)
	}
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("x"))
	out, errOut, err := execute("secrets", "check")
	assertClean(t, out, errOut, err)
	if err != nil || !strings.Contains(errOut, "envmgr: 0 references\n") {
		t.Fatalf("err %v stderr %q", err, errOut)
	}
}
