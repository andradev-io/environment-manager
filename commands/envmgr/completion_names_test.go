package envmgr

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/admin"
	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/remote"
	"github.com/andradev-io/environment-manager/internal/webhooks"
	"github.com/spf13/cobra"
)

// completeArgs runs "envmgr __complete args..." and returns the offered words
// and the directive.
func completeArgs(t *testing.T, args ...string) ([]string, cobra.ShellCompDirective) {
	t.Helper()
	root := CreateCommand()
	var out, errOut bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{cobra.ShellCompRequestCmd}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	last := len(lines) - 1
	n, err := strconv.Atoi(strings.TrimPrefix(lines[last], ":"))
	if err != nil {
		t.Fatalf("%v: no directive in %q", args, out.String())
	}
	// Only cobra's own trailer goes to stderr.
	if e := errOut.String(); strings.Count(e, "\n") != 1 || !strings.HasPrefix(e, "Completion ended with directive:") {
		t.Errorf("%v: stderr %q", args, e)
	}
	return lines[:last], cobra.ShellCompDirective(n)
}

func completionHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	store := &profile.Store{Dir: home}
	for _, name := range []string{"dev", "demo", "prod"} {
		if err := store.SetVar(name, "MY_KEY", "s3cret-value"); err != nil {
			t.Fatal(err)
		}
	}
	list := configsrc.Servers{Current: "lab", Servers: map[string]configsrc.NamedServer{
		"lab":   {URL: "https://lab.example.com", Access: configsrc.AccessRead},
		"cloud": {URL: "https://cloud.example.com", Access: configsrc.AccessRead},
	}}
	if err := list.Save(home); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestCompleteNames(t *testing.T) {
	completionHome(t)
	all := []string{"demo", "dev", "prod"}
	servers := []string{"cloud", "lab"}
	vars := []string{"MY_KEY"}
	const none = cobra.ShellCompDirectiveNoFileComp
	const files = cobra.ShellCompDirectiveDefault
	for _, c := range []struct {
		args []string
		want []string
		dir  cobra.ShellCompDirective
	}{
		{[]string{"use", ""}, all, none},
		{[]string{"use", "de"}, []string{"demo", "dev"}, none},
		{[]string{"use", "--shell", "bash", ""}, all, none},
		{[]string{"use", "dev", ""}, nil, none},
		{[]string{"shell", "de"}, []string{"demo", "dev"}, none},
		{[]string{"shell", "dev", ""}, nil, none},
		{[]string{"set", ""}, all, none},
		{[]string{"set", "dev", ""}, vars, none},
		{[]string{"set", "dev", "VAR", ""}, nil, files},
		{[]string{"unset", ""}, all, none},
		{[]string{"unset", "dev", ""}, vars, none},
		{[]string{"unset", "dev", "MY_KEY", ""}, nil, none},
		{[]string{"unset", "absent", ""}, nil, none},
		{[]string{"secrets", "ref", "dev", ""}, vars, none},
		{[]string{"run", ""}, all, none},
		{[]string{"run", "dev", ""}, nil, files},
		{[]string{"run", "dev", "--", ""}, nil, files},
		{[]string{"run", "dev", "--", "git", ""}, nil, files},
		{[]string{"select", ""}, all, none},
		{[]string{"refresh", ""}, all, none},
		{[]string{"profile", "show", ""}, all, none},
		{[]string{"profile", "delete", ""}, all, none},
		{[]string{"profile", "add", ""}, all, none},
		{[]string{"profile", "hosts", "add", ""}, all, none},
		{[]string{"profile", "hosts", "remove", ""}, all, none},
		{[]string{"profile", "hosts", "remove", "dev", ""}, nil, none},
		{[]string{"secrets", "ref", ""}, all, none},
		{[]string{"secrets", "check", ""}, all, none},
		{[]string{"secrets", "check", "dev", ""}, []string{"demo", "prod"}, none},
		{[]string{"hosts", "apply", ""}, all, none},
		{[]string{"config", "status", ""}, all, none},
		{[]string{"parent", "push", ""}, nil, none},
		{[]string{"parent", "push", "laptop", ""}, all, none},
		{[]string{"config", "server", "use", ""}, servers, none},
		{[]string{"config", "server", "use", "l"}, []string{"lab"}, none},
		{[]string{"config", "server", "use", "lab", ""}, nil, none},
		{[]string{"config", "server", "remove", ""}, servers, none},
		{[]string{"config", "login", "--server", ""}, servers, none},
		{[]string{"config", "logout", "--server", ""}, servers, none},
		{[]string{"config", "get", "--server", ""}, servers, none},
		{[]string{"config", "get", "--server=c"}, []string{"cloud"}, none},
		{[]string{"profile", "add", "new", "--server", ""}, servers, none},
	} {
		got, dir := completeArgs(t, c.args...)
		if !slices.Equal(got, c.want) || dir != c.dir {
			t.Errorf("%q: got %q :%d, want %q :%d", c.args, got, dir, c.want, c.dir)
		}
	}
}

