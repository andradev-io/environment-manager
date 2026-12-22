package steps

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/andradev-io/environment-manager/internal/configsrc"
	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/setup"
)

// serverKeys is a fake credential store keyed like the real one: per server
// and target ("<server>|<app>/<env>").
type serverKeys struct {
	mu    sync.Mutex
	keys  map[string]string
	saved []string
}

func (s *serverKeys) install(f *fixture) {
	s.keys = map[string]string{}
	f.d.findKey = func(ctx context.Context, server, app, env string) (string, string, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if k, ok := s.keys[server+"|"+app+"/"+env]; ok {
			return k, "the OS credential store", nil
		}
		return "", "", configsrc.ErrNoKey
	}
	f.d.saveKey = func(_, server, app, env, key string) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.saved = append(s.saved, server+"|"+app+"/"+env+"="+key)
		s.keys[server+"|"+app+"/"+env] = key
		return nil
	}
}

func (s *serverKeys) set(server, target, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[server+"|"+target] = key
}

func (s *serverKeys) savedList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.saved...)
}

// recorder is a loopback config server that records every request's key.
type recorder struct {
	url  string
	hits atomic.Int32
	mu   sync.Mutex
	keys []string
}

func newRecorder(t *testing.T) *recorder {
	t.Helper()
	r := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hits.Add(1)
		r.mu.Lock()
		r.keys = append(r.keys, req.Header.Get("X-Api-Key"))
		r.mu.Unlock()
		fmt.Fprint(w, "X=1\n")
	}))
	t.Cleanup(srv.Close)
	r.url = srv.URL
	return r
}

func (r *recorder) sentKeys() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.keys...)
}

func saveSourced(t *testing.T, f *fixture, name, server string) {
	t.Helper()
	if err := f.env.Store.Save(profile.Profile{Name: name, Vars: map[string]string{}, Source: &profile.Source{Type: profile.SourceConfigServer, Server: server, App: "billing", Env: "dev"}}); err != nil {
		t.Fatal(err)
	}
}

// Finding 1: the source was in place at the preview (a resume), then the
// profile is pointed at another server before Run. Run fetches nothing,
// sends no key anywhere and saves none, and says why.
func TestProfilesFetchOnlyTheConfirmedSource(t *testing.T) {
	for _, typed := range []bool{false, true} {
		f := newFixture(t)
		ks := &serverKeys{}
		ks.install(f)
		a, b := newRecorder(t), newRecorder(t)
		ks.set(b.url, "billing/dev", "KEY-FOR-B")
		input := "4\nd\n"
		if typed {
			input = "4\n" + typedKey + "\nd\n"
		} else {
			ks.set(a.url, "billing/dev", "KEY-FOR-A")
		}
		saveSourced(t, f, "remote", a.url)
		env := f.newEnv(nil)
		op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), f.termAsker(input).ask)
		if err != nil || op == nil {
			t.Fatalf("typed %v: %v %v", typed, op, err)
		}
		if pv := previewText(op); !strings.Contains(pv, a.url) || strings.Contains(pv, b.url) {
			t.Fatalf("preview:\n%s", pv)
		}
		saveSourced(t, f, "remote", b.url) // changed after the preview
		res, out, _ := runAttended(t, context.Background(), op, nil)
		if res.Outcome != setup.Failed || res.Err == nil || !strings.Contains(res.Err.Error(), "changed since the preview") {
			t.Errorf("typed %v: %v %v\n%s", typed, res.Outcome, res.Err, out)
		}
		if a.hits.Load()+b.hits.Load() != 0 {
			t.Errorf("typed %v: fetched (a %v, b %v)", typed, a.sentKeys(), b.sentKeys())
		}
		if s := ks.savedList(); len(s) != 0 {
			t.Errorf("typed %v: a key was saved: %v", typed, s)
		}
	}
}

// Finding 1, the window: the source is set by this run, then changed between
// the key save and the fetch. The fetch does not follow it.
func TestProfilesFetchDoesNotFollowAChangeDuringRun(t *testing.T) {
	f := newFixture(t)
	ks := &serverKeys{}
	ks.install(f)
	a, b := newRecorder(t), newRecorder(t)
	ks.set(b.url, "billing/dev", "KEY-FOR-B")
	save := f.d.saveKey
	f.d.saveKey = func(home, server, app, env, key string) error {
		err := save(home, server, app, env, key)
		saveSourced(t, f, "remote", b.url) // someone else, right after the key was saved
		return err
	}
	env := f.newEnv(nil)
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env),
		f.termAsker("2\nremote\n"+a.url+"\nbilling/dev\n"+typedKey+"\nd\n").ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	res, out, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Failed {
		t.Errorf("%v %v\n%s", res.Outcome, res.Err, out)
	}
	if b.hits.Load() != 0 {
		t.Errorf("the fetch went to the unconfirmed server with %v", b.sentKeys())
	}
	if a.hits.Load() != 0 {
		t.Errorf("fetched although the profile no longer points at the confirmed source")
	}
}

