package resolve

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secrets"
)

const secretValue = "s3cr3t-value-never-shown"

// fakeProvider records what it was asked and answers from values.
type fakeProvider struct {
	values map[string]string // path -> value
	err    error
	calls  int
	refs   map[string]profile.SecretRef
	opts   secrets.Options
}

func (f *fakeProvider) Name() string { return profile.ProviderGopass }

func (f *fakeProvider) Read(_ context.Context, refs map[string]profile.SecretRef, opts secrets.Options) (map[string]string, error) {
	f.calls++
	f.refs, f.opts = refs, opts
	if f.err != nil {
		return nil, f.err
	}
	out := map[string]string{}
	for name, ref := range refs {
		out[name] = f.values[ref.Path]
	}
	return out, nil
}

func gopassRef(path string) profile.SecretRef {
	return profile.SecretRef{Provider: profile.ProviderGopass, Path: path}
}

func withSecrets(p profile.Profile, refs map[string]profile.SecretRef) profile.Profile {
	p.Secrets = refs
	return p
}

func TestResolveWithoutSecretsNeverRunsTheProvider(t *testing.T) {
	fp := &fakeProvider{}
	r := newResolver(t, nil)
	r.Secrets = fp
	p := profile.Profile{Name: "x", Vars: map[string]string{"A": "1"}}
	got, err := r.Resolve(context.Background(), p)
	if err != nil || fp.calls != 0 || !reflectEqual(got.Vars, p.Vars) {
		t.Fatalf("got %v err %v calls %d", got.Vars, err, fp.calls)
	}
	// Unchanged means the same profile: it can still be saved.
	if err := (&profile.Store{Dir: t.TempDir()}).Save(got); err != nil {
		t.Fatalf("plain profile no longer saves: %v", err)
	}
}

func reflectEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestResolveReadsReferencesWithoutSource(t *testing.T) {
	fp := &fakeProvider{values: map[string]string{"work/api": secretValue}}
	r := newResolver(t, nil)
	r.Secrets = fp
	p := withSecrets(profile.Profile{Name: "dev", Vars: map[string]string{"URL": "u"}}, map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	got, err := r.Resolve(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Vars["API_KEY"] != secretValue || got.Vars["URL"] != "u" || len(got.Vars) != 2 || got.HasSecrets() {
		t.Fatalf("vars %v secrets %v", got.Vars, got.Secrets)
	}
	if fp.opts.Mode != secrets.NeverPrompt {
		t.Fatalf("zero-value resolver must never prompt, got mode %v", fp.opts.Mode)
	}
	if err := (&profile.Store{Dir: t.TempDir()}).Save(got); !errors.Is(err, profile.ErrResolvedSave) {
		t.Fatalf("resolved profile saved: %v", err)
	}
	if _, ok := p.Vars["API_KEY"]; ok {
		t.Fatal("input profile changed")
	}
}

// The provider gets the environment with the active profile undone.
func TestResolveGivesTheProviderACleanEnvironment(t *testing.T) {
	fp := &fakeProvider{values: map[string]string{"p": "v"}}
	r := newResolver(t, nil)
	r.Secrets = fp
	r.Environ = []string{"PATH=/evil", "ENVMGR_PROFILE=evil", "ENVMGR_VARS=PATH,GNUPGHOME", "ENVMGR_PREV_PATH=/good", "GNUPGHOME=/evil-gnupg"}
	p := withSecrets(profile.Profile{Name: "dev", Vars: map[string]string{}}, map[string]profile.SecretRef{"K": gopassRef("p")})
	if _, err := r.Resolve(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if strings.Join(fp.opts.Env, ";") != "PATH=/good" {
		t.Fatalf("provider env %q", fp.opts.Env)
	}
}

func TestResolveSecretsFailureIsAllOrNothing(t *testing.T) {
	cause := &secrets.RefError{Var: "API_KEY", Ref: gopassRef("work/api"), Cause: secrets.ErrReadFailed}
	fp := &fakeProvider{err: cause}
	r := newResolver(t, nil)
	r.Secrets = fp
	p := withSecrets(profile.Profile{Name: "dev", Vars: map[string]string{"URL": "u"}}, map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	got, err := r.Resolve(context.Background(), p)
	var se *SecretsError
	if !errors.As(err, &se) || se.Profile != "dev" || !errors.Is(err, secrets.ErrReadFailed) {
		t.Fatalf("err = %#v", err)
	}
	if got.Name != "" || got.Vars != nil {
		t.Fatalf("profile returned on error: %+v", got)
	}
	if !strings.HasPrefix(err.Error(), `profile "dev": API_KEY (gopass work/api)`) {
		t.Fatalf("message %q", err)
	}
}

// Only a failure a prompt could fix gets the caller's command (see the use,
// run and follow tests for those, with the fake gopass).
func TestWithTerminalHintLeavesOtherErrorsAlone(t *testing.T) {
	plain := errors.New("not a secrets error")
	if got := WithTerminalHint(plain, "envmgr use dev"); got != plain {
		t.Fatalf("WithTerminalHint changed %v into %v", plain, got)
	}
	noPrompt := &SecretsError{Profile: "dev", Err: &secrets.RefError{Var: "A", Ref: gopassRef("a"), Cause: secrets.ErrFieldNotFound}}
	if got := WithTerminalHint(noPrompt, "envmgr use dev"); got != error(noPrompt) || strings.Contains(got.Error(), "envmgr use") {
		t.Fatalf("WithTerminalHint added a hint to %v: %v", noPrompt, got)
	}
}

func TestSecretsErrorPutsTheHintLast(t *testing.T) {
	err := &SecretsError{Profile: "dev", Err: errors.New("A (gopass a): cause"), Hint: "run `x` in a terminal"}
	if got, want := err.Error(), "profile \"dev\": A (gopass a): cause; run `x` in a terminal"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestResolveRejectsAProviderThatSkipsAReference(t *testing.T) {
	fp := &fakeProvider{values: map[string]string{"a": "1"}}
	r := newResolver(t, nil)
	r.Secrets = &skippingProvider{fp}
	p := withSecrets(profile.Profile{Name: "dev"}, map[string]profile.SecretRef{"A": gopassRef("a"), "B": gopassRef("b")})
	if _, err := r.Resolve(context.Background(), p); err == nil {
		t.Fatal("missing value accepted")
	}
}

type skippingProvider struct{ *fakeProvider }

func (s *skippingProvider) Read(ctx context.Context, refs map[string]profile.SecretRef, opts secrets.Options) (map[string]string, error) {
	out, err := s.fakeProvider.Read(ctx, refs, opts)
	delete(out, "B")
	return out, err
}

func configServer(t *testing.T, body string, fail *bool) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *fail {
			http.Error(w, "x", http.StatusForbidden)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

// Remote is the base; literals and references override it, a reference also
// over a remote name that differs only by case (one variable on Windows).
func TestResolveOrderRemoteThenLocal(t *testing.T) {
	fail := false
	s := configServer(t, "URL=remote\nAPI_KEY=remote-key\napi_key=remote-lower\nONLY_REMOTE=r\nlocal_lit=remote-lit\n", &fail)
	fp := &fakeProvider{values: map[string]string{"work/api": secretValue}}
	r := newResolver(t, nil)
	r.Secrets = fp
	p := withSecrets(srcProfile(s.URL, map[string]string{"URL": "local", "LOCAL_LIT": "l"}), map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	got, err := r.Resolve(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"URL": "local", "API_KEY": secretValue, "ONLY_REMOTE": "r", "LOCAL_LIT": "l"}
	if runtime.GOOS != "windows" {
		want["local_lit"] = "remote-lit"
	}
	if !reflectEqual(got.Vars, want) {
		t.Fatalf("vars\n got %v\nwant %v", got.Vars, want)
	}
}

func TestResolveReadsNoSecretWhenTheRemoteFails(t *testing.T) {
	fail := true
	s := configServer(t, "", &fail)
	fp := &fakeProvider{values: map[string]string{"work/api": secretValue}}
	r := newResolver(t, nil)
	r.Secrets = fp
	p := withSecrets(srcProfile(s.URL, nil), map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	if _, err := r.Resolve(context.Background(), p); err == nil {
		t.Fatal("expected an error")
	}
	if fp.calls != 0 {
		t.Fatal("secrets read although the remote fetch failed")
	}
}

func TestOfflineCacheNeverHoldsSecretValues(t *testing.T) {
	fail := false
	s := configServer(t, "URL=remote\n", &fail)
	fp := &fakeProvider{values: map[string]string{"work/api": secretValue}}
	var warn bytes.Buffer
	r := newResolver(t, &warn)
	r.Secrets = fp
	p := withSecrets(srcProfile(s.URL, map[string]string{"L": "1"}), map[string]profile.SecretRef{"API_KEY": gopassRef("work/api")})
	if _, err := r.Resolve(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	found := 0
	_ = filepath.Walk(r.Cache.Dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		found++
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), secretValue) || strings.Contains(string(b), "API_KEY") {
			t.Errorf("cache file %s holds secret data: %s", path, b)
		}
		return nil
	})
	if found == 0 {
		t.Fatal("no cache file written (test proves nothing)")
	}
	// Served from the cache later: still no secret there, reference re-read.
	fail = true
	s.Close()
	got, err := r.Resolve(context.Background(), p)
	if err != nil || got.Vars["API_KEY"] != secretValue || fp.calls != 2 {
		t.Fatalf("offline resolve: %v %v calls=%d", got.Vars, err, fp.calls)
	}
}

func TestPromptingAndTerminalMode(t *testing.T) {
	if TerminalMode(nil) != secrets.NeverPrompt {
		t.Fatal("nil file must never prompt")
	}
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if TerminalMode(f) != secrets.NeverPrompt {
		t.Fatal("a regular file is not a terminal")
	}
	var errOut bytes.Buffer
	r := (&Resolver{}).Prompting(func(*os.File) secrets.Mode { return secrets.Interactive }, f, &errOut)
	if r.Mode != secrets.Interactive || r.Stdin != f || r.Stderr != &errOut {
		t.Fatalf("%+v", r)
	}
	r = (&Resolver{}).Prompting(TerminalMode, strings.NewReader(""), &errOut)
	if r.Mode != secrets.NeverPrompt || r.Stdin != nil {
		t.Fatalf("non-file stdin: %+v", r)
	}
}
