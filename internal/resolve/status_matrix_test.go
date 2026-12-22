package resolve

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
)

// Only an unavailable server (5xx, timeout, refused connection) may be
// answered from the offline cache. Every answer that says something about
// the key or the target (400, 401, 403, 404, other 4xx) and every redirect
// fails, even with a cached copy: serving stale values there would hide a
// revoked key or a removed environment.
func TestResolveNeverServesCacheOn400And401AndRedirect(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusOK
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		code := status
		mu.Unlock()
		switch {
		case code == http.StatusOK:
			w.Write([]byte("A=fresh\n"))
		case code == -1: // hang past the client timeout
			time.Sleep(500 * time.Millisecond)
		case code >= 300 && code < 400:
			w.Header().Set("Location", "https://elsewhere.example.com/config/x")
			w.WriteHeader(code)
		default:
			http.Error(w, "nope", code)
		}
	}))
	defer s.Close()
	set := func(code int) { mu.Lock(); status = code; mu.Unlock() }

	var warn bytes.Buffer
	r := newResolver(t, &warn)
	p := srcProfile(s.URL, nil)
	if got, err := r.Resolve(context.Background(), p); err != nil || got.Vars["A"] != "fresh" {
		t.Fatalf("priming the cache: %v %v", got.Vars, err)
	}
	if _, _, ok := r.Cache.Get(s.URL, "billing-service", "dev"); !ok {
		t.Fatal("the cache was not primed")
	}

	hard := []int{400, 401, 403, 404, 405, 409, 410, 422, 429, 301, 302, 303, 307, 308}
	for _, code := range hard {
		t.Run(fmt.Sprintf("HTTP %d fails", code), func(t *testing.T) {
			set(code)
			warn.Reset()
			got, err := r.Resolve(context.Background(), p)
			if err == nil {
				t.Fatalf("served %v instead of failing", got.Vars)
			}
			if len(got.Vars) != 0 {
				t.Fatalf("an error must come with an empty profile, got %v", got.Vars)
			}
			if strings.Contains(warn.String(), "cached copy") || strings.Contains(err.Error(), "cached copy") {
				t.Fatalf("the cache was offered: err=%v warn=%q", err, warn.String())
			}
			if code >= 300 && code < 400 && !strings.Contains(err.Error(), "redirect") {
				t.Errorf("a redirect should say so: %v", err)
			}
		})
	}

	soft := []int{500, 502, 503, 504}
	for _, code := range soft {
		t.Run(fmt.Sprintf("HTTP %d serves the cache", code), func(t *testing.T) {
			set(code)
			warn.Reset()
			got, err := r.Resolve(context.Background(), p)
			if err != nil || got.Vars["A"] != "fresh" {
				t.Fatalf("want the cached copy: %v %v", got.Vars, err)
			}
			if !strings.Contains(warn.String(), "cached copy") {
				t.Errorf("no stale warning: %q", warn.String())
			}
		})
	}

	t.Run("timeout serves the cache", func(t *testing.T) {
		t.Setenv(configsrc.EnvTimeout, "50ms")
		set(-1)
		warn.Reset()
		got, err := r.Resolve(context.Background(), p)
		if err != nil || got.Vars["A"] != "fresh" {
			t.Fatalf("want the cached copy: %v %v", got.Vars, err)
		}
		if !strings.Contains(warn.String(), "did not answer in time") {
			t.Errorf("warning does not name the timeout: %q", warn.String())
		}
	})

	t.Run("refused connection serves the cache", func(t *testing.T) {
		s.Close()
		warn.Reset()
		got, err := r.Resolve(context.Background(), p)
		if err != nil || got.Vars["A"] != "fresh" {
			t.Fatalf("want the cached copy: %v %v", got.Vars, err)
		}
		if !strings.Contains(warn.String(), "cached copy") {
			t.Errorf("no stale warning: %q", warn.String())
		}
	})
}

// Current behaviour, pinned so a change is deliberate: a hard failure (here
// 401, as for a revoked key) does not delete the cached copy, so a later
// outage still serves the values fetched with the old key. Deleting the
// copy on 401/403/404 would be a reasonable change; update this test then.
func TestHardFailureCurrentlyKeepsTheCachedCopy(t *testing.T) {
	var mu sync.Mutex
	status := http.StatusOK
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		code := status
		mu.Unlock()
		if code == http.StatusOK {
			w.Write([]byte("A=fresh\n"))
			return
		}
		http.Error(w, "x", code)
	}))
	defer s.Close()
	set := func(code int) { mu.Lock(); status = code; mu.Unlock() }

	r := newResolver(t, &bytes.Buffer{})
	p := srcProfile(s.URL, nil)
	if _, err := r.Resolve(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	set(http.StatusUnauthorized)
	if _, err := r.Resolve(context.Background(), p); err == nil {
		t.Fatal("401 accepted")
	}
	set(http.StatusServiceUnavailable)
	if got, err := r.Resolve(context.Background(), p); err != nil || got.Vars["A"] != "fresh" {
		t.Fatalf("current behaviour: the copy survives a 401: %v %v", got.Vars, err)
	}
}
