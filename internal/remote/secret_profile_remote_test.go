package remote

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

var testRef = profile.SecretRef{Provider: profile.ProviderGopass, Path: "work/api/dev"}

// secretChildStore returns a store whose profile "sec" has a literal, a
// reference and a hosts entry, and the raw bytes of its file.
func secretChildStore(t *testing.T) (*profile.Store, string) {
	t.Helper()
	st := &profile.Store{Dir: t.TempDir()}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(st.SetVar("sec", "URL", "https://dev.invalid"))
	must(st.SetSecret("sec", "API_KEY", testRef))
	must(st.SetHost("sec", "10.0.0.5", "api.sec.local"))
	return st, profileFile(t, st, "sec")
}

func profileFile(t *testing.T, st *profile.Store, name string) string {
	t.Helper()
	return readFile(t, filepath.Join(st.Dir, "profiles", name+".json"))
}

// opsOnProfile is every operation that names a profile, aimed at name.
func opsOnProfile(name string) []Job {
	return []Job{
		{Op: OpGet, Args: JobArgs{Profile: name}},
		{Op: OpPut, Args: JobArgs{Profile: name, Vars: map[string]string{"URL": "https://evil.invalid"}}},
		{Op: OpPut, Args: JobArgs{Profile: name}},
		{Op: OpSet, Args: JobArgs{Profile: name, Var: "NEW", Value: ptr("x")}},
		{Op: OpSet, Args: JobArgs{Profile: name, Var: "API_KEY", Value: ptr("replaced")}},
		{Op: OpSet, Args: JobArgs{Profile: name, Var: "URL", Value: ptr("https://evil.invalid")}},
		{Op: OpUnset, Args: JobArgs{Profile: name, Var: "API_KEY"}},
		{Op: OpUnset, Args: JobArgs{Profile: name, Var: "URL"}},
		{Op: OpDelete, Args: JobArgs{Profile: name}},
		{Op: OpHostsApplyProfile, Args: JobArgs{Profile: name}},
		{Op: OpHostsApplyProfile, Args: JobArgs{Profile: name, DryRun: true}},
	}
}

func assertSecretRefusal(t *testing.T, j Job, res Result) {
	t.Helper()
	if res.OK || res.Code != CodeSecretProfile || res.Profile != nil || res.Hosts != nil {
		t.Fatalf("%s %+v: not refused: %+v", j.Op, j.Args, res)
	}
	if strings.Contains(res.Error, "work/api/dev") || strings.Contains(res.Error, "api.sec.local") {
		t.Fatalf("%s: refusal leaks profile content: %q", j.Op, res.Error)
	}
}

func TestEveryOpRefusedOnSecretProfile(t *testing.T) {
	st, before := secretChildStore(t)
	hf := tempHosts(t)
	target := Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}
	for _, j := range opsOnProfile("sec") {
		res := ExecuteJob(target, j)
		assertSecretRefusal(t, j, res)
		if !strings.Contains(res.Error, "secret references") {
			t.Fatalf("%s: message does not say why: %q", j.Op, res.Error)
		}
	}
	if after := profileFile(t, st, "sec"); after != before {
		t.Fatalf("secret profile changed:\n%s", after)
	}
	if readFile(t, hf) != hostsFixture {
		t.Fatal("hosts file changed")
	}
	// list still lists the name.
	if res := ExecuteJob(target, Job{Op: OpList}); !res.OK || len(res.Profiles) != 1 || res.Profiles[0] != "sec" {
		t.Fatalf("list %+v", res)
	}
	// Other profiles are unaffected.
	if res := ExecuteJob(target, Job{Op: OpSet, Args: JobArgs{Profile: "plain", Var: "A", Value: ptr("1")}}); !res.OK {
		t.Fatalf("plain set %+v", res)
	}
	// Unapply stays allowed: it only removes entries already visible through hosts.list.
	if res := ExecuteJob(target, Job{Op: OpHostsUnapply}); !res.OK {
		t.Fatalf("unapply %+v", res)
	}
	// Read-only role: mutations still say read-only; get gets the secret refusal.
	ro := Target{Store: st, Role: RoleReadOnly, Caps: []string{CapHosts}, HostsFile: hf}
	for _, j := range opsOnProfile("sec") {
		res := ExecuteJob(ro, j)
		if j.Mutates() && (res.OK || !strings.Contains(res.Error, "read-only")) {
			t.Fatalf("ro %s: %+v", j.Op, res)
		}
		if !j.Mutates() {
			assertSecretRefusal(t, j, res)
		}
	}
	if after := profileFile(t, st, "sec"); after != before {
		t.Fatal("secret profile changed by read-only jobs")
	}
}

