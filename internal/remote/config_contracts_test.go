package remote

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Phase G contracts (C0): the config.* op rules of section 4.7, the hub's
// answer check, the fixed texts and the inventory hash rule of 4.3.

var allJobOps = []string{
	OpList, OpGet, OpPut, OpDelete, OpSet, OpUnset,
	OpHostsList, OpHostsAdd, OpHostsRemove, OpHostsGroup, OpHostsApplyProfile, OpHostsUnapply,
	OpInventory, OpReveal,
	OpDotfilesStatus, OpDotfilesPlan, OpDotfilesPull, OpDotfilesLink, OpDotfilesUnlink,
	OpPackagesOptions, OpPackagesRequest, OpPackagesCancel,
	OpConfigAttach, OpConfigDetach,
}

func testConfigTarget() *ConfigTarget {
	return &ConfigTarget{Server: "https://config.example.com", App: "billing-service", Env: "dev"}
}

// TestOnlyConfigAttachCarriesAServer: every op but config.attach refuses a job
// with config, and ConfigTarget has exactly server, app and env.
func TestOnlyConfigAttachCarriesAServer(t *testing.T) {
	for _, op := range allJobOps {
		j := Job{Op: op, Args: JobArgs{Config: testConfigTarget()}}
		if op == OpConfigAttach {
			j.Args.Profile = "dev"
		}
		err := j.Validate()
		if op == OpConfigAttach {
			if err != nil {
				t.Fatalf("config.attach refused its target: %v", err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), op+" takes no config") {
			t.Fatalf("%s with config: %v, want %q", op, err, op+" takes no config")
		}
	}
	typ := reflect.TypeOf(ConfigTarget{})
	var names []string
	for i := 0; i < typ.NumField(); i++ {
		names = append(names, jsonName(typ.Field(i)))
	}
	if !slices.Equal(names, []string{"server", "app", "env"}) {
		t.Fatalf("ConfigTarget fields %v, want exactly [server app env]", names)
	}
}

func TestConfigOpsPredicates(t *testing.T) {
	for _, op := range []string{OpConfigAttach, OpConfigDetach} {
		j := Job{Op: op}
		if !j.IsConfig() || !j.Mutates() || j.IsDotfiles() || j.IsPackages() || j.IsHosts() {
			t.Fatalf("%s predicates wrong", op)
		}
		if !j.changesChild() {
			t.Fatalf("%s must count as changing the child", op)
		}
	}
	if !IsLocalCap(CapConfig) || ValidCaps([]string{CapConfig}) {
		t.Fatal("config must be a child-local allowance and never an invite grant")
	}
	if grantRefusal(AgentRecord{}, Job{Op: OpConfigDetach, Args: JobArgs{Profile: "dev"}}) != ErrAgentNoConfig {
		t.Fatal("a config job without the mirror must be refused with ErrAgentNoConfig")
	}
	if grantRefusal(AgentRecord{Caps: []string{CapConfig}}, Job{Op: OpConfigDetach, Args: JobArgs{Profile: "dev"}}) != nil {
		t.Fatal("a config job with the mirror must pass")
	}
}

func TestConfigValidate(t *testing.T) {
	ok := []Job{
		{Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: testConfigTarget()}},
		{Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "http://127.0.0.1:8080/cfg", App: "a", Env: "b"}}},
		{Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "http://[::1]", App: "a.b", Env: "b_c-1"}}},
		{Op: OpConfigDetach, Args: JobArgs{Profile: "dev"}},
	}
	for _, j := range ok {
		if err := j.Validate(); err != nil {
			t.Fatalf("%s %+v: %v", j.Op, j.Args.Config, err)
		}
	}
	bad := map[string]Job{
		"attach without config":    {Op: OpConfigAttach, Args: JobArgs{Profile: "dev"}},
		"attach without profile":   {Op: OpConfigAttach, Args: JobArgs{Config: testConfigTarget()}},
		"attach bad profile":       {Op: OpConfigAttach, Args: JobArgs{Profile: "../x", Config: testConfigTarget()}},
		"attach with vars":         {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: testConfigTarget(), Vars: map[string]string{}}},
		"attach http name":         {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "http://localhost", App: "a", Env: "b"}}},
		"attach shell bytes":       {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test$(id)", App: "a", Env: "b"}}},
		"attach upper host":        {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://A.test", App: "a", Env: "b"}}},
		"attach trailing slash":    {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test/", App: "a", Env: "b"}}},
		"attach empty app":         {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test", Env: "b"}}},
		"attach slash in app":      {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test", App: "a/b", Env: "b"}}},
		"attach leading dot env":   {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test", App: "a", Env: ".b"}}},
		"attach pipe in env":       {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test", App: "a", Env: "b|c"}}},
		"attach long env":          {Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test", App: "a", Env: strings.Repeat("e", 129)}}},
		"detach without profile":   {Op: OpConfigDetach},
		"detach with config":       {Op: OpConfigDetach, Args: JobArgs{Profile: "dev", Config: testConfigTarget()}},
		"detach with dry run":      {Op: OpConfigDetach, Args: JobArgs{Profile: "dev", DryRun: true}},
		"unknown config operation": {Op: "config.status", Args: JobArgs{Profile: "dev"}},
	}
	for name, j := range bad {
		if err := j.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestConfigInvalidRequestCode: the child answers invalid_request, with the
// fixed text, for a config job that fails Validate.
func TestConfigInvalidRequestCode(t *testing.T) {
	res := ExecuteJob(Target{Role: RoleReadWrite}, Job{Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: &ConfigTarget{Server: "https://a.test;id", App: "a", Env: "b"}}})
	if res.OK || res.Code != CodeInvalidRequest || res.Error != ConfigErrorText(CodeInvalidRequest) {
		t.Fatalf("invalid attach answered %+v", res)
	}
	// Any other op keeps its codeless Validate answer.
	res = ExecuteJob(Target{Role: RoleReadWrite}, Job{Op: OpGet, Args: JobArgs{Profile: "../x"}})
	if res.Code != "" {
		t.Fatalf("invalid get answered code %q", res.Code)
	}
}

func TestCheckConfigAnswer(t *testing.T) {
	attach := Job{Op: OpConfigAttach, Args: JobArgs{Profile: "dev", Config: testConfigTarget()}}
	detach := Job{Op: OpConfigDetach, Args: JobArgs{Profile: "dev"}}
	cfg := func(c ConfigResult) *ConfigResult { return &c }
	type want struct {
		ok       bool
		code     string
		notFound bool
		config   *ConfigResult
	}
	invalid := want{code: CodeInvalidAnswer}
	cases := []struct {
		name string
		job  Job
		res  Result
		want want
	}{
		{"attach new parent source", attach, Result{OK: true, Config: cfg(ConfigResult{Changed: true, SetBy: "parent", KeyState: "missing", NeedsAccept: true})},
			want{ok: true, config: cfg(ConfigResult{Changed: true, SetBy: "parent", KeyState: "missing", NeedsAccept: true})}},
		{"attach same parent source", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "parent", KeyState: "stored"})},
			want{ok: true, config: cfg(ConfigResult{SetBy: "parent", KeyState: "stored"})}},
		{"attach equal local source", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "local", KeyState: "stored"})},
			want{ok: true, config: cfg(ConfigResult{SetBy: "local", KeyState: "stored"})}},
		{"attach OK without block", attach, Result{OK: true}, invalid},
		{"attach key state env", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "parent", KeyState: "env"})}, invalid},
		{"attach key state unknown", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "parent", KeyState: "unknown"})}, invalid},
		{"attach no key state", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "parent"})}, invalid},
		{"attach no set by", attach, Result{OK: true, Config: cfg(ConfigResult{KeyState: "stored"})}, invalid},
		{"attach no set by but changed", attach, Result{OK: true, Config: cfg(ConfigResult{Changed: true, KeyState: "stored"})}, invalid},
		{"attach other set by", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "hub", KeyState: "stored"})}, invalid},
		{"attach local changed", attach, Result{OK: true, Config: cfg(ConfigResult{Changed: true, SetBy: "local", KeyState: "stored"})}, invalid},
		{"attach local needs accept", attach, Result{OK: true, Config: cfg(ConfigResult{SetBy: "local", KeyState: "missing", NeedsAccept: true})}, invalid},
		{"attach OK with a code", attach, Result{OK: true, Code: CodeSourceLocal, Config: cfg(ConfigResult{SetBy: "parent", KeyState: "stored"})}, invalid},
		{"attach not found", attach, Result{NotFound: true, Error: "profile not found"}, invalid},
		{"attach OK not found", attach, Result{OK: true, NotFound: true, Config: cfg(ConfigResult{SetBy: "parent", KeyState: "stored"})}, invalid},
		{"detach changed", detach, Result{OK: true, Config: cfg(ConfigResult{Changed: true})}, want{ok: true, config: cfg(ConfigResult{Changed: true})}},
		{"detach unchanged", detach, Result{OK: true, Config: cfg(ConfigResult{})}, want{ok: true, config: cfg(ConfigResult{})}},
		{"detach OK without block", detach, Result{OK: true}, invalid},
		{"detach with set by", detach, Result{OK: true, Config: cfg(ConfigResult{Changed: true, SetBy: "parent"})}, invalid},
		{"detach with key state", detach, Result{OK: true, Config: cfg(ConfigResult{KeyState: "stored"})}, invalid},
		{"detach needs accept", detach, Result{OK: true, Config: cfg(ConfigResult{NeedsAccept: true})}, invalid},
		{"detach not found", detach, Result{NotFound: true, Error: "child text"}, want{notFound: true}},
		{"detach not found with code", detach, Result{NotFound: true, Code: CodeConfigFailed}, invalid},
		{"detach OK not found", detach, Result{OK: true, NotFound: true, Config: cfg(ConfigResult{})}, invalid},
		{"refusal without code", attach, Result{Error: "child text"}, invalid},
		{"refusal other code", attach, Result{Code: CodePlanChanged, Error: "x"}, invalid},
		{"refusal invalid_answer from child", attach, Result{Code: CodeInvalidAnswer}, invalid},
	}
	for _, code := range []string{CodeNotGranted, CodeReadOnly, CodeSecretProfile, CodeSourceLocal, CodeInvalidRequest, CodeConfigFailed, CodeUnknownOperation} {
		for _, j := range []Job{attach, detach} {
			cases = append(cases, struct {
				name string
				job  Job
				res  Result
				want want
			}{j.Op + " " + code, j, Result{Code: code, Error: "child text $(x)", Config: cfg(ConfigResult{Changed: true})}, want{code: code}})
		}
	}
	for _, c := range cases {
		got, err := checkConfigAnswer(c.job, c.res)
		if (err != nil) != (c.want.code == CodeInvalidAnswer) {
			t.Errorf("%s: error %v", c.name, err)
		}
		if got.OK != c.want.ok || got.Code != c.want.code || got.NotFound != c.want.notFound || !reflect.DeepEqual(got.Config, c.want.config) {
			t.Errorf("%s: got %+v (config %+v), want %+v", c.name, got, got.Config, c.want)
			continue
		}
		wantText := ""
		switch {
		case !c.want.ok && c.want.notFound:
			wantText = "profile not found"
		case !c.want.ok:
			wantText = ConfigErrorText(c.want.code)
		}
		if got.Error != wantText {
			t.Errorf("%s: text %q, want %q", c.name, got.Error, wantText)
		}
		if got.Dotfiles != nil || got.Packages != nil || got.Profile != nil || got.Inventory != nil || got.Value != "" {
			t.Errorf("%s: kept a block other than config: %+v", c.name, got)
		}
	}
}

