package config

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/spf13/cobra"
)

const getTestKey = "cfs_get_test_key_0123456789"

var getBodies = map[string]string{
	"env":  "host=h.example\ndatabase__connectionString=\"Server=x;Pw=fake\"\n",
	"json": `{"host": "h.example", "port": 5432, "database": {"connectionString": "Server=x;Pw=fake"}}`,
	"yaml": "host: h.example\ndatabase:\n  connectionString: Server=x;Pw=fake\n",
}

// getServer serves getBodies for billing/dev and trusts the environment key.
func getServer(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("X-Api-Key") != getTestKey:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path != "/config/billing/dev":
			w.WriteHeader(http.StatusNotFound)
		default:
			fmt.Fprint(w, getBodies[r.URL.Query().Get("format")])
		}
	}))
	t.Cleanup(s.Close)
	statusHome(t) // temporary home, in-memory key store
	t.Setenv(configsrc.EnvServerName, "")
	t.Setenv(configsrc.EnvServer, s.URL)
	t.Setenv(configsrc.EnvAPIKey, getTestKey)
	return s.URL
}

func runGet(args ...string) (string, string, error) {
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	root.AddCommand((&commandDefinition{}).getCommand())
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"get"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

func TestGetPrints(t *testing.T) {
	getServer(t)
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"default env":     {nil, getBodies["env"]},
		"json":            {[]string{"--format", "json"}, getBodies["json"] + "\n"},
		"yaml":            {[]string{"--format", "yaml"}, getBodies["yaml"]},
		"text":            {[]string{"host"}, "h.example\n"},
		"number":          {[]string{"port"}, "5432\n"},
		"nested":          {[]string{"database.connectionString"}, "Server=x;Pw=fake\n"},
		"object":          {[]string{"database"}, "{\n  \"connectionString\": \"Server=x;Pw=fake\"\n}\n"},
		"key with format": {[]string{"host", "--format", "yaml"}, "h.example\n"},
	} {
		t.Run(name, func(t *testing.T) {
			out, errOut, err := runGet(append([]string{"--app", "billing", "--env", "dev"}, c.args...)...)
			if err != nil || out != c.want || errOut != "" {
				t.Fatalf("out %q, stderr %q, err %v; want %q", out, errOut, err, c.want)
			}
		})
	}
	// Live only: nothing is cached, no profile is made.
	entries, err := os.ReadDir(os.Getenv("ENVMGR_HOME"))
	if err != nil || len(entries) != 0 {
		t.Errorf("the envmgr home changed: %v, %v", entries, err)
	}
}

func TestGetNamedServerUsesTheTrustRule(t *testing.T) {
	url := getServer(t)
	list := configsrc.Servers{Current: "lab", Servers: map[string]configsrc.NamedServer{"lab": {URL: url, Access: configsrc.AccessRead}}}
	if err := list.Save(os.Getenv("ENVMGR_HOME")); err != nil {
		t.Fatal(err)
	}
	args := []string{"--app", "billing", "--env", "dev", "--server", "lab", "host"}
	if out, _, err := runGet(args...); err != nil || out != "h.example\n" {
		t.Fatalf("got %q, %v", out, err)
	}
	// Naming the server is not enough for the key from the environment.
	t.Setenv(configsrc.EnvServer, "")
	if out, _, err := runGet(args...); !errors.Is(err, configsrc.ErrEnvKeyUntrusted) || out != "" {
		t.Fatalf("got %q, %v", out, err)
	}
}

func TestGetErrorsLeaveStdoutEmpty(t *testing.T) {
	getServer(t)
	for name, args := range map[string][]string{
		"no app":         {"--env", "dev"},
		"no env":         {"--app", "billing"},
		"bad app":        {"--app", "a/b", "--env", "dev"},
		"bad format":     {"--app", "billing", "--env", "dev", "--format", "toml"},
		"unknown flag":   {"--app", "billing", "--env", "dev", "--nope"},
		"two keys":       {"--app", "billing", "--env", "dev", "a", "b"},
		"empty key":      {"--app", "billing", "--env", "dev", ""},
		"missing key":    {"--app", "billing", "--env", "dev", "nope"},
		"missing env":    {"--app", "billing", "--env", "prod"},
		"unknown server": {"--app", "billing", "--env", "dev", "--server", "nope"},
	} {
		t.Run(name, func(t *testing.T) {
			out, errOut, err := runGet(args...)
			if err == nil || out != "" {
				t.Fatalf("out %q, err %v", out, err)
			}
			if strings.Contains(err.Error()+errOut, getTestKey) {
				t.Errorf("the key is in the error: %v", err)
			}
		})
	}
	t.Run("rejected API key", func(t *testing.T) {
		const wrong = "cfs_get_test_key_wrong"
		t.Setenv(configsrc.EnvAPIKey, wrong)
		out, _, err := runGet("--app", "billing", "--env", "dev")
		if !errors.Is(err, configsrc.ErrAuth) || out != "" || !strings.Contains(err.Error(), "envmgr config login billing/dev --server ") || strings.Contains(err.Error(), wrong) {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
	t.Run("no API key", func(t *testing.T) {
		t.Setenv(configsrc.EnvAPIKey, "")
		out, _, err := runGet("--app", "billing", "--env", "dev")
		if err == nil || out != "" || !strings.Contains(err.Error(), "envmgr config login billing/dev") {
			t.Fatalf("out %q, err %v", out, err)
		}
	})
}
