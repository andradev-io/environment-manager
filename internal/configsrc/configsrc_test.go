package configsrc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"
)

func TestNormalizeServer(t *testing.T) {
	ok := map[string]string{
		"https://config.demo.andradev.io": "https://config.demo.andradev.io",
		"https://config.example.com/api/": "https://config.example.com/api",
		"http://localhost:5000":           "http://localhost:5000",
		"http://127.0.0.1:8080/":          "http://127.0.0.1:8080",
		"http://[::1]:8080":               "http://[::1]:8080",
		"http://config.localhost":         "http://config.localhost",
	}
	for in, want := range ok {
		got, err := NormalizeServer(in)
		if err != nil || got != want {
			t.Errorf("NormalizeServer(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"http://config.example.com", "ftp://x", "config.example.com", "https://u:p@host", "https://h/?k=v", "https://h/#f", "", "http://localhost.evil.com"} {
		if got, err := NormalizeServer(in); err == nil {
			t.Errorf("NormalizeServer(%q) = %q, want error", in, got)
		}
	}
}

func TestParseTarget(t *testing.T) {
	a, e, err := ParseTarget("billing-service/dev")
	if err != nil || a != "billing-service" || e != "dev" {
		t.Fatalf("got %q %q %v", a, e, err)
	}
	for _, bad := range []string{"", "x", "a/", "/b", "a/b/c", "a b/c", "../x/y"} {
		if _, _, err := ParseTarget(bad); err == nil {
			t.Errorf("ParseTarget(%q) accepted", bad)
		}
	}
}

func TestParseEnv(t *testing.T) {
	body := "# comment\n\nA=1\nexport B=two words # trailing\nC=\"x y\\n\\\"q\\\" #h\"\nD='lit\\n'\nDB__HOST=h\nLIST__0=a\nLIST__1=b\nBAD.KEY=x\nENVMGR_PROFILE=evil\nE=\r\n"
	vars, skipped, err := ParseEnv(body)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "1", "B": "two words", "C": "x y\n\"q\" #h", "D": "lit\\n", "DB__HOST": "h", "LIST__0": "a", "LIST__1": "b", "E": ""}
	if len(vars) != len(want) {
		t.Fatalf("vars = %v", vars)
	}
	for k, v := range want {
		if vars[k] != v {
			t.Errorf("%s = %q, want %q", k, vars[k], v)
		}
	}
	if strings.Join(skipped, ",") != "BAD.KEY,ENVMGR_PROFILE" {
		t.Errorf("skipped = %v", skipped)
	}
	for _, bad := range []string{"novalue", "=x", "A=\"open"} {
		if _, _, err := ParseEnv(bad); err == nil {
			t.Errorf("ParseEnv(%q) accepted", bad)
		}
	}
}

func serve(t *testing.T, h http.HandlerFunc) (*httptest.Server, string) {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s, s.URL // http://127.0.0.1:port is loopback
}

func TestFetch(t *testing.T) {
	var gotKey, gotPath, gotQuery string
	_, base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotPath, gotQuery = r.Header.Get("X-Api-Key"), r.URL.Path, r.URL.RawQuery
		switch r.URL.Path {
		case "/config/billing-service/dev":
			w.Write([]byte("A=1\nDB__HOST=db\n"))
		case "/config/billing-service/missing":
			http.NotFound(w, r)
		case "/config/billing-service/denied":
			http.Error(w, `{"error":"no"}`, http.StatusForbidden)
		case "/config/billing-service/unauth":
			http.Error(w, `{"error":"no"}`, http.StatusUnauthorized)
		case "/config/billing-service/boom":
			http.Error(w, "boom", http.StatusBadGateway)
		case "/config/billing-service/redir":
			http.Redirect(w, r, "https://evil.example.com/x", http.StatusFound)
		}
	})
	c := &Client{}
	res, err := c.Fetch(context.Background(), base, "billing-service", "dev", "cfs_key")
	if err != nil || res.Vars["A"] != "1" || res.Vars["DB__HOST"] != "db" {
		t.Fatalf("res=%v err=%v", res, err)
	}
	if gotKey != "cfs_key" || gotPath != "/config/billing-service/dev" || gotQuery != "format=env" {
		t.Errorf("request key=%q path=%q query=%q", gotKey, gotPath, gotQuery)
	}
	_, err = c.Fetch(context.Background(), base, "billing-service", "missing", "k")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("404: %v", err)
	}
	for _, env := range []string{"denied", "unauth"} {
		_, err = c.Fetch(context.Background(), base, "billing-service", env, "k")
		if !errors.Is(err, ErrAuth) {
			t.Errorf("%s: %v", env, err)
		}
	}
	var un *Unavailable
	if _, err = c.Fetch(context.Background(), base, "billing-service", "boom", "k"); !errors.As(err, &un) {
		t.Errorf("5xx must be Unavailable: %v", err)
	}
	if _, err = c.Fetch(context.Background(), base, "billing-service", "redir", "k"); err == nil || errors.As(err, &un) {
		t.Errorf("redirect must be a hard error: %v", err)
	}
}