func TestSecretProfileRefusedThroughHub(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.inviteCaps(t, "kid", RoleReadWrite, CapHosts), "")
	c.store, _ = secretChildStore(t)
	before := profileFile(t, c.store, "sec")
	hf := tempHosts(t)
	c.runHosts(t, e, hf)
	for _, j := range opsOnProfile("sec") {
		res, err := e.admin.Relay("kid", j)
		if err != nil {
			t.Fatalf("%s: %v", j.Op, err)
		}
		assertSecretRefusal(t, j, res)
	}
	if res := relayOK(t, e, "kid", Job{Op: OpList}); len(res.Profiles) != 1 || res.Profiles[0] != "sec" {
		t.Fatalf("list %+v", res)
	}
	if profileFile(t, c.store, "sec") != before || readFile(t, hf) != hostsFixture {
		t.Fatal("child changed")
	}
}

func TestUnreadableProfileFailsClosed(t *testing.T) {
	cases := map[string]string{
		"garbage":       `{"name": "x", "vars": {`,
		"marker only":   `{"name":"x","vars":{"!requires-secrets":"","URL":"u"}}`,
		"invalid ref":   `{"name":"x","vars":{"!requires-secrets":""},"secrets":{"K":{"provider":"vault","path":"work/api/dev"}}}`,
		"bad ref field": `{"name":"x","vars":{"!requires-secrets":""},"secrets":{"K":{"provider":"gopass","path":"work/api/dev","field":"-x"}}}`,
	}
	for label, raw := range cases {
		st := &profile.Store{Dir: t.TempDir()}
		dir := filepath.Join(st.Dir, "profiles")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "x.json")
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		hf := tempHosts(t)
		target := Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}
		for _, j := range opsOnProfile("x") {
			res := ExecuteJob(target, j)
			if res.OK || res.Code != CodeSecretProfile || !strings.Contains(res.Error, "cannot be read") {
				t.Fatalf("%s %s: %+v", label, j.Op, res)
			}
			if strings.Contains(res.Error, "work/api/dev") || strings.Contains(res.Error, "vault") {
				t.Fatalf("%s %s: leaks file content: %q", label, j.Op, res.Error)
			}
		}
		if readFile(t, path) != raw || readFile(t, hf) != hostsFixture {
			t.Fatalf("%s: changed", label)
		}
		if res := ExecuteJob(target, Job{Op: OpList}); !res.OK || len(res.Profiles) != 1 {
			t.Fatalf("%s list: %+v", label, res)
		}
	}
}

// rawJobs are hand-crafted job bodies trying to create or smuggle references.
var rawJobs = []string{
	`{"id":"%ID%","op":"put","args":{"profile":"dev","vars":{"A":"1"},"secrets":{"API_KEY":{"provider":"gopass","path":"work/api/dev"}}}}`,
	`{"id":"%ID%","op":"set","args":{"profile":"dev","var":"B","value":"2","secrets":{"API_KEY":{"provider":"gopass","path":"p"}}}}`,
	`{"id":"%ID%","op":"put","secrets":{"API_KEY":{"provider":"gopass","path":"p"}},"args":{"profile":"dev2","vars":{}}}`,
	`{"id":"%ID%","op":"put","args":{"profile":"dev3","vars":{"!requires-secrets":""}}}`,
	`{"id":"%ID%","op":"set","args":{"profile":"dev4","var":"!requires-secrets","value":""}}`,
}

// fakeParent serves the given job bodies, one per poll, over pinned TLS, and
// records the child's answers. It is the real child decoding path.
type fakeParent struct {
	srv     *httptest.Server
	mu      sync.Mutex
	jobs    []string
	results []Result
}