// Finding 1: the confirmed source is the one fetched (with its own key).
func TestProfilesFetchUsesTheConfirmedSource(t *testing.T) {
	f := newFixture(t)
	ks := &serverKeys{}
	ks.install(f)
	a := newRecorder(t)
	ks.set(a.url, "billing/dev", "KEY-FOR-A")
	saveSourced(t, f, "remote", a.url)
	env := f.newEnv(nil)
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), f.termAsker("4\nd\n").ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v", op, err)
	}
	if res, out, _ := runAttended(t, context.Background(), op, nil); res.Outcome != setup.Done {
		t.Fatalf("%v %v\n%s", res.Outcome, res.Err, out)
	}
	if k := a.sentKeys(); len(k) != 1 || k[0] != "KEY-FOR-A" {
		t.Errorf("sent %v", k)
	}
}

// Finding 2: a default server from $ENVMGR_CONFIG_URL is never shown with
// credentials; one that the address rules refuse is not offered at all, and
// a usable one is offered in its normalized form and accepted with Enter.
func TestProfilesDefaultServerHidesCredentials(t *testing.T) {
	for _, bad := range []string{"https://user:SEKRIT-TOK@config.example.invalid", "https://config.example.invalid/?token=SEKRIT-TOK", "https://config.example.invalid/#SEKRIT-TOK"} {
		f := newFixture(t)
		f.env.Environ = withEnv(f.env.Environ, configsrc.EnvServer, bad)
		env := f.newEnv(nil)
		rig := f.termAsker("2\nremote\n\n\n\n")
		_, _ = prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
		out := rig.out.String()
		if strings.Contains(out, "SEKRIT-TOK") {
			t.Errorf("%s: shown:\n%s", bad, out)
		}
		if !strings.Contains(out, configsrc.EnvServer) {
			t.Errorf("%s: no note that $%s cannot be used:\n%s", bad, configsrc.EnvServer, out)
		}
	}
	f := newFixture(t)
	ks := &serverKeys{}
	ks.install(f)
	a := newRecorder(t)
	ks.set(a.url, "billing/dev", "K")
	f.env.Environ = withEnv(f.env.Environ, configsrc.EnvServer, a.url+"/")
	env := f.newEnv(nil)
	rig := f.termAsker("2\nremote\n\nbilling/dev\nd\n")
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v\n%s", op, err, rig.out.String())
	}
	if !strings.Contains(rig.out.String(), "["+a.url+"]") || !strings.Contains(previewText(op), "--server "+a.url) {
		t.Errorf("the normalized default was not offered or taken:\n%s\n%s", rig.out.String(), previewText(op))
	}
}

// Finding 3: the same config-server offer twice in one batch: the later
// answer replaces the earlier one (one save with the latest key, one fetch).
func TestProfilesSameConfigOfferTwiceReplaces(t *testing.T) {
	f := newFixture(t)
	ks := &serverKeys{}
	ks.install(f)
	a := newRecorder(t)
	env := f.newEnv(nil)
	in := "2\nremote\n" + a.url + "\nbilling/dev\nKEY-ONE-typo\n2\nremote\n" + a.url + "\nbilling/dev\nKEY-TWO\nd\n"
	rig := f.termAsker(in)
	op, err := prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), rig.ask)
	if err != nil || op == nil {
		t.Fatalf("%v %v\n%s", op, err, rig.out.String())
	}
	pv := previewText(op)
	if n := strings.Count(pv, "envmgr config login"); n != 1 {
		t.Errorf("%d key saves previewed:\n%s", n, pv)
	}
	if n := strings.Count(pv, "Fetch billing/dev"); n != 1 {
		t.Errorf("%d fetches previewed:\n%s", n, pv)
	}
	if n := strings.Count(pv, "pull its variables"); n != 1 {
		t.Errorf("%d source writes previewed:\n%s", n, pv)
	}
	res, out, _ := runAttended(t, context.Background(), op, nil)
	if res.Outcome != setup.Done || strings.Contains(out, "meanwhile") {
		t.Errorf("%v %v\n%s", res.Outcome, res.Err, out)
	}
	if s := ks.savedList(); len(s) != 1 || !strings.HasSuffix(s[0], "=KEY-TWO") {
		t.Errorf("saved %v", s)
	}
	if a.hits.Load() != 1 {
		t.Errorf("%d fetches", a.hits.Load())
	}
	// A second answer with another server replaces the first one too.
	f = newFixture(t)
	ks = &serverKeys{}
	ks.install(f)
	b := newRecorder(t)
	ks.set(b.url, "billing/dev", "K")
	env = f.newEnv(nil)
	in = "2\nremote\n" + a.url + "\nbilling/dev\nKEY-A\n2\nremote\n" + b.url + "\nbilling/dev\nd\n"
	op, err = prepare(t, f.step(setup.IDProfiles), env, f.detect(setup.IDProfiles, env), f.termAsker(in).ask)
	if err != nil || op == nil {
		t.Fatal(err)
	}
	if pv := previewText(op); strings.Contains(pv, a.url) || strings.Contains(pv, "config login") {
		t.Errorf("the earlier answer is still planned:\n%s", pv)
	}
}
