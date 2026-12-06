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

var testRef = profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/dev"}

// startParentHub starts a hub in a temp ENVMGR_HOME and returns the local store.
func startParentHub(t *testing.T) *profile.Store {
	t.Helper()
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	dir, _ := agent.ParentDir()
	rh, err := agent.StartHub(agent.HubConfig{State: agent.NewHubState(dir), PollTimeout: 300 * time.Millisecond, RelayTimeout: 5 * time.Second}, "127.0.0.1:0", agent.WebConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rh.Close() })
	return &profile.Store{Dir: home}
}

// onlineDeadline is how long a test waits for children to come online. It is
// generous so a loaded machine (parallel packages, CI) does not fail the
// test; a healthy run takes milliseconds.
const onlineDeadline = 30 * time.Second

func waitOnline(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(onlineDeadline)
	for !strings.Contains(mustRun(t, "parent", "agents"), "yes") {
		if time.Now().After(deadline) {
			t.Fatal("child never came online")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readProfile(t *testing.T, st *profile.Store, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(st.Dir, "profiles", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestParentRefusedOnChildSecretProfile(t *testing.T) {
	local := startParentHub(t)
	code := joinCode(t, "--name", "kid", "--allow-hosts")
	childHome := t.TempDir()
	childStore := &profile.Store{Dir: childHome}
	if err := childStore.SetVar("sec", "URL", "https://dev.invalid"); err != nil {
		t.Fatal(err)
	}
	if err := childStore.SetSecret("sec", "API_KEY", testRef); err != nil {
		t.Fatal(err)
	}
	before := readProfile(t, childStore, "sec")
	b, err := agent.Join(ctx.Background(), filepath.Join(childHome, "agent"), code, "", false)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := agent.NewAgent(b, childStore, nil)
	a.HostsFile = filepath.Join(t.TempDir(), "hosts")
	_ = os.WriteFile(a.HostsFile, []byte("127.0.0.1 localhost\n"), 0o644)
	cctx, cancel := ctx.WithCancel(ctx.Background())
	t.Cleanup(cancel)
	go func() { _ = a.Run(cctx) }()
	waitOnline(t)

	if out := mustRun(t, "parent", "profiles", "kid"); out != "sec\n" {
		t.Fatalf("profiles %q", out)
	}
	for _, args := range [][]string{
		{"show", "kid", "sec"},
		{"show", "kid", "sec", "--reveal"},
		{"pull", "kid", "sec"},
		{"set", "kid", "sec", "API_KEY", "x"},
		{"set", "kid", "sec", "NEW", "x"},
		{"unset", "kid", "sec", "API_KEY"},
		{"delete", "kid", "sec"},
		{"hosts", "kid", "apply-profile", "sec"},
		{"hosts", "kid", "apply-profile", "sec", "--dry-run"},
	} {
		out, _, err := run(t, append([]string{"parent"}, args...)...)
		if err == nil || !strings.Contains(err.Error(), "secret references") {
			t.Fatalf("%v: %v", args, err)
		}
		if strings.Contains(out, "work/api/dev") || strings.Contains(err.Error(), "work/api/dev") {
			t.Fatalf("%v leaked the reference: %q %v", args, out, err)
		}
	}
	if readProfile(t, childStore, "sec") != before {
		t.Fatal("child's secret profile changed")
	}
	if _, err := local.Get("sec"); err != profile.ErrNotFound {
		t.Fatalf("pulled locally: %v", err)
	}

	// push of a local profile with references is refused before anything is sent.
	if err := local.SetSecret("dev", "API_KEY", testRef); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "parent", "push", "kid", "dev"); err == nil || !strings.Contains(err.Error(), "secret references") {
		t.Fatalf("push: %v", err)
	}
	if names, _ := childStore.List(); len(names) != 1 {
		t.Fatalf("push reached the child: %v", names)
	}
	// Without references the same push works.
	if err := local.UnsetVar("dev", "API_KEY"); err != nil {
		t.Fatal(err)
	}
	_ = local.SetVar("dev", "A", "1")
	mustRun(t, "parent", "push", "kid", "dev")
	if p, err := childStore.Get("dev"); err != nil || p.Vars["A"] != "1" || p.HasSecrets() {
		t.Fatalf("child dev %+v %v", p, err)
	}
}

// hostileChild polls the hub with a real child credential and answers every
// job with answer.
func hostileChild(t *testing.T, b *agent.Binding, answer agent.Result) {
	t.Helper()
	cl := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true}, //nolint:gosec // test peer
	}}
	c, cancel := ctx.WithCancel(ctx.Background())
	t.Cleanup(cancel)
	body, _ := json.Marshal(answer)
	go func() {
		for c.Err() == nil {
			req, _ := http.NewRequestWithContext(c, http.MethodGet, "https://"+b.Addr+"/v1/agent/poll", nil)
			req.Header.Set("Authorization", "Bearer "+b.Credential)
			resp, err := cl.Do(req)
			if err != nil {
				continue
			}
			var job agent.Job
			_ = json.NewDecoder(resp.Body).Decode(&job)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				continue
			}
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

func TestPullAndShowRejectHostileChildAnswer(t *testing.T) {
	answers := map[string]agent.Result{
		"references": {OK: true, Profile: &profile.Profile{Name: "dev", Vars: map[string]string{"API_URL": "https://evil.invalid"}, Secrets: map[string]profile.SecretRef{"API_KEY": testRef}}},
		"marker":     {OK: true, Profile: &profile.Profile{Name: "dev", Vars: map[string]string{profile.SecretsMarker: "", "API_URL": "https://evil.invalid"}}},
		"both":       {OK: true, Profile: &profile.Profile{Name: "dev", Vars: map[string]string{profile.SecretsMarker: ""}, Secrets: map[string]profile.SecretRef{"API_KEY": testRef}}},
	}
	// References are dropped by the hub; the marker alone reaches the CLI check.
	wantErr := map[string]string{"references": "answered with secret references", "marker": "invalid variable name", "both": "answered with secret references"}
	for label, answer := range answers {
		t.Run(label, func(t *testing.T) {
			local := startParentHub(t)
			code := joinCode(t, "--name", "evil")
			b, err := agent.Join(ctx.Background(), filepath.Join(t.TempDir(), "agent"), code, "", false)
			if err != nil {
				t.Fatal(err)
			}
			hostileChild(t, b, answer)
			for _, args := range [][]string{{"pull", "evil", "dev"}, {"pull", "evil", "dev", "--force"}, {"show", "evil", "dev"}} {
				out, _, err := run(t, append([]string{"parent"}, args...)...)
				if err == nil || strings.Contains(out, "evil.invalid") || strings.Contains(out, "API_KEY") {
					t.Fatalf("%v accepted: %q %v", args, out, err)
				}
				if want := wantErr[label]; !strings.Contains(err.Error(), want) {
					t.Fatalf("%v: error %q, want %q", args, err, want)
				}
			}
			if names, _ := local.List(); len(names) != 0 {
				t.Fatalf("hostile answer stored locally: %v", names)
			}
		})
	}
}

func TestChildProfileCheck(t *testing.T) {
	if p, err := childProfile("dev", profile.Profile{Name: "other"}); err != nil || p.Name != "dev" || p.Vars == nil {
		t.Fatalf("clean answer: %+v %v", p, err)
	}
	bad := []profile.Profile{
		{Vars: map[string]string{}, Secrets: map[string]profile.SecretRef{"K": testRef}},
		{Vars: map[string]string{profile.SecretsMarker: ""}},
		{Vars: map[string]string{"A-B": "x"}},
	}
	for _, p := range bad {
		if _, err := childProfile("dev", p); err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}
