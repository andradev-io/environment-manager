package resolve

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve/resolvetest"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

// hangingServer accepts requests and never answers until the client gives
// up (or the test ends). arrived gets one value per request.
func hangingServer(t *testing.T) (*httptest.Server, <-chan struct{}) {
	t.Helper()
	t.Setenv(configsrc.EnvTimeout, "60s") // only the context may end a request
	arrived := make(chan struct{}, 16)
	stop := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	}))
	t.Cleanup(s.Close)
	t.Cleanup(func() { close(stop) }) // runs first: lets Close return
	return s, arrived
}

// A key lookup that ignores the context (a locked OS key store) cannot hold
// Resolve past its deadline or a cancel, through Key or KeyContext.
func TestResolveStopsWaitingForAKeyLookupThatIgnoresTheContext(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	hang := func() (string, string, error) {
		<-release
		return "", "", errors.New("released")
	}
	setters := map[string]func(*Resolver){
		"Key": func(r *Resolver) {
			r.Key = func(string, string, string) (string, string, error) { return hang() }
		},
		"KeyContext": func(r *Resolver) {
			r.Key = nil
			r.KeyContext = func(context.Context, string, string, string) (string, string, error) { return hang() }
		},
	}
	for name, set := range setters {
		t.Run(name+"/deadline", func(t *testing.T) {
			fp := &fakeProvider{}
			r := newResolver(t, nil)
			r.Secrets = fp
			set(r)
			ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
			defer cancel()
			begin := time.Now()
			p := withSecrets(srcProfile("http://127.0.0.1:1", nil), map[string]profile.SecretRef{"A": gopassRef("a")})
			_, err := r.Resolve(ctx, p)
			if elapsed := time.Since(begin); elapsed > 2*time.Second {
				t.Fatalf("Resolve took %s", elapsed)
			}
			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), `profile "dev"`) || !strings.Contains(err.Error(), configsrc.EnvAPIKey) {
				t.Fatalf("err = %v", err)
			}
			if fp.calls != 0 {
				t.Fatal("secrets were read after the key lookup failed")
			}
		})
		t.Run(name+"/cancel", func(t *testing.T) {
			r := newResolver(t, nil)
			set(r)
			ctx, cancel := context.WithCancel(context.Background())
			time.AfterFunc(100*time.Millisecond, cancel)
			done := make(chan error, 1)
			go func() {
				_, err := r.Resolve(ctx, srcProfile("http://127.0.0.1:1", nil))
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Resolve did not return after the cancel")
			}
		})
	}
}

