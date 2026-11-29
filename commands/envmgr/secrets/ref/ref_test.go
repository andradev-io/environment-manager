package ref_test

import (
	"bytes"
	"os"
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
	root := &cobra.Command{Use: "envmgr"}
	secrets.CreateCommand(&context.EnvContext{}, root)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errb.String(), err
}

func listing(t *testing.T, paths ...string) *resolvetest.Script {
	t.Helper()
	return fakeGopass.Use(t, resolvetest.Version(), resolvetest.List(paths...))
}

// assertListedOnly checks that gopass was only asked for its version and
// listing (never-prompt): a reference is saved without decrypting anything.
func assertListedOnly(t *testing.T, s *resolvetest.Script) {
	t.Helper()
	calls := s.Calls()
	if len(calls) != 2 {
		t.Fatalf("calls %+v", calls)
	}
	for _, c := range calls {
		if c.Args[0] == "show" || !c.NeverPrompt() {
			t.Fatalf("unexpected call %v", c.Args)
		}
	}
}

func TestRefCreatesTheProfileWithoutReading(t *testing.T) {
	st := setup(t)
	s := listing(t, "work/api/dev", "work/db/dev")
	out, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev")
	if err != nil || out != "" {
		t.Fatalf("%v out=%q", err, out)
	}
	if !strings.Contains(errOut, `API_KEY in profile "dev" now reads gopass "work/api/dev"`) || strings.Contains(errOut, "warning") {
		t.Fatalf("stderr %q", errOut)
	}
	assertListedOnly(t, s)
	p, err := st.Get("dev")
	if err != nil {
		t.Fatal(err)
	}
	want := profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/dev"}
	if p.Secrets["API_KEY"] != want || len(p.Vars) != 0 {
		t.Fatalf("profile %+v", p)
	}
}

func TestRefFieldOption(t *testing.T) {
	st := setup(t)
	listing(t, "work/db/dev")
	if _, _, err := execute("secrets", "ref", "dev", "DB_USER", "work/db/dev", "--field", "username"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := execute("secrets", "ref", "dev", "DB_PASS", "work/db/dev", "--field", "password"); err != nil {
		t.Fatal(err)
	}
	p, _ := st.Get("dev")
	if p.Secrets["DB_USER"].Field != "username" || p.Secrets["DB_PASS"].Field != "password" {
		t.Fatalf("secrets %+v", p.Secrets)
	}
}

// Names differing only by case are one variable for a reference: every
// literal and reference of the name in any case is replaced, each one named.
func TestRefReplacesCaseVariants(t *testing.T) {
	st := setup(t)
	for _, k := range []string{"api_key", "Api_Key"} {
		if err := st.SetVar("dev", k, "plain-literal"); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetVar("dev", "OTHER", "o"); err != nil {
		t.Fatal(err)
	}
	listing(t, "work/a", "work/b")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/a")
	if err != nil {
		t.Fatalf("%v %q", err, errOut)
	}
	for _, old := range []string{"Api_Key", "api_key"} {
		if !strings.Contains(errOut, "removed the literal "+old+` from profile "dev"; the reference API_KEY replaces it`) {
			t.Fatalf("%s not named: %q", old, errOut)
		}
	}
	if strings.Contains(errOut, "plain-literal") {
		t.Fatal("old literal value printed")
	}
	_, errOut, err = execute("secrets", "ref", "dev", "Api_Key", "work/b")
	if err != nil || !strings.Contains(errOut, `removed the reference API_KEY (to gopass "work/a") from profile "dev"; the reference Api_Key replaces it`) {
		t.Fatalf("%v %q", err, errOut)
	}
	p, err := st.Get("dev")
	if err != nil || len(p.Secrets) != 1 || p.Secrets["Api_Key"].Path != "work/b" || len(p.Vars) != 1 || p.Vars["OTHER"] != "o" {
		t.Fatalf("profile %+v %v", p, err)
	}
}

func TestRefReplacesALiteralAndAReference(t *testing.T) {
	st := setup(t)
	if err := st.SetVar("dev", "API_KEY", "plain-literal"); err != nil {
		t.Fatal(err)
	}
	listing(t, "work/a", "work/b")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/a")
	if err != nil || !strings.Contains(errOut, "had a literal value; replaced it with the reference") {
		t.Fatalf("%v %q", err, errOut)
	}
	if strings.Contains(errOut, "plain-literal") {
		t.Fatal("old literal value printed")
	}
	_, errOut, err = execute("secrets", "ref", "dev", "API_KEY", "work/b")
	if err != nil || !strings.Contains(errOut, `pointed to gopass "work/a"; replaced that reference`) {
		t.Fatalf("%v %q", err, errOut)
	}
	p, _ := st.Get("dev")
	if _, ok := p.Vars["API_KEY"]; ok || p.Secrets["API_KEY"].Path != "work/b" {
		t.Fatalf("profile %+v", p)
	}
}

func TestRefWarnsButSavesAPathNotInTheStore(t *testing.T) {
	st := setup(t)
	listing(t, "work/other", "work")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api/dev")
	if err != nil || !strings.Contains(errOut, `warning: gopass has no secret at "work/api/dev"`) || !strings.Contains(errOut, "saved anyway") {
		t.Fatalf("%v %q", err, errOut)
	}
	if p, err := st.Get("dev"); err != nil || !p.HasSecrets() {
		t.Fatalf("not saved: %v", err)
	}
}

func TestRefSavesWhenGopassCannotCheck(t *testing.T) {
	cases := map[string]func(t *testing.T){
		"not installed": func(t *testing.T) { t.Setenv("PATH", t.TempDir()) },
		"listing fails": func(t *testing.T) {
			fakeGopass.Use(t, resolvetest.Version(), resolvetest.Rule{Args: []string{"ls", "--flat"}, Stderr: "boom", Exit: 1})
		},
		"no store": func(t *testing.T) {
			fakeGopass.Use(t, resolvetest.Version(), resolvetest.Rule{Args: []string{"ls", "--flat"}, Exit: 6})
		},
	}
	want := map[string]string{
		"not installed": `gopass was not found in PATH, so "work/api" could not be checked; saved anyway`,
		"listing fails": `could not check "work/api" in gopass`,
		"no store":      `could not check "work/api" in gopass (gopass has no password store`,
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			st := setup(t)
			arrange(t)
			_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/api")
			if err != nil || !strings.Contains(errOut, want[name]) {
				t.Fatalf("%v %q", err, errOut)
			}
			if p, err := st.Get("dev"); err != nil || !p.HasSecrets() {
				t.Fatalf("not saved: %v", err)
			}
		})
	}
}

