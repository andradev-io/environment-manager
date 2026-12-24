package configsrc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func serversHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("ENVMGR_HOME", dir)
	t.Setenv(EnvServer, "")
	t.Setenv(EnvServerName, "")
	return dir
}

func TestValidServerName(t *testing.T) {
	for _, s := range []string{"a", "lab-1", "My_Server", strings.Repeat("a", 64)} {
		if !ValidServerName(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{"", "-a", "a b", "a.b", "a\n", "https://x", strings.Repeat("a", 65)} {
		if ValidServerName(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestServersSaveAndLoad(t *testing.T) {
	dir := filepath.Join(serversHome(t), "new")
	list, err := LoadServers(dir)
	if err != nil || len(list.Servers) != 0 || list.Current != "" {
		t.Fatalf("missing file: %+v %v", list, err)
	}
	list.Servers["b"] = NamedServer{URL: "https://b.example.com", Access: AccessRead}
	list.Servers["a"] = NamedServer{URL: "https://a.example.com/", Access: "\x1b[31m"}
	list.Current = "b"
	prompt := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, CurrentServerFile))
		return string(b)
	}
	if err := list.Save(dir); err != nil || prompt() != "b read\n" {
		t.Fatalf("save: %v, prompt file %q", err, prompt())
	}
	got, err := LoadServers(dir)
	if err != nil || got.Current != "b" || strings.Join(got.Names(), ",") != "a,b" || got.Servers["a"].URL != "https://a.example.com" {
		t.Fatalf("load: %+v %v", got, err)
	}
	got.Current = "a"
	if err := got.Save(dir); err != nil || prompt() != "a write\n" {
		t.Fatalf("access text reached the prompt file: %v %q", err, prompt())
	}
	got.Current = ""
	if err := got.Save(dir); err != nil || prompt() != "" {
		t.Fatalf("no current: %v %q", err, prompt())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".tmp-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}

func TestLoadServersChecksTheFile(t *testing.T) {
	dir := serversHome(t)
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, serversFile), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{
		`{`,
		`{"servers":{"a b":{"url":"https://a.example.com"}}}`,
		`{"servers":{"a":{"url":"http://a.example.com"}}}`,
	} {
		write(bad)
		if _, err := LoadServers(dir); err == nil || !strings.Contains(err.Error(), serversFile) {
			t.Errorf("%s: %v", bad, err)
		}
	}
	write(`{"servers":{"a":{"url":"https://a.example.com"}}}`)
	if l, err := LoadServers(dir); err != nil || l.Servers["a"].Access != AccessRead {
		t.Fatalf("default access: %+v %v", l, err)
	}
}

func TestResolveServerOrder(t *testing.T) {
	dir := serversHome(t)
	check := func(flag, url, name, from string) {
		t.Helper()
		u, n, f, err := ResolveServer(dir, flag)
		if err != nil || u != url || n != name || f != from {
			t.Fatalf("ResolveServer(%q) = %q %q %q %v", flag, u, n, f, err)
		}
	}
	if _, _, _, err := ResolveServer(dir, ""); err == nil || !strings.Contains(err.Error(), EnvServer) {
		t.Fatalf("nothing set: %v", err)
	}
	list := Servers{Current: "a", Servers: map[string]NamedServer{
		"a": {URL: "https://a.example.com", Access: AccessRead},
		"b": {URL: "https://b.example.com", Access: AccessRead},
	}}
	if err := list.Save(dir); err != nil {
		t.Fatal(err)
	}
	check("", "https://a.example.com", "a", "current server")
	t.Setenv(EnvServer, "https://env.example.com/")
	check("", "https://env.example.com", "", "$"+EnvServer)
	t.Setenv(EnvServerName, "b")
	check("", "https://b.example.com", "b", "$"+EnvServerName)
	check("a", "https://a.example.com", "a", "--server")
	check("https://flag.example.com/", "https://flag.example.com", "", "--server")

	for _, bad := range []string{"nope", "http://flag.example.com"} {
		if _, _, _, err := ResolveServer(dir, bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// A name that does not exist is an error, never a fall back.
	t.Setenv(EnvServerName, "gone")
	if _, _, _, err := ResolveServer(dir, ""); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("unknown $%s: %v", EnvServerName, err)
	}
}

// Naming a server, even as the current one, does not send it the env key.
func TestNamedServerIsNotTrustedWithTheEnvKey(t *testing.T) {
	dir := serversHome(t)
	t.Setenv(EnvTrustedServers, "")
	t.Setenv(EnvAPIKey, "ci-key")
	list := Servers{Current: "a", Servers: map[string]NamedServer{"a": {URL: "https://a.example.com", Access: AccessRead}}}
	if err := list.Save(dir); err != nil {
		t.Fatal(err)
	}
	if _, trusted := envKeyFor("https://a.example.com"); trusted {
		t.Fatal("the env key went to a named server")
	}
}
