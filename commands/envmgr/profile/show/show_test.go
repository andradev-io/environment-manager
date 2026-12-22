package show

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/types/context"
	"github.com/spf13/cobra"
)

// hostile is stored the way the store keeps it (normalized): "$", ";" and
// "&" stay, the parentheses are escaped.
var hostile = func() string {
	s, err := configsrc.NormalizeServer("https://cfg.example.com/$(touch x);a&b")
	if err != nil {
		panic(err)
	}
	return s
}()

func run(t *testing.T, args ...string) (string, string) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr"}
	parent := &cobra.Command{Use: "profile"}
	root.AddCommand(parent)
	CreateCommand(&context.EnvContext{}, parent)
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"profile", "show"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("%v\n%s", err, errb.String())
	}
	return out.String(), errb.String()
}

func home(t *testing.T) *profile.Store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	return &profile.Store{Dir: dir}
}

func save(t *testing.T, st *profile.Store, name, server string, fromParent, marked bool) {
	t.Helper()
	p := profile.Profile{Name: name, Vars: map[string]string{"LOCAL": "secret-local-value"}}
	p.AttachSource(profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}, fromParent)
	p.RemoteWritten = marked
	if err := st.Save(p); err != nil {
		t.Fatal(err)
	}
}

func TestShowParentSetSource(t *testing.T) {
	st := home(t)
	save(t, st, "dev", hostile, true, true)
	// No binding: "set by a parent".
	out, errOut := run(t, "dev")
	for _, want := range []string{
		"source: config-server billing/dev on " + hostile + " (set by a parent)",
		"not accepted: run `envmgr config accept dev`",
		"key: missing; run `envmgr config login --profile dev` (a source set by your parent uses only a key stored for exactly billing/dev)",
	} {
		if !strings.Contains(errOut, want) {
			t.Fatalf("lacks %q:\n%s", want, errOut)
		}
	}
	if out != "LOCAL=********\n" || strings.Contains(errOut, "secret-local-value") {
		t.Fatalf("out %q", out)
	}
	if strings.Contains(errOut, "--accept-parent-values") {
		t.Fatalf("points at --accept-parent-values:\n%s", errOut)
	}
	assertNoServerInCommands(t, errOut)

	// A binding, a hostile label, a login record.
	saved := parentLabel
	parentLabel = func() (string, bool) { return "hub\x1b[2J", true }
	t.Cleanup(func() { parentLabel = saved })
	if err := configsrc.RecordLogin(st.Dir, hostile, "billing", "dev", time.Now(), time.Second); err != nil {
		t.Fatal(err)
	}
	_, errOut = run(t, "dev")
	if !strings.Contains(errOut, "(set by your parent \"hub") {
		t.Fatalf("label:\n%q", errOut)
	}
	if strings.Contains(errOut, "\x1b") || !strings.Contains(errOut, "key: stored for exactly billing/dev") {
		t.Fatalf("after login:\n%q", errOut)
	}
}

func TestShowPersonSetSourceKeyStates(t *testing.T) {
	st := home(t)
	save(t, st, "mine", "https://cfg.example.com", false, false)
	_, errOut := run(t, "mine")
	if !strings.Contains(errOut, "key: unknown (run `envmgr config status mine`)") || strings.Contains(errOut, "set by") || strings.Contains(errOut, "not accepted") {
		t.Fatalf("unknown:\n%s", errOut)
	}
	now := time.Now()
	for _, c := range []struct {
		state, scope, want string
	}{
		{configsrc.KeyEnv, "", "key: from $ENVMGR_CONFIG_API_KEY"},
		{configsrc.KeyStored, configsrc.ScopeServer, "key: stored (the server-wide key)"},
		{configsrc.KeyStored, configsrc.ScopeApp, "key: stored (for exactly this app/env)"},
		{configsrc.KeyMissing, "", "key: missing; run `envmgr config login --profile mine`"},
	} {
		now = now.Add(time.Second)
		if err := configsrc.RecordKey(st.Dir, "https://cfg.example.com", "billing", "dev", c.state, c.scope, now); err != nil {
			t.Fatal(err)
		}
		if _, errOut := run(t, "mine"); !strings.Contains(errOut, c.want) {
			t.Fatalf("%s/%s: lacks %q:\n%s", c.state, c.scope, c.want, errOut)
		}
	}
	// A server-wide login never counts for a parent-set source.
	save(t, st, "dev", "https://cfg.example.com", true, false)
	if err := configsrc.RecordLogin(st.Dir, "https://cfg.example.com", "", "", now, time.Second); err != nil {
		t.Fatal(err)
	}
	if _, errOut := run(t, "dev"); !strings.Contains(errOut, "key: missing") || strings.Contains(errOut, "not accepted") {
		t.Fatalf("parent-set with a server-wide login:\n%s", errOut)
	}
}

func assertNoServerInCommands(t *testing.T, out string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		for _, part := range strings.Split(line, "`")[1:] {
			if strings.HasPrefix(part, "envmgr ") && (strings.Contains(part, hostile) || strings.Contains(part, "--server")) {
				t.Fatalf("a printed command holds the server: %q", line)
			}
		}
	}
}

// A person-set source takes the newer of the app/env and the server-wide
// entries by KeyAt, the server-wide one winning a tie: the inventory's rule
// (design 4.3), so show and the panel agree.
func TestShowPersonSetSourceNewerEntryWins(t *testing.T) {
	st := home(t)
	const server = "https://cfg.example.com"
	save(t, st, "mine", server, false, false)
	t0 := time.Now().Add(-time.Hour)
	if err := configsrc.RecordKey(st.Dir, server, "billing", "dev", configsrc.KeyMissing, "", t0); err != nil {
		t.Fatal(err)
	}
	// A later `config login --server-wide`.
	if err := configsrc.RecordLogin(st.Dir, server, "", "", t0.Add(time.Minute), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, errOut := run(t, "mine"); !strings.Contains(errOut, "key: stored (the server-wide key)") {
		t.Fatalf("a newer server-wide login was ignored:\n%s", errOut)
	}
	// A later lookup of the app/env that found no key wins again.
	if err := configsrc.RecordKey(st.Dir, server, "billing", "dev", configsrc.KeyMissing, "", t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, errOut := run(t, "mine"); !strings.Contains(errOut, "key: missing; run `envmgr config login --profile mine`") {
		t.Fatalf("the newer app/env entry was ignored:\n%s", errOut)
	}
	// A tie: the server-wide entry wins.
	if err := configsrc.RecordLogin(st.Dir, server, "", "", t0.Add(2*time.Minute), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, errOut := run(t, "mine"); !strings.Contains(errOut, "key: stored (the server-wide key)") {
		t.Fatalf("a tie did not go to the server-wide entry:\n%s", errOut)
	}
}