// A hanging config server gets half of the time left: the offline cache is
// served and the secrets still get the rest as their budget.
func TestHangingConfigServerWithCacheLeavesTimeForSecrets(t *testing.T) {
	s, _ := hangingServer(t)
	var warn strings.Builder
	fp := &fakeProvider{values: map[string]string{"work/api": secretValue}}
	r := newResolver(t, nil)
	r.Warn = &warn
	r.Secrets = fp
	norm, err := configsrc.NormalizeServer(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Cache.Put(norm, "billing-service", "dev", map[string]string{"REMOTE": "cached"}, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	p := withSecrets(srcProfile(norm, nil), map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	begin := time.Now()
	got, err := r.Resolve(ctx, p)
	elapsed := time.Since(begin)
	if err != nil || got.Vars["REMOTE"] != "cached" || got.Vars["API_KEY"] != secretValue {
		t.Fatalf("Resolve = %v (vars %d)", err, len(got.Vars))
	}
	if elapsed < 800*time.Millisecond || elapsed > 1800*time.Millisecond {
		t.Fatalf("the fetch should end after about half of 2s, took %s", elapsed)
	}
	if fp.opts.BatchLimit <= 0 || fp.opts.BatchLimit > 1300*time.Millisecond {
		t.Fatalf("secrets budget = %s, want the time left (about 1s)", fp.opts.BatchLimit)
	}
	if !strings.Contains(warn.String(), "cached copy") {
		t.Fatalf("no cache warning: %q", warn.String())
	}
}

// Cancelled while the server hangs: the cache must not hide the cancel, and
// no secret is read.
func TestCancelDuringTheFetchDoesNotServeTheCache(t *testing.T) {
	s, arrived := hangingServer(t)
	fp := &fakeProvider{values: map[string]string{"work/api": secretValue}}
	r := newResolver(t, nil)
	r.Warn = &strings.Builder{}
	r.Secrets = fp
	norm, _ := configsrc.NormalizeServer(s.URL)
	if err := r.Cache.Put(norm, "billing-service", "dev", map[string]string{"REMOTE": "cached"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-arrived
		cancel()
	}()
	p := withSecrets(srcProfile(norm, nil), map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	if _, err := r.Resolve(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if fp.calls != 0 {
		t.Fatal("secrets were read after the cancel")
	}
}

func TestOptionsCarryWaitDelayAndNoBudgetWithoutDeadline(t *testing.T) {
	fp := &fakeProvider{values: map[string]string{"a": "v"}}
	r := &Resolver{Secrets: fp, WaitDelay: 500 * time.Millisecond}
	p := profile.Profile{Name: "x", Secrets: map[string]profile.SecretRef{"A": gopassRef("a")}}
	if _, err := r.Resolve(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if fp.opts.WaitDelay != 500*time.Millisecond || fp.opts.BatchLimit != 0 {
		t.Fatalf("WaitDelay %s BatchLimit %s", fp.opts.WaitDelay, fp.opts.BatchLimit)
	}
}

// With a deadline, a hanging gopass ends in ErrBatchBudget (so the hook says
// "Run: envmgr follow"), on time, and leaves no process behind.
func TestDeadlineGivesTheBatchBudgetErrorAndKillsGopass(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	script := fakeGopass.Use(t, resolvetest.Version(), resolvetest.List("work/api"),
		resolvetest.Password("work/api", "NEVER-RETURNED").Hang().WithGrandchild("hold-pipes", pidFile))
	r := &Resolver{WaitDelay: 500 * time.Millisecond}
	p := profile.Profile{Name: "prod", Secrets: map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	begin := time.Now()
	_, err := r.Resolve(ctx, p)
	if elapsed := time.Since(begin); elapsed > 4*time.Second {
		t.Fatalf("Resolve took %s", elapsed)
	}
	var se *SecretsError
	if !errors.As(err, &se) || !errors.Is(err, secrets.ErrBatchBudget) || !secrets.PromptMayHelp(se.Err) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "NEVER-RETURNED") {
		t.Fatal("value in the error")
	}
	pid := resolvetest.ReadPID(t, pidFile, 5*time.Second)
	if pid == 0 {
		t.Fatalf("the fake never started its grandchild (err %v, calls %v)", err, script.Calls())
	}
	resolvetest.WaitGone(t, pid, 10*time.Second)
	script.AllGone(10 * time.Second)
	for _, c := range script.Calls() {
		if !c.NeverPrompt() {
			t.Fatalf("prompted: %v", c.Args)
		}
	}
}

// Nothing is asked when the context has already ended.
func TestEndedContextRunsNothing(t *testing.T) {
	var keyCalls atomic.Int32
	fp := &fakeProvider{}
	r := newResolver(t, nil)
	r.Secrets = fp
	r.Key = func(string, string, string) (string, string, error) { keyCalls.Add(1); return "k", "x", nil }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := withSecrets(srcProfile("http://127.0.0.1:1", nil), map[string]profile.SecretRef{"A": gopassRef("a")})
	if _, err := r.Resolve(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if keyCalls.Load() != 0 || fp.calls != 0 {
		t.Fatalf("key %d, provider %d calls", keyCalls.Load(), fp.calls)
	}
}