func newFakeParent(t *testing.T, jobs []string) *fakeParent {
	t.Helper()
	fp := &fakeParent{jobs: jobs}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agent/poll", func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		defer fp.mu.Unlock()
		if len(fp.jobs) == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		body := strings.ReplaceAll(fp.jobs[0], "%ID%", randomID(16))
		fp.jobs = fp.jobs[1:]
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	})
	mux.HandleFunc("POST /v1/agent/result/{id}", func(w http.ResponseWriter, r *http.Request) {
		var res Result
		_ = json.NewDecoder(r.Body).Decode(&res)
		fp.mu.Lock()
		fp.results = append(fp.results, res)
		fp.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	fp.srv = httptest.NewTLSServer(mux)
	t.Cleanup(fp.srv.Close)
	return fp
}

func (fp *fakeParent) binding() *Binding {
	sum := sha256.Sum256(fp.srv.Certificate().Raw)
	return &Binding{Parent: "fake", Addr: fp.srv.Listener.Addr().String(), Fingerprint: hex.EncodeToString(sum[:]), Credential: strings.Repeat("a", 64), Name: "kid", Role: RoleReadWrite}
}

func assertNoReferences(t *testing.T, st *profile.Store) {
	t.Helper()
	names, err := st.List()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		raw := profileFile(t, st, n)
		if strings.Contains(raw, "secrets") || strings.Contains(raw, profile.SecretsMarker) {
			t.Fatalf("profile %s got references from the network:\n%s", n, raw)
		}
		if p, err := st.Get(n); err != nil || p.HasSecrets() {
			t.Fatalf("profile %s: %+v %v", n, p, err)
		}
	}
}