func TestCompleteUsesHomeFlag(t *testing.T) {
	completionHome(t)
	other := t.TempDir()
	if err := (&profile.Store{Dir: other}).SetVar("elsewhere", "A", "b"); err != nil {
		t.Fatal(err)
	}
	if got, _ := completeArgs(t, "hosts", "apply", "--home", other, ""); !slices.Equal(got, []string{"elsewhere"}) {
		t.Errorf("got %q", got)
	}
}

func TestCompleteHostTargetsAndSources(t *testing.T) {
	home := completionHome(t)
	store := &profile.Store{Dir: home}
	if err := store.SetHostEntry("dev", profile.HostEntry{IP: "10.0.0.1", Names: []string{"api.test", "db.test"}}); err != nil {
		t.Fatal(err)
	}
	src := &profile.Source{Type: "config-server", Server: "https://lab.example.com", App: "billing", Env: "dev"}
	if err := store.Save(profile.Profile{Name: "remote", Vars: map[string]string{}, Source: src}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args, want []string
	}{
		{[]string{"profile", "hosts", "remove", "dev", ""}, []string{"api.test", "db.test", "10.0.0.1"}},
		{[]string{"config", "logout", ""}, []string{"billing/dev"}},
	} {
		if got, _ := completeArgs(t, c.args...); !slices.Equal(got, c.want) {
			t.Errorf("%q: got %q, want %q", c.args, got, c.want)
		}
	}
}

func TestCompleteParentNames(t *testing.T) {
	home := completionHome(t)
	dir := filepath.Join(home, "parent")
	hub := remote.NewHubState(dir)
	secret, _, err := hub.CreateInvite("laptop", remote.RoleReadWrite, time.Hour, remote.CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := hub.Enroll(secret, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := hub.CreateInvite("pending", remote.RoleReadWrite, time.Hour); err != nil {
		t.Fatal(err)
	}
	// A child is untrusted: what a shell would interpret is never offered.
	err = hub.SaveInventory("laptop", remote.InventoryResult{Profiles: []remote.InventoryProfile{
		{Name: "work", VarNames: []string{"API_URL", "A;reboot"}},
		{Name: "$(reboot)"},
		{Name: "a b"},
		{Name: "--force"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := admin.CreateToken(dir, "ci", []string{"read"}, time.Now().Add(48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	sub, _, err := webhooks.NewStore(dir).AddSubscription("ops", "https://hooks.example.com/x", []string{"admin.created"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args, want []string
	}{
		{[]string{"parent", "revoke", ""}, []string{"laptop"}},
		{[]string{"parent", "inventory", "l"}, []string{"laptop"}},
		{[]string{"parent", "profiles", ""}, []string{"laptop"}},
		{[]string{"parent", "show", "laptop", ""}, []string{"work"}},
		{[]string{"parent", "pull", "laptop", ""}, []string{"work"}},
		{[]string{"parent", "delete", "laptop", ""}, []string{"work"}},
		{[]string{"parent", "set", "laptop", "work", ""}, []string{"API_URL"}},
		{[]string{"parent", "unset", "laptop", "work", ""}, []string{"API_URL"}},
		{[]string{"parent", "push", ""}, []string{"laptop"}},
		{[]string{"parent", "hosts", ""}, []string{"laptop"}},
		{[]string{"parent", "hosts", "laptop", "a"}, []string{"add", "apply-profile"}},
		{[]string{"parent", "hosts", "laptop", "group", ""}, []string{"enable", "disable"}},
		{[]string{"parent", "hosts", "laptop", "apply-profile", ""}, []string{"work"}},
		{[]string{"parent", "cancel", ""}, []string{"pending"}},
		{[]string{"parent", "token", "revoke", ""}, []string{"ci"}},
		{[]string{"parent", "webhook", "remove", ""}, []string{sub.ID}},
		{[]string{"parent", "agents", ""}, nil},
	} {
		got, directive := completeArgs(t, c.args...)
		if !slices.Equal(got, c.want) || directive != cobra.ShellCompDirectiveNoFileComp {
			t.Errorf("%q: got %q :%d, want %q", c.args, got, directive, c.want)
		}
	}
}

// A missing or broken store completes nothing and creates nothing.
func TestCompleteNamesOnErrors(t *testing.T) {
	home := filepath.Join(t.TempDir(), "absent")
	t.Setenv("ENVMGR_HOME", home)
	for _, args := range [][]string{{"use", ""}, {"config", "server", "use", ""}} {
		if got, dir := completeArgs(t, args...); len(got) != 0 || dir != cobra.ShellCompDirectiveNoFileComp {
			t.Errorf("%q: got %q :%d", args, got, dir)
		}
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("completion created %s (%v)", home, err)
	}

	broken := t.TempDir()
	t.Setenv("ENVMGR_HOME", broken)
	// A file where the profiles folder should be, and a server file that is
	// not JSON.
	for _, name := range []string{"profiles", "config-servers.json"} {
		if err := os.WriteFile(filepath.Join(broken, name), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"use", ""}, {"config", "server", "use", ""}} {
		if got, _ := completeArgs(t, args...); len(got) != 0 {
			t.Errorf("%q: got %q", args, got)
		}
	}
}
