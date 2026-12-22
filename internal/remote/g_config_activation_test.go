package remote

// Admin panel phase G, section 9 group 4: detach-then-attach and
// delete-then-attach over a person-set source, with a server-wide key and
// $ENVMGR_CONFIG_API_KEY available, end in a parent-set source whose
// activation reads no key and makes no request until a login record exists
// for exactly the new account. The activation rule is the resolver's
// (wp-cfglocal): this test skips until configsrc's status files and the
// resolver's parent-set rule are merged (branch g/wp-cfglocal).

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
)

func TestConfigDetachOrDeleteThenAttachActivation(t *testing.T) {
	isolateHome(t)
	w := newConfigWorld(t)
	realStatus(t, w.store.Dir)
	t.Setenv("ENVMGR_CONFIG_API_KEY", "env-key")
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		rw.Header().Set("Content-Type", "text/plain")
		_, _ = rw.Write([]byte("A=1\n"))
	}))
	t.Cleanup(srv.Close)
	server := "http://" + srv.Listener.Addr().String()
	var personLookups, appLookups atomic.Int64
	appKey := ""
	r := resolve.ForStore(w.store, nil)
	r.Key = func(string, string, string) (string, string, error) {
		personLookups.Add(1)
		return "server-wide-key", "test", nil
	}
	r.KeyContext = func(context.Context, string, string, string) (string, string, error) {
		personLookups.Add(1)
		return "server-wide-key", "test", nil
	}
	r.KeyScopedContext = func(context.Context, string, string, string) (string, string, string, error) {
		personLookups.Add(1)
		return "server-wide-key", "test", configsrc.ScopeServer, nil
	}
	r.AppKeyContext = func(context.Context, string, string, string) (string, string, error) {
		appLookups.Add(1)
		if appKey == "" {
			return "", "", configsrc.ErrNoKey
		}
		return appKey, "test", nil
	}
	mine := srcOf(server, "billing", "dev")
	for _, first := range []Job{detachJob("dev"), {Op: OpDelete, Args: JobArgs{Profile: "dev"}}} {
		hits.Store(0)
		personLookups.Store(0)
		appLookups.Store(0)
		appKey = ""
		w.save(t, profile.Profile{Name: "dev", Vars: map[string]string{"L": "1"}, Source: &mine})
		if res := w.run(t, w.rw(), first); !res.OK {
			t.Fatalf("%s: %+v", first.Op, res)
		}
		if res := w.run(t, w.rw(), attachJob("dev", server, "payroll", "dev")); !res.OK || res.Config.SetBy != ConfigSetByParent {
			t.Fatalf("attach after %s: %+v", first.Op, res)
		}
		// Not accepted, then accepted with the gate closed: nothing is read
		// and nothing is sent.
		for i := range 2 {
			if i == 1 {
				p := w.get(t, "dev")
				p.AcceptParentValues()
				w.save(t, p)
			}
			if _, err := r.Remote(context.Background(), w.get(t, "dev")); err == nil {
				t.Fatalf("after %s (step %d): the parent-set source fetched", first.Op, i)
			}
		}
		if hits.Load() != 0 || personLookups.Load() != 0 || appLookups.Load() != 0 {
			t.Fatalf("after %s: %d requests, %d person-set lookups, %d app lookups", first.Op, hits.Load(), personLookups.Load(), appLookups.Load())
		}
		// A login record for exactly the new account opens the gate: the
		// exact app/env key is used, once.
		if err := configsrc.RecordLogin(w.store.Dir, server, "payroll", "dev", time.Now(), 2*time.Second); err != nil {
			t.Fatal(err)
		}
		appKey = "payroll-key"
		if _, err := r.Remote(context.Background(), w.get(t, "dev")); err != nil {
			t.Fatalf("after %s with a login record: %v", first.Op, err)
		}
		if hits.Load() != 1 || personLookups.Load() != 0 || appLookups.Load() != 1 {
			t.Fatalf("after %s with a login record: %d requests, %d person-set lookups, %d app lookups", first.Op, hits.Load(), personLookups.Load(), appLookups.Load())
		}
		if err := configsrc.ClearLogin(w.store.Dir, server, "payroll", "dev", time.Now(), 2*time.Second); err != nil {
			t.Fatal(err)
		}
		if err := w.store.Delete("dev"); err != nil {
			t.Fatal(err)
		}
	}
}
