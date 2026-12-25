package selected

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
	"github.com/andradev-io/environment-manager/internal/shell"
)

// parentSelector has "remote", a profile whose config-server source a parent
// set, selected machine-wide. The resolver's person-set hooks fail the test
// (a parent-set source never consults them); app counts the exact-account
// lookups.
func parentSelector(t *testing.T, marked bool) (*Selector, *atomic.Int32, *atomic.Int32, profile.Source) {
	t.Helper()
	t.Setenv(configsrc.EnvAPIKey, "env-key-never-used")
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Api-Key") != "exact-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte("REMOTE_A=one\n"))
	}))
	t.Cleanup(srv.Close)
	src := profile.Source{Type: profile.SourceConfigServer, Server: srv.URL, App: "billing", Env: "dev"}
	s := newSelector(t, nil)
	p := profile.Profile{Name: "remote", Vars: map[string]string{"L": "1"}}
	p.AttachSource(src, true)
	p.RemoteWritten = marked
	must(t, s.Profiles.Save(p))
	var app atomic.Int32
	s.Resolver = &resolve.Resolver{
		Cache: configsrc.Cache{Dir: s.Profiles.Dir},
		Key: func(string, string, string) (string, string, error) {
			t.Error("the person-set key lookup ran for a parent-set source")
			return "", "", configsrc.ErrNoKey
		},
		AppKeyContext: func(context.Context, string, string, string) (string, string, error) {
			app.Add(1)
			return "exact-key", "the OS credential store", nil
		},
	}
	must(t, s.Set("remote"))
	return s, &hits, &app, src
}

func statusFileCount(dir string) int {
	m, _ := filepath.Glob(filepath.Join(dir, "cache", "config", "*.status.json"))
	return len(m)
}

// The hook path behaves exactly as `use`: a marked profile fails with the
// acceptance error and applies nothing; an accepted one with a closed gate
// makes no lookup and no request; with the gate open it fetches once.
// Neither refusal writes a status file.
func TestSyncParentSetSourceFollowsTheActivationRule(t *testing.T) {
	s, hits, app, src := parentSelector(t, true)
	res, err := s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
	if !errors.Is(err, resolve.ErrNotAccepted) || res.Code != "" || hits.Load() != 0 || app.Load() != 0 || statusFileCount(s.Profiles.Dir) != 0 {
		t.Fatalf("marked: res=%+v err=%v hits=%d app=%d", res, err, hits.Load(), app.Load())
	}

	// Accepted, no login record: the gate is closed.
	p, _ := s.Profiles.Get("remote")
	p.AcceptParentValues()
	must(t, s.Profiles.Save(p))
	res, err = s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
	if !errors.Is(err, configsrc.ErrNoKey) || res.Code != "" || hits.Load() != 0 || app.Load() != 0 || statusFileCount(s.Profiles.Dir) != 0 {
		t.Fatalf("closed gate: res=%+v err=%v hits=%d app=%d", res, err, hits.Load(), app.Load())
	}

	// The login record of exactly the account: one fetch, applied.
	must(t, configsrc.RecordLogin(s.Profiles.Dir, src.Server, src.App, src.Env, time.Now(), time.Second))
	res, err = s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
	if err != nil || res.Code == "" || hits.Load() != 1 || app.Load() != 1 {
		t.Fatalf("open gate: res=%+v err=%v hits=%d app=%d", res, err, hits.Load(), app.Load())
	}
}

// NoResolve still answers ErrResolveOff for a parent-set source, before
// anything is read.
func TestSyncParentSetSourceNoResolve(t *testing.T) {
	s, hits, app, _ := parentSelector(t, false)
	s.NoResolve = true
	_, err := s.SyncContext(context.Background(), shell.Bash, emptyLookup, false)
	if !errors.Is(err, ErrResolveOff) || hits.Load() != 0 || app.Load() != 0 {
		t.Fatalf("err=%v hits=%d app=%d", err, hits.Load(), app.Load())
	}
}