// TestConfigErrorTexts pins the whole section 7 table.
func TestConfigErrorTexts(t *testing.T) {
	want := map[string]string{
		"not_granted":       "config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)",
		"read_only":         "agent was enrolled read-only; mutations are refused",
		"secret_profile":    "profile has secret references; the panel cannot change it (manage it on the machine)",
		"source_local":      "this profile's config-server source was set on the machine; the parent cannot replace it",
		"unknown_operation": "this machine runs an older envmgr; update envmgr on this machine",
		"invalid_request":   "the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules",
		"config_failed":     "the machine could not change the profile; see the agent log there",
		"invalid_answer":    "the machine sent an invalid answer",
		"not_found":         "profile not found",
		"":                  "the config-server source change failed on the machine; see the agent log there",
		"plan_changed":      "the config-server source change failed on the machine; see the agent log there",
	}
	for code, text := range want {
		if got := ConfigErrorText(code); got != text {
			t.Errorf("ConfigErrorText(%q) = %q, want %q", code, got, text)
		}
		if len(ConfigErrorText(code)) > maxEventErrorBytes {
			t.Errorf("ConfigErrorText(%q) is longer than an event error", code)
		}
	}
	if ErrAgentNoConfig.Error() != want["not_granted"] {
		t.Fatalf("ErrAgentNoConfig text %q", ErrAgentNoConfig)
	}
}

