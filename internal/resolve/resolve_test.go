package resolve

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
)

func newResolver(t *testing.T, warn *bytes.Buffer) *Resolver {
	t.Helper()
	return &Resolver{
		Cache: configsrc.Cache{Dir: t.TempDir()},
		Warn:  warn,
		Key: func(server, app, env string) (string, string, error) {
			return "cfs_test", "test", nil
		},
	}
}

func srcProfile(server string, local map[string]string) profile.Profile {
	return profile.Profile{
		Name:   "dev",
		Vars:   local,
		Source: &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing-service", Env: "dev"},
	}
}

func TestResolveNoSourceIsUntouched(t *testing.T) {
	p := profile.Profile{Name: "x", Vars: map[string]string{"A": "1"}}
	got, err := newResolver(t, nil).Resolve(context.Background(), p)
	if err != nil || got.Vars["A"] != "1" || len(got.Vars) != 1 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestResolveMergesLocalOverRemote(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "cfs_test" {
			t.Error("missing key header")
		}
		w.Write([]byte("URL=remote\nDB__HOST=db\nBAD.KEY=1\n"))
	}))
	defer s.Close()
	var warn bytes.Buffer
	got, err := newResolver(t, &warn).Resolve(context.Background(), srcProfile(s.URL, map[string]string{"URL": "local", "EXTRA": "e"}))
	if err != nil {
		t.Fatal(err)
	}
	if got.Vars["URL"] != "local" || got.Vars["DB__HOST"] != "db" || got.Vars["EXTRA"] != "e" || len(got.Vars) != 3 {
		t.Errorf("vars = %v", got.Vars)
	}
	if !strings.Contains(warn.String(), "BAD.KEY") {
		t.Errorf("skipped key not reported: %q", warn.String())
	}
}

func TestResolveOfflineUsesCacheOnlyWhenUnavailable(t *testing.T) {
	mode := "ok"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "ok":
			w.Write([]byte("A=fresh\n"))
		case "5xx":
			http.Error(w, "x", http.StatusServiceUnavailable)
		case "404":
			http.NotFound(w, r)
		case "403":
			http.Error(w, "x", http.StatusForbidden)
		}
	}))
	defer s.Close()
	var warn bytes.Buffer
	r := newResolver(t, &warn)
	r.Now = func() time.Time { return time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC) }
	p := srcProfile(s.URL, nil)
	if _, err := r.Resolve(context.Background(), p); err != nil {
		t.Fatal(err)
	}

	mode = "5xx"
	got, err := r.Resolve(context.Background(), p)
	if err != nil || got.Vars["A"] != "fresh" {
		t.Fatalf("5xx should fall back to cache: %v %v", got.Vars, err)
	}
	if !strings.Contains(warn.String(), "cached copy") {
		t.Errorf("no stale warning: %q", warn.String())
	}

	for _, m := range []string{"404", "403"} {
		mode = m
		if got, err := r.Resolve(context.Background(), p); err == nil {
			t.Errorf("%s must fail, not serve the cache (got %v)", m, got.Vars)
		}
	}

	s.Close()
	if got, err := r.Resolve(context.Background(), p); err != nil || got.Vars["A"] != "fresh" {
		t.Errorf("unreachable should fall back to cache: %v %v", got.Vars, err)
	}
}

func TestResolveUnavailableWithoutCacheFails(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "x", http.StatusBadGateway)
	}))
	defer s.Close()
	_, err := newResolver(t, nil).Resolve(context.Background(), srcProfile(s.URL, nil))
	if err == nil || !strings.Contains(err.Error(), "no cached copy") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveNoKeyExplainsLogin(t *testing.T) {
	r := newResolver(t, nil)
	r.Key = func(string, string, string) (string, string, error) { return "", "", configsrc.ErrNoKey }
	_, err := r.Resolve(context.Background(), srcProfile("http://localhost:1", nil))
	if err == nil || !strings.Contains(err.Error(), `run "envmgr config login --profile dev"`) || strings.Contains(err.Error(), "--server") {
		t.Fatalf("err = %v", err)
	}
}
