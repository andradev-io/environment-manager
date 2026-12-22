package resolve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
)

var cacheNow = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

// downServer answers 503; Remote must then decide on the cache.
func downServer(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

// cachedAt returns a resolver whose cache holds REMOTE=cached fetched age ago.
func cachedAt(t *testing.T, server string, age time.Duration, warn *bytes.Buffer) *Resolver {
	t.Helper()
	r := newResolver(t, warn)
	r.Now = func() time.Time { return cacheNow }
	if err := r.Cache.Put(server, "billing-service", "dev", map[string]string{"REMOTE": "cached"}, cacheNow.Add(-age)); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestResolveDoesNotServeAnExpiredCache(t *testing.T) {
	t.Setenv(configsrc.EnvCacheMaxAge, "")
	srv := downServer(t)
	var warn bytes.Buffer
	r := cachedAt(t, srv, 8*24*time.Hour, &warn)
	got, err := r.Remote(context.Background(), srcProfile(srv, nil))
	if err == nil {
		t.Fatalf("expired cache served: %v", got)
	}
	var un *configsrc.Unavailable
	if !errors.As(err, &un) || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("the fetch error is lost: %v", err)
	}
	if !strings.Contains(err.Error(), "8d old") || !strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), configsrc.EnvCacheMaxAge) {
		t.Fatalf("no expiry note: %v", err)
	}
	if strings.Contains(warn.String(), "using the cached copy") {
		t.Fatalf("expired copy announced as used: %q", warn.String())
	}
}

func TestResolveWarnsWhenTheCacheNearlyExpires(t *testing.T) {
	t.Setenv(configsrc.EnvCacheMaxAge, "")
	srv := downServer(t)

	var warn bytes.Buffer
	r := cachedAt(t, srv, 24*time.Hour, &warn)
	if got, err := r.Remote(context.Background(), srcProfile(srv, nil)); err != nil || got["REMOTE"] != "cached" {
		t.Fatalf("fresh copy: %v %v", got, err)
	}
	if !strings.Contains(warn.String(), "using the cached copy") || !strings.Contains(warn.String(), "(1d old)") || strings.Contains(warn.String(), "EXPIRES SOON") {
		t.Fatalf("fresh warning = %q", warn.String())
	}

	warn.Reset()
	r = cachedAt(t, srv, 6*24*time.Hour, &warn) // past 80% of 7 days
	if got, err := r.Remote(context.Background(), srcProfile(srv, nil)); err != nil || got["REMOTE"] != "cached" {
		t.Fatalf("near expiry: %v %v", got, err)
	}
	if !strings.Contains(warn.String(), "EXPIRES SOON") || !strings.Contains(warn.String(), "in 1d") || !strings.Contains(warn.String(), "max age 7d") {
		t.Fatalf("near-expiry warning = %q", warn.String())
	}
}

func TestResolveCacheMaxAgeFromEnv(t *testing.T) {
	srv := downServer(t)
	cases := []struct {
		env    string
		age    time.Duration
		served bool
	}{
		{"garbage", 6*24*time.Hour + 23*time.Hour, true}, // falls back to 7 days
		{"garbage", 8 * 24 * time.Hour, false},
		{"-5h", 8 * 24 * time.Hour, false},
		{"0", 6 * 24 * time.Hour, true},
		{"48h", 3 * 24 * time.Hour, false},
		{"48h", 24 * time.Hour, true},
		{"30d", 20 * 24 * time.Hour, true},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/%v", c.env, c.age), func(t *testing.T) {
			t.Setenv(configsrc.EnvCacheMaxAge, c.env)
			r := cachedAt(t, srv, c.age, &bytes.Buffer{})
			got, err := r.Remote(context.Background(), srcProfile(srv, nil))
			if served := err == nil && got["REMOTE"] == "cached"; served != c.served {
				t.Fatalf("served=%v, want %v (err %v)", served, c.served, err)
			}
		})
	}
}

// An answer over the limits fails whole, is not cached, does not replace the
// copy already cached and is not answered from it (the server did answer).
func TestResolveRefusesAnAnswerOverTheLimits(t *testing.T) {
	var body strings.Builder
	for i := 0; i <= configsrc.MaxVars; i++ {
		fmt.Fprintf(&body, "V%d=1\n", i)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body.String()))
	}))
	defer srv.Close()

	r := newResolver(t, &bytes.Buffer{})
	if _, err := r.Remote(context.Background(), srcProfile(srv.URL, nil)); !errors.Is(err, configsrc.ErrLimits) {
		t.Fatalf("err = %v", err)
	}
	if _, _, ok := r.Cache.Get(srv.URL, "billing-service", "dev"); ok {
		t.Fatal("a refused answer was cached")
	}

	if err := r.Cache.Put(srv.URL, "billing-service", "dev", map[string]string{"OLD": "1"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	got, err := r.Resolve(context.Background(), srcProfile(srv.URL, nil))
	if !errors.Is(err, configsrc.ErrLimits) || len(got.Vars) != 0 {
		t.Fatalf("resolve: %v %v", got.Vars, err)
	}
	if vars, _, ok := r.Cache.Get(srv.URL, "billing-service", "dev"); !ok || vars["OLD"] != "1" || len(vars) != 1 {
		t.Fatalf("cache changed: %v %v", vars, ok)
	}
}

// Names a server may not set are dropped from a cached copy with a warning.
func TestResolveWarnsAboutNamesDroppedFromTheCache(t *testing.T) {
	t.Setenv(configsrc.EnvCacheMaxAge, "")
	srv := downServer(t)
	var warn bytes.Buffer
	r := newResolver(t, &warn)
	r.Now = func() time.Time { return cacheNow }
	if err := r.Cache.Put(srv, "billing-service", "dev", map[string]string{"URL": "x", "PATH": "/evil", "ENVMGR_PROFILE": "p"}, cacheNow); err != nil {
		t.Fatal(err)
	}
	got, err := r.Remote(context.Background(), srcProfile(srv, nil))
	if err != nil || len(got) != 1 || got["URL"] != "x" {
		t.Fatalf("%v %v", got, err)
	}
	if !strings.Contains(warn.String(), "ENVMGR_PROFILE, PATH") || !strings.Contains(warn.String(), "2 variable(s)") {
		t.Fatalf("warning = %q", warn.String())
	}
}
