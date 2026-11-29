package profileops

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/resolve"
)

// SetSource with a precondition: it runs under the lock with the profile on
// disk, and a source that changed since the person chose writes nothing.
func TestSetSourcePrecondition(t *testing.T) {
	st := newStore(t)
	src := source(t, "https://config.example.com", "billing", "dev")
	// No profile yet: SourceUnchanged(nil) allows creating it.
	if _, err := SetSource(st, "dev", src, SourceOptions{Check: SourceUnchanged(nil)}); err != nil {
		t.Fatal(err)
	}
	other := source(t, "https://config.example.com", "billing", "prod")
	before := fileOf(t, st, "dev")
	// The person saw no source, but there is one now.
	if _, err := SetSource(st, "dev", other, SourceOptions{Force: true, Check: SourceUnchanged(nil)}); !errors.Is(err, ErrChanged) {
		t.Fatalf("%v", err)
	}
	// The person saw another source than the one on disk.
	seen := source(t, "https://config.example.com", "billing", "test")
	if _, err := SetSource(st, "dev", other, SourceOptions{Force: true, Check: SourceUnchanged(&seen)}); !errors.Is(err, ErrChanged) {
		t.Fatalf("%v", err)
	}
	if fileOf(t, st, "dev") != before {
		t.Fatal("written although the source changed")
	}
	// Unchanged: replaced, local values kept.
	if err := st.SetVar("dev", "LOCAL", "l"); err != nil {
		t.Fatal(err)
	}
	p, err := SetSource(st, "dev", other, SourceOptions{Force: true, Check: SourceUnchanged(&src)})
	if err != nil || *p.Source != other || p.Vars["LOCAL"] != "l" {
		t.Fatalf("%+v %v", p, err)
	}
	// KeepSame and an equal source still writes nothing, with a check.
	before = fileOf(t, st, "dev")
	if _, err := SetSource(st, "dev", other, SourceOptions{KeepSame: true, Check: SourceUnchanged(&other)}); err != nil {
		t.Fatal(err)
	}
	if fileOf(t, st, "dev") != before {
		t.Fatal("KeepSame wrote")
	}
}

// VerifyWith uses the caller's resolver: here its key lookup, never the OS
// credential store.
func TestVerifyWithUsesTheCallersKeyLookup(t *testing.T) {
	st := newStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "from-the-caller" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte("A=1\nB=2\n"))
	}))
	defer srv.Close()
	p, err := SetSource(st, "dev", source(t, srv.URL, "billing", "dev"), SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := resolve.ForStore(st, nil)
	calls := 0
	r.KeyContext = func(ctx context.Context, server, app, env string) (string, string, error) {
		calls++
		return "from-the-caller", "test", nil
	}
	n, err := VerifyWith(t.Context(), r, p)
	if err != nil || n != 2 || calls != 1 {
		t.Fatalf("n=%d calls=%d err=%v", n, calls, err)
	}
	if _, err := VerifyWith(t.Context(), r, profile.Profile{Name: "plain"}); err != nil {
		t.Fatalf("a profile without source: %v", err)
	}
}
