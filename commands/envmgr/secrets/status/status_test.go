package status_test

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
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func addRef(t *testing.T, st *profile.Store, name, key, path string) {
	t.Helper()
	if err := st.SetSecret(name, key, profile.SecretRef{Provider: profile.ProviderGopass, Path: path}); err != nil {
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

func assertNoShow(t *testing.T, s *resolvetest.Script) {
	t.Helper()
	for _, c := range s.Calls() {
		if len(c.Args) > 0 && c.Args[0] == "show" || !c.NeverPrompt() {
			t.Fatalf("unexpected call %v", c.Args)
		}
	}
}

func TestStatusReady(t *testing.T) {
	st := setup(t)
	addRef(t, st, "dev", "API_KEY", "work/api/dev")
	addRef(t, st, "dev", "DB_USER", "work/db")
	writeBroken(t, st, "old")
	s := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api/dev", "work/db", "other"))
	out, errOut, err := execute("secrets", "status")
	if err != nil || out != "" {
		t.Fatalf("err %v out %q stderr %q", err, out, errOut)
	}
	exe := filepath.Join(fakeGopass.BinDir, "gopass")
	for _, want := range []string{
		"envmgr: gopass 1.17.4 at " + exe,
		"envmgr: store: ready, 3 secrets\n",
		"envmgr: references: 2 references in 1 profile\n",
		"envmgr: 1 profile cannot be read",
	} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("stderr %q lacks %q", errOut, want)
		}
	}
	if strings.Contains(errOut, "\x1b") {
		t.Fatalf("escape sequence on stderr: %q", errOut)
	}
	assertNoShow(t, s)
}

func TestStatusNoReferences(t *testing.T) {
	setup(t)
	fakeGopass.Use(t, resolvetest.Version(), resolvetest.List())
	out, errOut, err := execute("secrets", "status")
	if err != nil || out != "" || !strings.Contains(errOut, "references: 0 references\n") {
		t.Fatalf("err %v out %q stderr %q", err, out, errOut)
	}
}

func TestStatusNotReady(t *testing.T) {
	cases := []struct {
		name  string
		rules []resolvetest.Rule
		want  string
	}{
		{"too old", []resolvetest.Rule{{Args: []string{"--version"}, Stdout: "gopass 1.15.0 (x)\n"}}, "gopass 1.15.0 is too old"},
		{"unrelated", []resolvetest.Rule{{Args: []string{"--version"}, Stdout: "gopass - GTK+ password manager\n"}}, "different tool"},
		{"no store", []resolvetest.Rule{resolvetest.Version(), {Args: []string{"ls", "--flat"}, Exit: 6}}, "gopass has no password store yet"},
		{"listing failed", []resolvetest.Rule{resolvetest.Version(), {Args: []string{"ls", "--flat"}, Exit: 1, Stderr: "boom\x1b]0;owned\x07\xe2\x80\xae\n"}}, "could not check gopass"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := setup(t)
			addRef(t, st, "dev", "API_KEY", "work/api/dev")
			s := fakeGopass.Use(t, tc.rules...)
			out, errOut, err := execute("secrets", "status")
			if err == nil || out != "" {
				t.Fatalf("err %v out %q", err, out)
			}
			if !strings.Contains(errOut, tc.want) || !strings.Contains(errOut, "references: 1 reference in 1 profile") {
				t.Fatalf("stderr %q lacks %q", errOut, tc.want)
			}
			if strings.ContainsAny(errOut, "\x1b\x07\xe2\x80\xae") || strings.ContainsAny(err.Error(), "\x1b\x07\xe2\x80\xae") {
				t.Fatalf("unescaped text: %q / %q", errOut, err)
			}
			assertNoShow(t, s)
		})
	}
}

func TestStatusNotInstalled(t *testing.T) {
	setup(t)
	t.Setenv("PATH", t.TempDir())
	out, errOut, err := execute("secrets", "status")
	if err == nil || out != "" || !strings.Contains(errOut, "gopass: not installed") || !strings.Contains(errOut, "gopass was not found: install gopass 1.17.0 or newer") {
		t.Fatalf("err %v out %q stderr %q", err, out, errOut)
	}
}

func TestStatusRejectsArguments(t *testing.T) {
	setup(t)
	fakeGopass.Use(t)
	if out, _, err := execute("secrets", "status", "dev"); err == nil || out != "" {
		t.Fatalf("err %v out %q", err, out)
	}
}
