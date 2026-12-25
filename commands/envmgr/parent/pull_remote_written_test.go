package parent

import (
	ctx "context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/profile"
	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// A profile pulled from a (possibly hostile) child holds values that child
// chose: a reference added to it later is refused by the store.
func TestPulledProfileRefusesLocalReference(t *testing.T) {
	local := startParentHub(t)
	hostileChild(t, joinEvil(t), childAnswer())
	_, stderr, err := run(t, "parent", "pull", "evil", "dev")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr, "--accept-parent-values") {
		t.Fatalf("no note about the mark: %q", stderr)
	}
	before := readProfile(t, local, "dev")
	if !strings.Contains(before, `"remoteWritten": true`) {
		t.Fatalf("pulled profile not marked:\n%s", before)
	}
	if err := local.SetSecret("dev", "API_KEY", testRef); !errors.Is(err, profile.ErrRemoteWritten) {
		t.Fatalf("a reference was added to a profile pulled from a child: %v", err)
	}
	if readProfile(t, local, "dev") != before {
		t.Fatal("pulled profile changed by a refused SetSecret")
	}
}

// pull --force over an unmarked local profile marks it; a child answering
// "remoteWritten": false cannot prevent that.
func TestPullForceMarksAndIgnoresChildMark(t *testing.T) {
	local := startParentHub(t)
	if err := local.SetVar("dev", "OLD", "1"); err != nil {
		t.Fatal(err)
	}
	answer := childAnswer()
	answer.Profile.Source = nil
	answer.Profile.RemoteWritten = false
	hostileChild(t, joinEvil(t), answer)
	mustRun(t, "parent", "pull", "evil", "dev", "--force")
	p, err := local.Get("dev")
	if err != nil || !p.RemoteWritten || p.Vars["API_URL"] != "https://evil.invalid" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestChildProfileIgnoresAnsweredMark(t *testing.T) {
	p, err := childProfile("dev", profile.Profile{Vars: map[string]string{"A": "1"}, RemoteWritten: true})
	if err != nil || p.RemoteWritten {
		t.Fatalf("%+v %v", p, err)
	}
}

// Phase G: childProfile resets sourceFromParent, and a pull of a child
// answer carrying it (with a source) saves a valid profile with neither.
func TestPullIgnoresAnsweredSourceFromParent(t *testing.T) {
	src := &profile.Source{Type: profile.SourceConfigServer, Server: "https://cfg.example.com", App: "a", Env: "b"}
	p, err := childProfile("dev", profile.Profile{Vars: map[string]string{"A": "1"}, Source: src, SourceFromParent: true})
	if err != nil || p.SourceFromParent || p.Source == nil {
		t.Fatalf("%+v %v", p, err)
	}
	local := startParentHub(t)
	answer := childAnswer()
	answer.Profile.SourceFromParent = true
	hostileChild(t, joinEvil(t), answer)
	mustRun(t, "parent", "pull", "evil", "dev")
	got, err := local.Get("dev")
	if err != nil || got.Source != nil || got.SourceFromParent || !got.RemoteWritten {
		t.Fatalf("pulled %+v %v", got, err)
	}
	if raw := readProfile(t, local, "dev"); strings.Contains(raw, "sourceFromParent") || strings.Contains(raw, `"source"`) {
		t.Fatalf("on disk: %s", raw)
	}
}

// End to end with a real child: what the parent pushes is marked on the
// child, and show and pull of that marked profile still work.
func TestPushedProfileMarkedOnChildAndStillReadable(t *testing.T) {
	local := startParentHub(t)
	code := joinCode(t, "--name", "kid")
	childHome := t.TempDir()
	childStore := &profile.Store{Dir: childHome}
	b, err := agent.Join(ctx.Background(), filepath.Join(childHome, "agent"), code, "", false)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := agent.NewAgent(b, childStore, nil)
	cctx, cancel := ctx.WithCancel(ctx.Background())
	t.Cleanup(cancel)
	go func() { _ = a.Run(cctx) }()
	waitOnline(t)

	if err := local.SetVar("dev", "HTTPS_PROXY", "http://parent.invalid:3128"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "parent", "push", "kid", "dev")
	mustRun(t, "parent", "set", "kid", "made", "API_URL", "https://parent.invalid")
	for _, name := range []string{"dev", "made"} {
		if err := childStore.SetSecret(name, "API_KEY", testRef); !errors.Is(err, profile.ErrRemoteWritten) {
			t.Fatalf("child %s: %v", name, err)
		}
	}
	if out := mustRun(t, "parent", "show", "kid", "dev", "--reveal"); out != "HTTPS_PROXY=http://parent.invalid:3128\n" {
		t.Fatalf("show %q", out)
	}
	if err := local.Delete("dev"); err != nil {
		t.Fatal(err)
	}
	mustRun(t, "parent", "pull", "kid", "dev")
	if p, err := local.Get("dev"); err != nil || !p.RemoteWritten {
		t.Fatalf("pulled %+v %v", p, err)
	}
	// A pushed profile that the parent's store got from elsewhere is marked
	// on the child too (put always marks); the parent's own copy keeps its mark.
	if p, err := childStore.Get("dev"); err != nil || !p.RemoteWritten {
		t.Fatalf("child dev %+v %v", p, err)
	}
}
