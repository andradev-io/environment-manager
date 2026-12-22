package resolve

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/zalando/go-keyring"
)

// A profile that names a server the user never trusted must not get
// $ENVMGR_CONFIG_API_KEY: no request is made at all.
func TestResolveSendsNothingToUntrustedServer(t *testing.T) {
	keyring.MockInit()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Write([]byte("A=1\n"))
	}))
	defer srv.Close()
	t.Setenv(configsrc.EnvAPIKey, "ci-secret-key")
	t.Setenv(configsrc.EnvServer, "")
	t.Setenv(configsrc.EnvTrustedServers, "")

	r := &Resolver{Cache: configsrc.Cache{Dir: t.TempDir()}, Warn: &bytes.Buffer{}}
	_, err := r.Remote(context.Background(), srcProfile(srv.URL, nil))
	if !errors.Is(err, configsrc.ErrEnvKeyUntrusted) {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("the server received %d request(s)", hits.Load())
	}
	if strings.Contains(err.Error(), "ci-secret-key") {
		t.Fatalf("error leaks the key: %v", err)
	}

	t.Setenv(configsrc.EnvTrustedServers, srv.URL)
	if _, err := r.Remote(context.Background(), srcProfile(srv.URL, nil)); err != nil || hits.Load() != 1 {
		t.Fatalf("trusted: err=%v hits=%d", err, hits.Load())
	}
}

// Variables a server may not set are dropped and warned about, from a live
// fetch and from a cache written before the list existed.
func TestResolveDropsUnsafeServerVariables(t *testing.T) {
	var warn bytes.Buffer
	r := newResolver(t, &warn)
	up := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write([]byte("URL=x\nPATH=/evil\nLD_PRELOAD=/x.so\n"))
	}))
	defer srv.Close()
	p := srcProfile(srv.URL, nil)
	got, err := r.Remote(context.Background(), p)
	if err != nil || len(got) != 1 || got["URL"] != "x" {
		t.Fatalf("live: %v %v", got, err)
	}
	if !strings.Contains(warn.String(), `"PATH"`) || !strings.Contains(warn.String(), `"LD_PRELOAD"`) {
		t.Fatalf("no warning: %q", warn.String())
	}

	// An old cache that still holds PATH.
	if err := r.Cache.Put(srv.URL, "billing-service", "dev", map[string]string{"URL": "x", "PATH": "/evil"}, r.now()); err != nil {
		t.Fatal(err)
	}
	up = false
	got, err = r.Remote(context.Background(), p)
	if err != nil || len(got) != 1 || got["PATH"] != "" {
		t.Fatalf("cache: %v %v", got, err)
	}
}
