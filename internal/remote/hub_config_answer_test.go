package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Phase G end to end on the hub (test group 7): a config.* answer from a
// fake child goes through Hub.result (checkConfigAnswer), the events
// (emitResultLocked), the mirror drop and the upload credit, and reaches the
// relay with the hub's fixed texts only.

const cfgCanary = "CHILD-CANARY-config-text"

func hubAttachJob() Job {
	return Job{Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: testConfigTarget()}}
}

func hubDetachJob() Job { return Job{Op: OpConfigDetach, Args: JobArgs{Profile: "dev"}} }

// newConfigHub is a hub with kid enrolled rw and the config mirror set.
func newConfigHub(t *testing.T) *dfHub {
	t.Helper()
	d := newDotfilesHub(t, dfOpts{})
	if err := d.st.SetLocalCap(d.rec, CapConfig, true); err != nil {
		t.Fatal(err)
	}
	return d
}

// configRoundTrip relays job to kid, hands it over and posts body as the
// answer.
func (d *dfHub) configRoundTrip(t *testing.T, job Job, body any) dfRelayed {
	t.Helper()
	ch := d.relay(context.Background(), job)
	pj := d.take(t)
	if code := d.answer(pj.job.ID, body); code != http.StatusNoContent {
		t.Fatalf("answer to %s: HTTP %d", job.Op, code)
	}
	return got(t, ch)
}

func TestConfigAnswersThroughHub(t *testing.T) {
	d := newConfigHub(t)
	d.connect()
	parentStored := Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: "stored", NeedsAccept: true}, Error: cfgCanary}
	r := d.configRoundTrip(t, hubAttachJob(), parentStored)
	if r.err != nil || !r.res.OK || r.res.Config == nil || *r.res.Config != (ConfigResult{Changed: true, SetBy: "parent", KeyState: "stored", NeedsAccept: true}) || r.res.Error != "" {
		t.Fatalf("attach: %+v %v", r.res, r.err)
	}
	local := Result{OK: true, Config: &ConfigResult{SetBy: ConfigSetByLocal, KeyState: "missing"}}
	r = d.configRoundTrip(t, hubAttachJob(), local)
	if r.err != nil || !r.res.OK || r.res.Config.SetBy != "local" || r.res.Config.Changed {
		t.Fatalf("attach equal local: %+v %v", r.res, r.err)
	}
	r = d.configRoundTrip(t, hubDetachJob(), Result{OK: true, Config: &ConfigResult{Changed: true}})
	if r.err != nil || !r.res.OK || r.res.Config == nil || !r.res.Config.Changed {
		t.Fatalf("detach: %+v %v", r.res, r.err)
	}

	// not_granted drops the mirror: TestConfigNotGrantedDropsMirror.
	for _, code := range []string{CodeReadOnly, CodeSecretProfile, CodeSourceLocal, CodeInvalidRequest, CodeConfigFailed} {
		for _, job := range []Job{hubAttachJob(), hubDetachJob()} {
			r := d.configRoundTrip(t, job, Result{Code: code, Error: cfgCanary, Config: &ConfigResult{Changed: true}})
			if r.err != nil || r.res.OK || r.res.Code != code || r.res.Error != ConfigErrorText(code) || r.res.Config != nil {
				t.Fatalf("%s %s: %+v %v", job.Op, code, r.res, r.err)
			}
		}
	}
	// An older child: unknown operation, normalized by cleanChildResult.
	r = d.configRoundTrip(t, hubAttachJob(), Result{Error: `unknown operation "config.attach"`})
	if r.res.Code != CodeUnknownOperation || r.res.Error != ConfigErrorText(CodeUnknownOperation) {
		t.Fatalf("older child: %+v", r.res)
	}
	r = d.configRoundTrip(t, hubDetachJob(), Result{NotFound: true, Error: cfgCanary})
	if !r.res.NotFound || r.res.Error != "profile not found" || r.res.OK {
		t.Fatalf("detach not found: %+v", r.res)
	}
	d.noChildText(t, cfgCanary)
}