func TestFetchUnreachableAndTimeout(t *testing.T) {
	s, base := serve(t, func(w http.ResponseWriter, r *http.Request) { time.Sleep(300 * time.Millisecond) })
	t.Setenv(EnvTimeout, "50ms")
	var un *Unavailable
	if _, err := (&Client{}).Fetch(context.Background(), base, "a", "b", "k"); !errors.As(err, &un) {
		t.Errorf("timeout must be Unavailable: %v", err)
	}
	s.Close()
	if _, err := (&Client{}).Fetch(context.Background(), base, "a", "b", "k"); !errors.As(err, &un) {
		t.Errorf("refused must be Unavailable: %v", err)
	}
}

func TestCache(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	if _, _, ok := c.Get("https://s", "a", "b"); ok {
		t.Fatal("empty cache hit")
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := c.Put("https://s", "a", "b", map[string]string{"K": "v"}, at); err != nil {
		t.Fatal(err)
	}
	v, got, ok := c.Get("https://s", "a", "b")
	if !ok || v["K"] != "v" || !got.Equal(at) {
		t.Fatalf("got %v %v %v", v, got, ok)
	}
	if _, _, ok := c.Get("https://s", "a", "other"); ok {
		t.Error("different env must not hit")
	}
	if err := c.Delete("https://s", "a", "b"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := c.Get("https://s", "a", "b"); ok {
		t.Error("deleted entry still hits")
	}
}

func TestKeys(t *testing.T) {
	keyring.MockInit()
	t.Setenv(EnvAPIKey, "")
	if _, _, err := FindKey("https://s", "a", "b"); !errors.Is(err, ErrNoKey) {
		t.Fatalf("want ErrNoKey, got %v", err)
	}
	if err := SaveKey("https://s", "", "", " wide "); err != nil {
		t.Fatal(err)
	}
	if k, _, err := FindKey("https://s", "a", "b"); err != nil || k != "wide" {
		t.Fatalf("server-wide fallback: %q %v", k, err)
	}
	if err := SaveKey("https://s", "a", "b", "specific"); err != nil {
		t.Fatal(err)
	}
	if k, _, _ := FindKey("https://s", "a", "b"); k != "specific" {
		t.Errorf("app/env key must win, got %q", k)
	}
	t.Setenv(EnvAPIKey, "fromenv")
	t.Setenv(EnvServer, "https://s")
	if k, from, _ := FindKey("https://s", "a", "b"); k != "fromenv" || !strings.Contains(from, EnvAPIKey) {
		t.Errorf("env override: %q %q", k, from)
	}
	t.Setenv(EnvAPIKey, "")
	if err := DeleteKey("https://s", "a", "b"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteKey("https://s", "a", "b"); err != nil {
		t.Errorf("deleting twice: %v", err)
	}
	if k, _, _ := FindKey("https://s", "a", "b"); k != "wide" {
		t.Errorf("after delete falls back to server-wide, got %q", k)
	}
}