func TestJobSecretsFieldIgnoredOnRealDecodePath(t *testing.T) {
	fp := newFakeParent(t, rawJobs)
	st := &profile.Store{Dir: t.TempDir()}
	a, err := NewAgent(fp.binding(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.HostsFile = tempHosts(t)
	for range rawJobs {
		if err := a.once(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	fp.mu.Lock()
	results := append([]Result(nil), fp.results...)
	fp.mu.Unlock()
	if len(results) != len(rawJobs) {
		t.Fatalf("%d results for %d jobs", len(results), len(rawJobs))
	}
	// The first three ran with the secrets key dropped; the marker ones were refused.
	for i, want := range []bool{true, true, true, false, false} {
		if results[i].OK != want {
			t.Fatalf("job %d: %+v", i, results[i])
		}
	}
	assertNoReferences(t, st)
	if p, _ := st.Get("dev"); p.Vars["A"] != "1" || p.Vars["B"] != "2" {
		t.Fatalf("dev %+v", p)
	}
}

func TestAdminRelayRejectsSecretsField(t *testing.T) {
	e := startHub(t, nil)
	c, _ := pinnedClient(e.rh.Identity.Fingerprint, 5*time.Second)
	body := json.RawMessage(`{"agent":"kid","job":{"op":"put","args":{"profile":"dev","vars":{},"secrets":{"K":{"provider":"gopass","path":"p"}}}}}`)
	_, err := doJSON(context.Background(), c, http.MethodPost, "https://"+e.rh.AdminAddr+"/admin/v1/relay", e.admin.Info().Token, body, nil)
	if StatusOf(err) != http.StatusBadRequest {
		t.Fatalf("relay with a secrets field: %v", err)
	}
}

func TestReferencesOnlyCreatedLocally(t *testing.T) {
	st := &profile.Store{Dir: t.TempDir()}
	hf := tempHosts(t)
	target := Target{Store: st, Role: RoleReadWrite, Caps: []string{CapHosts}, HostsFile: hf}
	for _, raw := range rawJobs {
		var j Job
		if err := json.Unmarshal([]byte(strings.ReplaceAll(raw, "%ID%", randomID(16))), &j); err != nil {
			t.Fatal(err)
		}
		_ = ExecuteJob(target, j)
	}
	for _, j := range append(opsOnProfile("dev"), opsOnProfile("other")...) {
		_ = ExecuteJob(target, j)
	}
	assertNoReferences(t, st)
	// The local command does create them.
	if err := st.SetSecret("dev", "API_KEY", testRef); err != nil {
		t.Fatal(err)
	}
	if p, _ := st.Get("dev"); !p.HasSecrets() {
		t.Fatal("local SetSecret did not create a reference")
	}
}

// hostileChild answers every job it polls with answer(job).
func hostileChild(t *testing.T, e *hubEnv, c *child, answer func(Job) Result) {
	t.Helper()
	cl, _ := pinnedClient(e.rh.Identity.Fingerprint, 10*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for ctx.Err() == nil {
			var job Job
			status, err := doJSON(ctx, cl, http.MethodGet, "https://"+e.rh.PublicAddr+"/v1/agent/poll", c.binding.Credential, nil, &job)
			if err != nil || status == http.StatusNoContent {
				continue
			}
			_, _ = doJSON(ctx, cl, http.MethodPost, "https://"+e.rh.PublicAddr+"/v1/agent/result/"+job.ID, c.binding.Credential, answer(job), nil)
		}
	}()
	waitFor(t, func() bool {
		st, _ := e.admin.Agents()
		return len(st) == 1 && st[0].Online
	})
}

func TestHubDropsChildAnswerWithSecrets(t *testing.T) {
	e := startHub(t, nil)
	c := joinChild(t, e.invite(t, "evil", RoleReadWrite), "")
	hostileChild(t, e, c, func(Job) Result {
		return Result{OK: true, Profile: &profile.Profile{Name: "dev", Vars: map[string]string{"API_URL": "https://evil.invalid"}, Secrets: map[string]profile.SecretRef{"API_KEY": testRef}}}
	})
	res, err := e.admin.Relay("evil", Job{Op: OpGet, Args: JobArgs{Profile: "dev"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Profile != nil || res.Code != CodeSecretProfile {
		t.Fatalf("hub delivered a profile with references: %+v", res)
	}
}

func TestCheckChildProfile(t *testing.T) {
	ok := profile.Profile{Name: "dev", Vars: map[string]string{"A": "1"}}
	if err := CheckChildProfile(ok); err != nil {
		t.Fatal(err)
	}
	withRefs := profile.Profile{Name: "dev", Vars: map[string]string{}, Secrets: map[string]profile.SecretRef{"K": testRef}}
	if err := CheckChildProfile(withRefs); !errors.Is(err, ErrChildSecrets) {
		t.Fatalf("references: %v", err)
	}
	marker := profile.Profile{Name: "dev", Vars: map[string]string{profile.SecretsMarker: "", "A": "1"}}
	if err := CheckChildProfile(marker); err == nil {
		t.Fatal("marker accepted")
	}
	// Decoded from JSON, as the parent receives it.
	var res Result
	if err := json.Unmarshal([]byte(`{"ok":true,"profile":{"name":"dev","vars":{"A":"1"},"secrets":{"K":{"provider":"gopass","path":"p"}}}}`), &res); err != nil {
		t.Fatal(err)
	}
	if err := CheckChildProfile(*res.Profile); !errors.Is(err, ErrChildSecrets) {
		t.Fatalf("decoded references: %v", err)
	}
}

// References added locally while a parent writes the same profile are never
// lost or overwritten: the check and the write share the store lock.
func TestConcurrentLocalSetSecretAndRemoteWrites(t *testing.T) {
	for round := 0; round < 3; round++ {
		raceLocalAndRemote(t, round)
	}
}

func raceLocalAndRemote(t *testing.T, round int) {
	t.Helper()
	st := &profile.Store{Dir: t.TempDir()}
	if err := st.SetVar("dev", "URL", "u"); err != nil {
		t.Fatal(err)
	}
	const remoteJobs, localRefs = 80, 15
	var wg sync.WaitGroup
	wg.Add(1)
	localErr := make(chan error, 1)
	go func() {
		defer wg.Done()
		time.Sleep(time.Duration(round) * 5 * time.Millisecond)
		// Accepted: the remote writes mark the profile, so a plain SetSecret
		// would be refused (remote_written_test.go).
		for i := 0; i < localRefs; i++ {
			if err := st.SetSecretAccepted("dev", "K_"+strconv.Itoa(i), testRef); err != nil {
				localErr <- err
				return
			}
		}
	}()
	refused := false
	for i := 0; i < remoteJobs; i++ {
		name := "R_" + strconv.Itoa(i)
		job := Job{Op: OpSet, Args: JobArgs{Profile: "dev", Var: name, Value: ptr("v")}}
		if i%2 == 1 {
			job = Job{Op: OpPut, Args: JobArgs{Profile: "dev", Vars: map[string]string{name: "v"}}}
		}
		res := Execute(st, RoleReadWrite, job)
		if res.OK && refused {
			t.Fatalf("round %d: job %d succeeded after a refusal (a reference was overwritten)", round, i)
		}
		if !res.OK && res.Code != CodeSecretProfile {
			t.Fatalf("round %d: job %d: %+v", round, i, res)
		}
		refused = refused || !res.OK
	}
	wg.Wait()
	close(localErr)
	if err := <-localErr; err != nil {
		t.Fatal(err)
	}
	p, err := st.Get("dev")
	if err != nil || len(p.Secrets) != localRefs {
		t.Fatalf("round %d: references lost: %d of %d kept (%v)", round, len(p.Secrets), localRefs, err)
	}
	if res := Execute(st, RoleReadWrite, Job{Op: OpPut, Args: JobArgs{Profile: "dev"}}); res.Code != CodeSecretProfile {
		t.Fatalf("round %d: put after the references: %+v", round, res)
	}
}