// Every hostile answer becomes invalid_answer with the fixed text, and the
// hub logs it with kind config and field names only.
func TestConfigHostileAnswersThroughHub(t *testing.T) {
	d := newConfigHub(t)
	d.connect()
	cases := []struct {
		what   string
		job    Job
		answer Result
	}{
		{"OK without config", hubAttachJob(), Result{OK: true}},
		{"attach keyState env", hubAttachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: "parent", KeyState: "env"}}},
		{"attach keyState unknown", hubAttachJob(), Result{OK: true, Config: &ConfigResult{SetBy: "parent", KeyState: "unknown"}}},
		{"attach keyState empty", hubAttachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: "parent"}}},
		{"attach setBy empty", hubAttachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, KeyState: "stored"}}},
		{"attach setBy other", hubAttachJob(), Result{OK: true, Config: &ConfigResult{SetBy: "hub", KeyState: "stored"}}},
		{"attach local changed", hubAttachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: "local", KeyState: "stored"}}},
		{"attach local needsAccept", hubAttachJob(), Result{OK: true, Config: &ConfigResult{NeedsAccept: true, SetBy: "local", KeyState: "stored"}}},
		{"detach keyState", hubDetachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, KeyState: "stored"}}},
		{"detach setBy", hubDetachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: "parent"}}},
		{"detach needsAccept", hubDetachJob(), Result{OK: true, Config: &ConfigResult{NeedsAccept: true}}},
		{"attach not found", hubAttachJob(), Result{NotFound: true}},
		{"refusal without a code", hubAttachJob(), Result{Error: cfgCanary}},
		{"refusal with a dotfiles code", hubDetachJob(), Result{Code: CodeLocked, Error: cfgCanary}},
		{"child-made invalid_answer", hubAttachJob(), Result{Code: CodeInvalidAnswer, Error: cfgCanary}},
	}
	for _, tc := range cases {
		r := d.configRoundTrip(t, tc.job, tc.answer)
		if r.err != nil || r.res.OK || r.res.Code != CodeInvalidAnswer || r.res.Error != ConfigErrorText(CodeInvalidAnswer) || r.res.Config != nil {
			t.Fatalf("%s: %+v %v", tc.what, r.res, r.err)
		}
	}
	logs := d.logs.String()
	if !strings.Contains(logs, "answered with an invalid config answer") {
		t.Fatalf("invalid answers not logged with kind config:\n%s", logs)
	}
	if strings.Contains(logs, "invalid dotfiles answer") {
		t.Fatalf("a config answer was logged as dotfiles:\n%s", logs)
	}
	d.noChildText(t, cfgCanary)
}

// A config block on the answer to any other job is dropped.
func TestConfigBlockDroppedOnOtherAnswers(t *testing.T) {
	d := newConfigHub(t)
	d.connect()
	r := d.configRoundTrip(t, Job{Op: OpList}, Result{OK: true, Profiles: []string{"dev"}, Config: &ConfigResult{Changed: true, SetBy: "parent", KeyState: "stored"}})
	if r.err != nil || !r.res.OK || r.res.Config != nil {
		t.Fatalf("list: %+v %v", r.res, r.err)
	}
}