func TestRefRejectsBadInputBeforeAnything(t *testing.T) {
	bad := [][]string{
		{"bad name", "API_KEY", "work/a"},
		{"dev", "1KEY", "work/a"},
		{"dev", "ENVMGR_KEY", "work/a"},
		{"dev", "envmgr_key", "work/a"},
		{"dev", "API_KEY", ""},
		{"dev", "API_KEY", "work/\x1ba"},
		{"dev", "API_KEY", "work/a", "--field", "-x"},
		{"dev", "API_KEY", "work/a", "--field", "a\nb"},
	}
	for _, args := range bad {
		st := setup(t)
		s := listing(t, "work/a")
		_, _, err := execute(append([]string{"secrets", "ref"}, args...)...)
		if err == nil {
			t.Fatalf("%q accepted", args)
		}
		if names, _ := st.List(); len(names) != 0 {
			t.Fatalf("%q saved %v", args, names)
		}
		if calls := s.Calls(); len(calls) != 0 {
			t.Fatalf("%q ran gopass", args)
		}
	}
}

func TestRefWarnsWhenTheProfileIsActive(t *testing.T) {
	setup(t)
	listing(t, "work/a")
	t.Setenv("ENVMGR_PROFILE", "dev")
	_, errOut, err := execute("secrets", "ref", "dev", "API_KEY", "work/a")
	if err != nil || !strings.Contains(errOut, `profile "dev" is active; run "envmgr use dev" again`) {
		t.Fatalf("%v %q", err, errOut)
	}
}

func TestSecretsHelpSaysEnvmgrOnlyReads(t *testing.T) {
	for _, args := range [][]string{{"secrets", "--help"}, {"secrets", "ref", "--help"}} {
		out, _, err := execute(args...)
		if err != nil || !strings.Contains(out, "envmgr only reads secrets") {
			t.Fatalf("%v: %v %q", args, err, out)
		}
	}
}
