package web

import (
	"net/http"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// TestConfigChildRefusal pins the status contract of section 4.10: the code,
// the status and the hub's fixed text for every config.* refusal.
func TestConfigChildRefusal(t *testing.T) {
	cases := []struct {
		name   string
		res    remote.Result
		code   string
		status int
		text   string
	}{
		{"not granted", remote.Result{Code: remote.CodeNotGranted}, "not_granted", http.StatusForbidden,
			"config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)"},
		{"read only", remote.Result{Code: remote.CodeReadOnly}, "read_only", http.StatusForbidden,
			"agent was enrolled read-only; mutations are refused"},
		{"secret profile", remote.Result{Code: remote.CodeSecretProfile}, "secret_profile", http.StatusConflict,
			"profile has secret references; the panel cannot change it (manage it on the machine)"},
		{"source local", remote.Result{Code: remote.CodeSourceLocal}, "source_local", http.StatusConflict,
			"this profile's config-server source was set on the machine; the parent cannot replace it"},
		{"unknown operation", remote.Result{Code: remote.CodeUnknownOperation}, "unknown_operation", http.StatusConflict,
			"this machine runs an older envmgr; update envmgr on this machine"},
		{"invalid request", remote.Result{Code: remote.CodeInvalidRequest}, "invalid_request", http.StatusConflict,
			"the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules"},
		{"config failed", remote.Result{Code: remote.CodeConfigFailed}, "config_failed", http.StatusBadGateway,
			"the machine could not change the profile; see the agent log there"},
		{"not found", remote.Result{NotFound: true, Error: "child text"}, "not_found", http.StatusNotFound, "profile not found"},
		{"invalid answer", remote.Result{Code: remote.CodeInvalidAnswer}, "invalid_answer", http.StatusBadGateway,
			"the machine sent an invalid answer"},
		{"other code", remote.Result{Code: remote.CodePlanChanged, Error: "child $(text)"}, "invalid_answer", http.StatusBadGateway,
			"the machine sent an invalid answer"},
		{"no code", remote.Result{Error: "child text"}, "invalid_answer", http.StatusBadGateway,
			"the machine sent an invalid answer"},
	}
	for _, c := range cases {
		o := configChildRefusal(c.res)
		if o.Code != c.code || o.Status != c.status || o.Message != c.text || o.Audit != c.text || o.OK || o.Offline {
			t.Errorf("%s: got %+v, want code %s status %d text %q", c.name, o, c.code, c.status, c.text)
		}
	}
}