// emitResultLocked: profile.changed with op only when the child changed the
// profile; operation.failed with the hub's text for a refusal ("profile not
// found" for a detach answered NotFound), never the child's.
func TestConfigEvents(t *testing.T) {
	d := newConfigHub(t)
	d.connect()
	d.configRoundTrip(t, hubAttachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: "parent", KeyState: "missing", NeedsAccept: true}})
	d.configRoundTrip(t, hubDetachJob(), Result{OK: true, Config: &ConfigResult{Changed: true}})
	changed := d.n.of("profile.changed", "kid")
	if len(changed) != 2 {
		t.Fatalf("profile.changed: %+v", changed)
	}
	for i, op := range []string{OpConfigAttach, OpConfigDetach} {
		f := changed[i].fields
		if len(f) != 3 || f["machine"] != "kid" || f["profile"] != "dev" || f["op"] != op {
			t.Fatalf("profile.changed %d fields %v", i, f)
		}
	}
	// Unchanged answers fire nothing.
	d.configRoundTrip(t, hubAttachJob(), Result{OK: true, Config: &ConfigResult{SetBy: "parent", KeyState: "stored"}})
	d.configRoundTrip(t, hubAttachJob(), Result{OK: true, Config: &ConfigResult{SetBy: "local", KeyState: "stored"}})
	d.configRoundTrip(t, hubDetachJob(), Result{OK: true, Config: &ConfigResult{}})
	if n := len(d.n.of("profile.changed", "kid")); n != 2 {
		t.Fatalf("unchanged answers fired profile.changed: %d", n)
	}
	if n := len(d.n.of("operation.failed", "kid")); n != 0 {
		t.Fatalf("OK answers fired operation.failed: %d", n)
	}

	d.configRoundTrip(t, hubAttachJob(), Result{Code: CodeSourceLocal, Error: cfgCanary})
	d.configRoundTrip(t, hubDetachJob(), Result{NotFound: true, Error: cfgCanary})
	d.configRoundTrip(t, hubAttachJob(), Result{Error: cfgCanary}) // invalid
	failed := d.n.of("operation.failed", "kid")
	want := []string{ConfigErrorText(CodeSourceLocal), "profile not found", ConfigErrorText(CodeInvalidAnswer)}
	if len(failed) != len(want) {
		t.Fatalf("operation.failed: %+v", failed)
	}
	for i, w := range want {
		if failed[i].fields["error"] != w {
			t.Fatalf("operation.failed %d error %q, want %q", i, failed[i].fields["error"], w)
		}
	}
	for _, ev := range d.n.all() {
		for k, v := range ev.fields {
			switch k {
			case "server", "app", "env", "url":
				t.Fatalf("event %s carries %s", ev.event, k)
			}
			if strings.Contains(v, "config.example.com") || strings.Contains(v, "billing-service") {
				t.Fatalf("event %s carries the target: %v", ev.event, ev.fields)
			}
		}
	}
	d.noChildText(t, cfgCanary)
}

// A validated not_granted answer drops the config mirror: the next attach is
// refused at the hub without a relay. The other mirrors stay.
func TestConfigNotGrantedDropsMirror(t *testing.T) {
	d := newConfigHub(t)
	rec, err := d.st.Agent("kid")
	if err != nil {
		t.Fatal(err)
	}
	if err := d.st.SetLocalCap(rec, CapDotfiles, true); err != nil {
		t.Fatal(err)
	}
	d.connect()
	r := d.configRoundTrip(t, hubAttachJob(), Result{Code: CodeNotGranted, Error: cfgCanary})
	if r.err != nil || r.res.Code != CodeNotGranted || r.res.Error != ErrAgentNoConfig.Error() {
		t.Fatalf("relay: %+v %v", r.res, r.err)
	}
	if caps := d.agentCaps(t); HasCap(caps, CapConfig) || !HasCap(caps, CapDotfiles) || !HasCap(caps, CapInventory) {
		t.Fatalf("caps after not_granted: %v", caps)
	}
	for _, job := range []Job{hubAttachJob(), hubDetachJob()} {
		if _, err := d.h.Relay(context.Background(), "kid", job); !errors.Is(err, ErrAgentNoConfig) {
			t.Fatalf("%s after the drop: %v", job.Op, err)
		}
	}
	if d.pendingJobs() != 0 {
		t.Fatal("a refused config job was queued")
	}
	d.noChildText(t, cfgCanary)
}

