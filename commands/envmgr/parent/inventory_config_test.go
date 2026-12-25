package parent

import (
	"strings"
	"testing"

	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// Phase G: `parent inventory` prints one line per profile with a
// config-server source, in fixed words, the child's strings escaped.
func TestInventoryPrintsConfigLines(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	inv := childInventory("cfg-host")
	inv.Profiles = []agent.InventoryProfile{
		{Name: "dev", VarNames: []string{"A"}, Config: &agent.InventoryConfig{Type: "config-server", Server: "https://config.example.com", App: "billing", Env: "dev",
			SetBy: "parent", NeedsAccept: true, KeyState: "missing", NoCache: true, RemoteNames: []string{}}},
		{Name: "mine", VarNames: []string{}, Config: &agent.InventoryConfig{Type: "config-server", ServerHidden: true, App: "a", Env: "b",
			SetBy: "local", KeyState: "stored", KeyScope: "server", RemoteCount: 700, RemoteNamesCut: true, RemoteNames: []string{"X"}, LastError: "unauthorized"}},
		{Name: "bad", VarNames: []string{}, ConfigInvalid: true},
		{Name: "plain", VarNames: []string{"B"}},
		{Name: "evil", VarNames: []string{}, Config: &agent.InventoryConfig{Type: "config-server", Server: "https://a.test/\x1b[31m", App: "a", Env: "b", SetBy: "local", KeyState: "env", RemoteNames: []string{}}},
	}
	useInventoryClient(t, &fakeInventoryClient{stored: map[string]agent.InventoryResult{"kid": inv}}, nil)
	out, stderr, err := run(t, "parent", "inventory", "kid")
	if err != nil {
		t.Fatalf("inventory: %v (%s)", err, stderr)
	}
	for _, want := range []string{
		"CONFIG-SERVER SOURCES",
		"billing/dev on https://config.example.com",
		"set by the parent, not accepted, no key, not fetched yet",
		"a/b on (server not shown)",
		"set on the machine, key stored (server-wide), 700 remote names (1 listed), last error: unauthorized",
		"the hub could not accept the machine's summary of this source",
		"key from $ENVMGR_CONFIG_API_KEY",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatal("an escape sequence reached the terminal")
	}
	section := out[strings.Index(out, "CONFIG-SERVER SOURCES"):]
	if strings.Contains(section, "plain") {
		t.Fatal("a profile without a source got a config line")
	}
}
