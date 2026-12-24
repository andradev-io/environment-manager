package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
)

func serverHome(t *testing.T) string {
	t.Helper()
	mockKeys(t)
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	t.Setenv(configsrc.EnvServer, "")
	t.Setenv(configsrc.EnvServerName, "")
	return dir
}

func run(t *testing.T, args ...string) (string, string) {
	t.Helper()
	out, errOut, err := execute(strings.NewReader(""), args...)
	if err != nil {
		t.Fatalf("%v: %v (%s)", args, err, errOut)
	}
	return out, errOut
}

func runErr(t *testing.T, want string, args ...string) {
	t.Helper()
	out, _, err := execute(strings.NewReader(""), args...)
	if err == nil || !strings.Contains(err.Error(), want) || out != "" {
		t.Fatalf("%v: err=%v stdout=%q, want an error with %q", args, err, out, want)
	}
}

func TestServerAddListUseRemove(t *testing.T) {
	dir := serverHome(t)
	out, errOut := run(t, "config", "server", "list")
	if out != "" || !strings.Contains(errOut, "no config servers") {
		t.Fatalf("empty list: %q %q", out, errOut)
	}

	out, errOut = run(t, "config", "server", "add", "lab", "--url", "https://lab.example.com/")
	if out != "" || !strings.Contains(errOut, "now the current") {
		t.Fatalf("first add: %q %q", out, errOut)
	}
	if _, errOut = run(t, "config", "server", "add", "prod", "--url", testServer); strings.Contains(errOut, "current") {
		t.Fatalf("second add changed the current server: %q", errOut)
	}
	want := "* lab   read  https://lab.example.com\n  prod  read  " + testServer + "\n"
	if out, _ = run(t, "config", "server", "list"); out != want {
		t.Fatalf("list = %q, want %q", out, want)
	}

	run(t, "config", "server", "use", "prod")
	if b, _ := os.ReadFile(filepath.Join(dir, configsrc.CurrentServerFile)); string(b) != "prod read\n" {
		t.Fatalf("prompt file %q", b)
	}
	if _, errOut = run(t, "config", "server", "remove", "prod"); !strings.Contains(errOut, "API keys were not deleted") {
		t.Fatalf("remove: %q", errOut)
	}
	if _, err := os.Stat(filepath.Join(dir, configsrc.CurrentServerFile)); !os.IsNotExist(err) {
		t.Fatalf("prompt file still there: %v", err)
	}
	if out, _ = run(t, "config", "server", "list"); out != "  lab  read  https://lab.example.com\n" {
		t.Fatalf("list after remove = %q", out)
	}
	runErr(t, "no config server", "config", "server", "current")
	runErr(t, `named "prod"`, "config", "server", "use", "prod")
	runErr(t, `named "prod"`, "config", "server", "remove", "prod")
}

func TestServerAddRefusals(t *testing.T) {
	serverHome(t)
	runErr(t, "invalid server name", "config", "server", "add", "a b", "--url", testServer)
	runErr(t, "--url", "config", "server", "add", "a")
	runErr(t, "plain http", "config", "server", "add", "a", "--url", "http://a.example.com")

	run(t, "config", "server", "add", "a", "--url", testServer)
	runErr(t, "--force", "config", "server", "add", "a", "--url", "https://new.example.com")
	if out, _ := run(t, "config", "server", "list"); !strings.Contains(out, testServer) {
		t.Fatalf("replaced without --force: %q", out)
	}
	run(t, "config", "server", "add", "a", "--url", "https://new.example.com", "--force")
	if out, _ := run(t, "config", "server", "list"); out != "* a  read  https://new.example.com\n" {
		t.Fatalf("after --force: %q", out)
	}
}

func TestServerCurrentShowsTheSource(t *testing.T) {
	serverHome(t)
	run(t, "config", "server", "add", "lab", "--url", "https://lab.example.com")
	run(t, "config", "server", "add", "prod", "--url", testServer)
	check := func(want string) {
		t.Helper()
		if out, _ := run(t, "config", "server", "current"); out != want {
			t.Fatalf("current = %q, want %q", out, want)
		}
	}
	check("lab  https://lab.example.com  read  (current server)\n")
	t.Setenv(configsrc.EnvServer, "https://env.example.com")
	check("https://env.example.com  read  ($ENVMGR_CONFIG_URL overrides the current server)\n")
	t.Setenv(configsrc.EnvServerName, "prod")
	check("prod  " + testServer + "  read  ($ENVMGR_CONFIG_SERVER overrides the current server)\n")
	if _, errOut := run(t, "config", "server", "use", "lab"); !strings.Contains(errOut, "$ENVMGR_CONFIG_SERVER is set") {
		t.Fatalf("use does not mention the override: %q", errOut)
	}
}

// login and logout take a server name; the key is stored under the URL.
func TestLoginAndLogoutByServerName(t *testing.T) {
	serverHome(t)
	run(t, "config", "server", "add", "other", "--url", "https://other.example.com")
	run(t, "config", "server", "add", "prod", "--url", testServer)

	_, errOut, err := execute(strings.NewReader("k1\n"), "config", "login", "billing/dev", "--server", "prod")
	if err != nil || errOut != savedLine {
		t.Fatalf("login: %v %q", err, errOut)
	}
	if k, err := storedKey(t); k != "k1" || err != nil {
		t.Fatalf("stored %q %v", k, err)
	}
	run(t, "config", "server", "use", "prod")
	run(t, "config", "logout", "billing/dev") // the current server
	if k, err := storedKey(t); err == nil {
		t.Fatalf("still stored: %q", k)
	}
	runErr(t, `named "nope"`, "config", "login", "billing/dev", "--server", "nope")
}