// A config job for a machine without the mirror is refused before it is
// queued; a read-only binding refuses both ops; an invalid attach is never
// relayed.
func TestConfigRelayRefusedBeforeQueueing(t *testing.T) {
	d := newDotfilesHub(t, dfOpts{})
	d.connect()
	for _, job := range []Job{hubAttachJob(), hubDetachJob()} {
		if _, err := d.h.Relay(context.Background(), "kid", job); !errors.Is(err, ErrAgentNoConfig) {
			t.Fatalf("%s without the mirror: %v", job.Op, err)
		}
	}
	ro := newDotfilesHub(t, dfOpts{role: RoleReadOnly})
	if err := ro.st.SetLocalCap(ro.rec, CapConfig, true); err != nil {
		t.Fatal(err)
	}
	ro.connect()
	for _, job := range []Job{hubAttachJob(), hubDetachJob()} {
		if _, err := ro.h.Relay(context.Background(), "kid", job); !errors.Is(err, ErrAgentReadOnly) {
			t.Fatalf("%s read-only: %v", job.Op, err)
		}
	}
	cd := newConfigHub(t)
	cd.connect()
	bad := hubAttachJob()
	bad.Args.Config.Server = "https://a.test;id"
	if _, err := cd.h.Relay(context.Background(), "kid", bad); err == nil {
		t.Fatal("an invalid attach was relayed")
	}
	if d.pendingJobs() != 0 || ro.pendingJobs() != 0 || cd.pendingJobs() != 0 {
		t.Fatal("a refused config job was queued")
	}
}

// An OK answer with changed false credits no inventory upload; one with
// changed true does; a refusal does not.
func TestConfigUploadCreditFollowsChanged(t *testing.T) {
	d := newConfigHub(t)
	d.connect()
	for _, c := range []struct {
		name   string
		job    Job
		answer Result
		credit bool
	}{
		{"attach changed", hubAttachJob(), Result{OK: true, Config: &ConfigResult{Changed: true, SetBy: "parent", KeyState: "missing", NeedsAccept: true}}, true},
		{"detach changed", hubDetachJob(), Result{OK: true, Config: &ConfigResult{Changed: true}}, true},
		{"attach equal parent", hubAttachJob(), Result{OK: true, Config: &ConfigResult{SetBy: "parent", KeyState: "stored"}}, false},
		{"attach equal local", hubAttachJob(), Result{OK: true, Config: &ConfigResult{SetBy: "local", KeyState: "stored"}}, false},
		{"detach nothing", hubDetachJob(), Result{OK: true, Config: &ConfigResult{}}, false},
		{"refused", hubAttachJob(), Result{Code: CodeSourceLocal}, false},
		{"invalid", hubAttachJob(), Result{OK: true}, false},
	} {
		d.drainUploads(t)
		if r := d.configRoundTrip(t, c.job, c.answer); r.err != nil {
			t.Fatalf("%s: %v", c.name, r.err)
		}
		if got := d.uploadAllowed(); got != c.credit {
			t.Fatalf("%s: an upload credit %v, want %v", c.name, got, c.credit)
		}
	}
}

// The loopback admin relay takes no config op.
func TestAdminRelayRefusesConfig(t *testing.T) {
	d := newConfigHub(t)
	d.connect()
	h := d.h.AdminHandler("admin-token")
	for _, job := range []Job{hubAttachJob(), hubDetachJob()} {
		b, _ := json.Marshal(relayRequest{Agent: "kid", Job: job})
		req := httptest.NewRequest(http.MethodPost, "/admin/v1/relay", bytes.NewReader(b))
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Authorization", "Bearer admin-token")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "config-server sources are only available from the panel") {
			t.Fatalf("%s: %d %s", job.Op, w.Code, w.Body)
		}
	}
	if d.pendingJobs() != 0 {
		t.Fatal("the admin relay queued a config job")
	}
}