func TestResultChangedChildConfig(t *testing.T) {
	for _, op := range []string{OpConfigAttach, OpConfigDetach} {
		j := Job{Op: op}
		if resultChangedChild(j, Result{OK: true, Config: &ConfigResult{}}) {
			t.Fatalf("%s unchanged counted as a change", op)
		}
		if resultChangedChild(j, Result{OK: true}) {
			t.Fatalf("%s without block counted as a change", op)
		}
		if !resultChangedChild(j, Result{OK: true, Config: &ConfigResult{Changed: true}}) {
			t.Fatalf("%s changed not counted", op)
		}
		if resultChangedChild(j, Result{Code: CodeConfigFailed, Config: &ConfigResult{Changed: true}}) {
			t.Fatalf("%s refusal counted as a change", op)
		}
	}
}

// TestInventoryHashCutsConfigTimesToTheHour: config times inside one hour
// hash the same, across an hour they do not, and a changed key state always
// changes the hash; the inventory itself keeps its full times.
func TestInventoryHashCutsConfigTimesToTheHour(t *testing.T) {
	at := func(s string) *time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	inv := func(ok string, key string) InventoryResult {
		return InventoryResult{Profiles: []InventoryProfile{{Name: "dev", VarNames: []string{}, Config: &InventoryConfig{
			Type: "config-server", Server: "https://a.test", App: "a", Env: "b", SetBy: "local",
			KeyState: key, LastOkAt: at(ok), CachedAt: at(ok), RemoteNames: []string{},
		}}}}
	}
	a := inv("2026-12-10T10:01:00Z", "stored")
	b := inv("2026-12-10T10:59:59Z", "stored")
	if computeInventoryHash(a) != computeInventoryHash(b) {
		t.Fatal("times inside one hour changed the hash")
	}
	if computeInventoryHash(a) == computeInventoryHash(inv("2026-12-10T11:00:00Z", "stored")) {
		t.Fatal("times in another hour hashed the same")
	}
	if computeInventoryHash(a) == computeInventoryHash(inv("2026-12-10T10:01:00Z", "missing")) {
		t.Fatal("a changed key state hashed the same")
	}
	if !a.Profiles[0].Config.LastOkAt.Equal(*at("2026-12-10T10:01:00Z")) {
		t.Fatal("hashing changed the inventory's own times")
	}
	plain := InventoryResult{Profiles: []InventoryProfile{{Name: "dev", VarNames: []string{"A"}}}}
	if computeInventoryHash(plain) == "" {
		t.Fatal("empty hash")
	}
}
