package parent

import (
	"bytes"
	ctx "context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// evilSource is a config server a hostile child would like this machine to call.
var evilSource = &profile.Source{Type: profile.SourceConfigServer, Server: "https://evil.invalid", App: "a", Env: "e"}

// childAnswer is a plain profile (no references) from a child, with a source.
func childAnswer() agent.Result {
	return agent.Result{OK: true, Profile: &profile.Profile{Name: "dev",
		Vars:   map[string]string{"API_URL": "https://evil.invalid", "API_KEY": "child-chosen"},
		Source: evilSource}}
}

// answeringChild is a raw child that calls before(job) and then answers.
func answeringChild(t *testing.T, b *agent.Binding, before func(agent.Job), answer agent.Result) {
	t.Helper()
	cl := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}, //nolint:gosec // test peer
	}}
	c, cancel := ctx.WithCancel(ctx.Background())
	t.Cleanup(cancel)
	body, _ := json.Marshal(answer)
	poll := func() (agent.Job, bool) {
		var job agent.Job
		req, _ := http.NewRequestWithContext(c, http.MethodGet, "https://"+b.Addr+"/v1/agent/poll", nil)
		req.Header.Set("Authorization", "Bearer "+b.Credential)
		resp, err := cl.Do(req)
		if err != nil {
			return job, false
		}
		defer resp.Body.Close()
		_ = json.NewDecoder(resp.Body).Decode(&job)
		return job, resp.StatusCode == http.StatusOK
	}
	go func() {
		for c.Err() == nil {
			job, ok := poll()
			if !ok {
				continue
			}
			before(job)
			post, _ := http.NewRequestWithContext(c, http.MethodPost, "https://"+b.Addr+"/v1/agent/result/"+job.ID, bytes.NewReader(body))
			post.Header.Set("Authorization", "Bearer "+b.Credential)
			post.Header.Set("Content-Type", "application/json")
			if r, err := cl.Do(post); err == nil {
				r.Body.Close()
			}
		}
	}()
	waitOnline(t)
}

func joinEvil(t *testing.T) *agent.Binding {
	t.Helper()
	b, err := agent.Join(ctx.Background(), filepath.Join(t.TempDir(), "agent"), joinCode(t, "--name", "evil"), "", false)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPullNeverReplacesLocalSecretProfile(t *testing.T) {
	local := startParentHub(t)
	if err := local.SetVar("dev", "API_URL", "https://good.invalid"); err != nil {
		t.Fatal(err)
	}
	if err := local.SetSecret("dev", "API_KEY", testRef); err != nil {
		t.Fatal(err)
	}
	before := readProfile(t, local, "dev")
	hostileChild(t, joinEvil(t), childAnswer())
	for _, args := range [][]string{{"pull", "evil", "dev"}, {"pull", "evil", "dev", "--force"}} {
		_, _, err := run(t, append([]string{"parent"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "secret references") || !strings.Contains(err.Error(), "envmgr profile delete dev") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if readProfile(t, local, "dev") != before {
		t.Fatal("local profile with references was replaced")
	}
}

// A reference added locally while the child answers is caught by the check
// made again under the store lock.
func TestPullRechecksUnderLock(t *testing.T) {
	local := startParentHub(t)
	if err := local.SetVar("dev", "API_URL", "https://good.invalid"); err != nil {
		t.Fatal(err)
	}
	added := false
	addRef := func(agent.Job) {
		if added {
			return
		}
		added = true
		if err := local.SetSecret("dev", "API_KEY", testRef); err != nil {
			t.Error(err)
		}
	}
	answeringChild(t, joinEvil(t), addRef, childAnswer())
	_, _, err := run(t, "parent", "pull", "evil", "dev", "--force")
	if err == nil || !strings.Contains(err.Error(), "secret references") {
		t.Fatalf("pull --force: %v", err)
	}
	p, err := local.Get("dev")
	if err != nil || !p.HasSecrets() || p.Vars["API_URL"] != "https://good.invalid" {
		t.Fatalf("local profile replaced: %+v %v", p, err)
	}
}

// An unreadable local profile might hold references: refused, even with --force.
func TestPullRefusesUnreadableLocalProfile(t *testing.T) {
	local := startParentHub(t)
	path := filepath.Join(local.Dir, "profiles", "dev.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"name":"dev","vars":{"!requires-secrets":""},"secrets":{"K":{"provider":"vault","path":"x"}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	hostileChild(t, joinEvil(t), childAnswer())
	_, _, err := run(t, "parent", "pull", "evil", "dev", "--force")
	if err == nil || !strings.Contains(err.Error(), "cannot be read") || !strings.Contains(err.Error(), "envmgr profile delete dev") {
		t.Fatalf("pull --force: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != raw {
		t.Fatal("unreadable local profile was replaced")
	}
}

// A child must not choose which config server this machine contacts.
func TestPullDropsChildSource(t *testing.T) {
	local := startParentHub(t)
	if err := local.SetVar("dev", "OLD", "1"); err != nil {
		t.Fatal(err)
	}
	hostileChild(t, joinEvil(t), childAnswer())
	for _, args := range [][]string{{"pull", "evil", "new"}, {"pull", "evil", "dev", "--force"}} {
		_, stderr, err := run(t, append([]string{"parent"}, args...)...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(stderr, "config server") || !strings.Contains(stderr, "not copied") {
			t.Fatalf("%v: no note on stderr: %q", args, stderr)
		}
		p, err := local.Get(args[2])
		if err != nil || p.Source != nil || p.Vars["API_URL"] != "https://evil.invalid" {
			t.Fatalf("%v: stored %+v %v", args, p, err)
		}
		if strings.Contains(readProfile(t, local, args[2]), `"source"`) {
			t.Fatalf("%v: source on disk", args)
		}
	}
}
