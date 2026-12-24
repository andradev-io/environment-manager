package remote

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Phase G, section 4.8 (test group 6): the hub's check of the config blocks
// an inventory carries, on upload and on a relayed inventory answer.

var sanitizeNow = time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)

func tptr(t time.Time) *time.Time { return &t }

// validLocalBlock is a person-set block with a cache and a stored key.
func validLocalBlock() *InventoryConfig {
	return &InventoryConfig{
		Type: "config-server", Server: "https://config.example.com/tenant-a", App: "billing", Env: "dev",
		SetBy: ConfigSetByLocal, KeyState: "stored", KeyScope: "server",
		LastOkAt: tptr(sanitizeNow.Add(-time.Hour)), CachedAt: tptr(sanitizeNow.Add(-time.Hour)),
		RemoteCount: 3, RemoteNames: []string{"API_URL", "DB_HOST", "TOKEN"},
	}
}

// validParentBlock is a parent-set block with the gate open.
func validParentBlock() *InventoryConfig {
	return &InventoryConfig{
		Type: "config-server", Server: "https://config.example.com", App: "billing", Env: "dev",
		SetBy: ConfigSetByParent, NeedsAccept: true, KeyState: "stored", KeyScope: "app",
		LastError: "unauthorized", LastErrorAt: tptr(sanitizeNow.Add(-time.Minute)),
		RemoteCount: 1, RemoteNames: []string{"A"},
	}
}

// closedParentBlock is a parent-set block with the gate closed.
func closedParentBlock() *InventoryConfig {
	return &InventoryConfig{
		Type: "config-server", Server: "http://127.0.0.1:8080", App: "billing", Env: "dev",
		SetBy: ConfigSetByParent, KeyState: "missing", RemoteNames: []string{}, NoCache: true,
	}
}

func sanitizeOne(c *InventoryConfig) (InventoryProfile, []string) {
	inv := InventoryResult{Profiles: []InventoryProfile{{Name: "dev", VarNames: []string{}, Config: c}}}
	dropped := sanitizeInventoryConfig(&inv, sanitizeNow)
	return inv.Profiles[0], dropped
}

func TestSanitizeInventoryConfigKeepsValidBlocks(t *testing.T) {
	hidden := validLocalBlock()
	hidden.Server, hidden.ServerHidden = "", true
	env := validLocalBlock()
	env.KeyState, env.KeyScope = "env", ""
	unknown := validLocalBlock()
	unknown.KeyState, unknown.KeyScope, unknown.LastOkAt, unknown.CachedAt = "unknown", "", nil, nil
	unknown.RemoteCount, unknown.RemoteNames, unknown.NoCache = 0, []string{}, true
	loopback := validLocalBlock()
	loopback.Server = "http://localhost:8080"
	cut := validLocalBlock()
	cut.RemoteCount, cut.RemoteNamesCut = 900, true
	future := validLocalBlock()
	future.LastOkAt = tptr(sanitizeNow.Add(23 * time.Hour))
	accepted := validParentBlock()
	accepted.NeedsAccept = false
	for name, c := range map[string]*InventoryConfig{
		"local": validLocalBlock(), "hidden": hidden, "env": env, "unknown": unknown, "loopback": loopback,
		"cut": cut, "future within a day": future, "parent": validParentBlock(), "accepted": accepted,
		"parent closed gate": closedParentBlock(),
	} {
		want := *c
		p, dropped := sanitizeOne(c)
		if p.ConfigInvalid || p.Config == nil || len(dropped) != 0 {
			t.Fatalf("%s: a valid block was dropped", name)
		}
		if !reflect.DeepEqual(*p.Config, want) {
			t.Fatalf("%s: a valid block was changed:\n%+v\n%+v", name, *p.Config, want)
		}
	}
}

func TestSanitizeInventoryConfigDropsInvalidBlocks(t *testing.T) {
	type mut func(c *InventoryConfig)
	cases := []struct {
		what string
		base func() *InventoryConfig
		mut  mut
	}{
		{"type", validLocalBlock, func(c *InventoryConfig) { c.Type = "vault" }},
		{"empty type", validLocalBlock, func(c *InventoryConfig) { c.Type = "" }},
		{"app", validLocalBlock, func(c *InventoryConfig) { c.App = "a/b" }},
		{"empty app", validLocalBlock, func(c *InventoryConfig) { c.App = "" }},
		{"env leading dot", validLocalBlock, func(c *InventoryConfig) { c.Env = ".dev" }},
		{"env 129", validLocalBlock, func(c *InventoryConfig) { c.Env = strings.Repeat("e", 129) }},
		{"setBy", validLocalBlock, func(c *InventoryConfig) { c.SetBy = "hub" }},
		{"empty setBy", validLocalBlock, func(c *InventoryConfig) { c.SetBy = "" }},
		{"local server not normalized", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://config.example.com/" }},
		{"local server http remote", validLocalBlock, func(c *InventoryConfig) { c.Server = "http://10.0.0.5" }},
		{"local server control byte", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://a.test/\x1b[31m" }},
		{"local server space", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://a.test/a b" }},
		{"local server unicode", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://bücher.example" }},
		{"local server pipe", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://a.test/a|b" }},
		{"local server 257", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://a.test/" + strings.Repeat("p", 242) }},
		{"local server empty", validLocalBlock, func(c *InventoryConfig) { c.Server = "" }},
		{"local server with user info", validLocalBlock, func(c *InventoryConfig) { c.Server = "https://u:p@a.test" }},
		{"local hidden with server", validLocalBlock, func(c *InventoryConfig) { c.ServerHidden = true }},
		{"parent server breaks the attach rule", validParentBlock, func(c *InventoryConfig) { c.Server = "https://A.test" }},
		{"parent server shell", validParentBlock, func(c *InventoryConfig) { c.Server = "https://a.test/$(id)" }},
		{"parent localhost", validParentBlock, func(c *InventoryConfig) { c.Server = "http://localhost:8080" }},
		{"parent hidden", validParentBlock, func(c *InventoryConfig) { c.ServerHidden = true }},
		{"parent hidden empty", validParentBlock, func(c *InventoryConfig) { c.Server, c.ServerHidden = "", true }},
		{"needsAccept on local", validLocalBlock, func(c *InventoryConfig) { c.NeedsAccept = true }},
		{"keyState", validLocalBlock, func(c *InventoryConfig) { c.KeyState = "found" }},
		{"empty keyState", validLocalBlock, func(c *InventoryConfig) { c.KeyState, c.KeyScope = "", "" }},
		{"stored without scope", validLocalBlock, func(c *InventoryConfig) { c.KeyScope = "" }},
		{"stored with env scope", validLocalBlock, func(c *InventoryConfig) { c.KeyScope = "env" }},
		{"missing with scope", validLocalBlock, func(c *InventoryConfig) { c.KeyState = "missing" }},
		{"env with scope", validLocalBlock, func(c *InventoryConfig) { c.KeyState = "env" }},
		{"parent server-wide scope", validParentBlock, func(c *InventoryConfig) { c.KeyScope = "server" }},
		{"parent env key", validParentBlock, func(c *InventoryConfig) { c.KeyState, c.KeyScope = "env", "" }},
		{"parent unknown key", validParentBlock, func(c *InventoryConfig) { c.KeyState, c.KeyScope = "unknown", "" }},
		{"parent missing with names", closedParentBlock, func(c *InventoryConfig) { c.RemoteCount, c.RemoteNames = 1, []string{"A"} }},
		{"parent missing with count", closedParentBlock, func(c *InventoryConfig) { c.RemoteCount, c.RemoteNamesCut = 4, true }},
		{"parent missing with cache", closedParentBlock, func(c *InventoryConfig) { c.NoCache = false }},
		{"parent missing with cachedAt", closedParentBlock, func(c *InventoryConfig) { c.CachedAt = tptr(sanitizeNow) }},
		{"parent missing with lastOkAt", closedParentBlock, func(c *InventoryConfig) { c.LastOkAt = tptr(sanitizeNow) }},
		{"parent missing with lastError", closedParentBlock, func(c *InventoryConfig) { c.LastError = "no_key" }},
		{"parent missing with lastErrorAt", closedParentBlock, func(c *InventoryConfig) { c.LastErrorAt = tptr(sanitizeNow) }},
		{"lastError", validLocalBlock, func(c *InventoryConfig) { c.LastError = "not_accepted" }},
		{"lastError text", validLocalBlock, func(c *InventoryConfig) { c.LastError = "the server said no" }},
		{"time before 2000", validLocalBlock, func(c *InventoryConfig) { c.CachedAt = tptr(time.Date(1999, 12, 31, 0, 0, 0, 0, time.UTC)) }},
		{"time in the future", validLocalBlock, func(c *InventoryConfig) { c.LastOkAt = tptr(sanitizeNow.Add(25 * time.Hour)) }},
		{"lastErrorAt in the future", validParentBlock, func(c *InventoryConfig) { c.LastErrorAt = tptr(sanitizeNow.Add(48 * time.Hour)) }},
		{"names unsorted", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"B", "A"}; c.RemoteCount = 2 }},
		{"names twice", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"A", "A"}; c.RemoteCount = 2 }},
		{"invalid name", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"BAD-NAME"}; c.RemoteCount = 1 }},
		{"name with control byte", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"A\n"}; c.RemoteCount = 1 }},
		{"reserved name", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"ENVMGR_X"}; c.RemoteCount = 1 }},
		{"reserved name lower case", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"envmgr_x"}; c.RemoteCount = 1 }},
		{"name 129 bytes", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = []string{"A" + strings.Repeat("B", 128)}; c.RemoteCount = 1 }},
		{"501 names", validLocalBlock, func(c *InventoryConfig) { c.RemoteNames = sortedNames("N", 501); c.RemoteCount = 501 }},
		{"count below names", validLocalBlock, func(c *InventoryConfig) { c.RemoteCount = 2 }},
		{"negative count", validLocalBlock, func(c *InventoryConfig) { c.RemoteCount, c.RemoteNames = -1, []string{} }},
		{"count over 100000", validLocalBlock, func(c *InventoryConfig) { c.RemoteCount, c.RemoteNamesCut = 100001, true }},
		{"cut without more names", validLocalBlock, func(c *InventoryConfig) { c.RemoteNamesCut = true }},
	}
	for _, tc := range cases {
		c := tc.base()
		tc.mut(c)
		p, dropped := sanitizeOne(c)
		if p.Config != nil || !p.ConfigInvalid {
			t.Fatalf("%s: the block was kept", tc.what)
		}
		if len(dropped) != 1 || dropped[0] != "dev" {
			t.Fatalf("%s: dropped %v", tc.what, dropped)
		}
	}
}

func sortedNames(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%06d", prefix, i)
	}
	return out
}

// The child never sets configInvalid: the hub clears it, and a profile
// without a block never gets it.
func TestSanitizeInventoryConfigClearsChildFlag(t *testing.T) {
	inv := InventoryResult{Profiles: []InventoryProfile{
		{Name: "a", ConfigInvalid: true},
		{Name: "b", ConfigInvalid: true, Config: validLocalBlock()},
	}}
	if d := sanitizeInventoryConfig(&inv, sanitizeNow); len(d) != 0 {
		t.Fatalf("dropped %v", d)
	}
	if inv.Profiles[0].ConfigInvalid || inv.Profiles[1].ConfigInvalid || inv.Profiles[1].Config == nil {
		t.Fatalf("child flag kept: %+v", inv.Profiles)
	}
	if sanitizeInventoryConfig(nil, sanitizeNow) != nil {
		t.Fatal("nil inventory")
	}
}

// The inventory's total of names is at most MaxRemoteNamesTotal: the blocks
// in the order sent take names until the total; a block past it is dropped.
func TestSanitizeInventoryConfigTotal(t *testing.T) {
	var inv InventoryResult
	for i := 0; i < 5; i++ {
		c := validLocalBlock()
		c.RemoteNames, c.RemoteCount = sortedNames("N", MaxRemoteNames), MaxRemoteNames
		inv.Profiles = append(inv.Profiles, InventoryProfile{Name: fmt.Sprintf("p%d", i), Config: c})
	}
	empty := validLocalBlock()
	empty.RemoteNames, empty.RemoteCount, empty.RemoteNamesCut = []string{}, 12, true
	inv.Profiles = append(inv.Profiles, InventoryProfile{Name: "q", Config: empty})
	dropped := sanitizeInventoryConfig(&inv, sanitizeNow)
	if !reflect.DeepEqual(dropped, []string{"p4"}) {
		t.Fatalf("dropped %v, want [p4]", dropped)
	}
	for i := 0; i < 4; i++ {
		if inv.Profiles[i].Config == nil {
			t.Fatalf("p%d dropped within the total", i)
		}
	}
	if inv.Profiles[5].Config == nil {
		t.Fatal("a block with a count only was dropped by the total")
	}
}

// A hostile profile name is not logged as sent.
func TestSanitizeInventoryConfigHostileNameNotReturned(t *testing.T) {
	c := validLocalBlock()
	c.Type = "x"
	inv := InventoryResult{Profiles: []InventoryProfile{{Name: "evil\nagent=forged", Config: c}}}
	if d := sanitizeInventoryConfig(&inv, sanitizeNow); len(d) != 1 || d[0] != "(invalid name)" {
		t.Fatalf("dropped %q", d)
	}
}

// An upload with an invalid block is accepted (204, never 400); the stored
// profile carries configInvalid and no config key, and no zero-valued block
// field; valid blocks are stored as sent and the hash covers what was stored.
func TestInventoryUploadSanitizesConfig(t *testing.T) {
	clock := &fakeClock{t: sanitizeNow}
	h := newTestHub(t, &captureNotifier{}, &fakeTimers{}, clock)
	logs := &syncBuf{}
	h.log = log.New(logs, "", 0)
	_, cred := enrollAgent(t, h.state, "kid", RoleReadWrite, CapInventory)

	bad := validParentBlock()
	bad.Server = "https://a.test/CANARY-SERVER$(id)"
	bad.RemoteNames = []string{"CANARY_NAME"}
	inv := InventoryResult{
		System: InventorySystem{OS: "linux", Hostname: "kid-host"},
		Profiles: []InventoryProfile{
			{Name: "bad", VarNames: []string{}, Config: bad},
			{Name: "good", VarNames: []string{}, Config: validLocalBlock()},
			{Name: "plain", VarNames: []string{}, ConfigInvalid: true},
		},
	}
	w := agentRequest(t, h, http.MethodPost, "/v1/agent/inventory", cred, inv)
	if w.Code != http.StatusNoContent {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	all, err := h.state.LoadInventory()
	if err != nil {
		t.Fatal(err)
	}
	stored := all["kid"]
	if stored.Hash != computeInventoryHash(stored) {
		t.Fatal("hash not computed over the sanitized inventory")
	}
	byName := map[string]InventoryProfile{}
	for _, p := range stored.Profiles {
		byName[p.Name] = p
	}
	if p := byName["bad"]; p.Config != nil || !p.ConfigInvalid {
		t.Fatalf("bad block stored: %+v", p)
	}
	if p := byName["good"]; p.Config == nil || p.ConfigInvalid || !reflect.DeepEqual(*p.Config, *validLocalBlock()) {
		t.Fatalf("good block not stored as sent: %+v", p)
	}
	if p := byName["plain"]; p.ConfigInvalid || p.Config != nil {
		t.Fatalf("child's configInvalid kept: %+v", p)
	}
	raw := storedInventoryFile(t, h.state)
	if strings.Contains(raw, "CANARY") {
		t.Fatal("the dropped block reached inventory.json")
	}
	var file map[string]struct {
		Profiles []map[string]json.RawMessage `json:"profiles"`
	}
	if err := json.Unmarshal([]byte(raw), &file); err != nil {
		t.Fatalf("inventory.json: %v", err)
	}
	for _, p := range file["kid"].Profiles {
		if string(p["name"]) == `"bad"` {
			if _, ok := p["config"]; ok {
				t.Fatal("a dropped block left a config key")
			}
			for _, k := range []string{"type", "server", "app", "env", "setBy", "keyState"} {
				if _, ok := p[k]; ok {
					t.Fatalf("a dropped block left a %s key", k)
				}
			}
			if string(p["configInvalid"]) != "true" {
				t.Fatal("configInvalid not stored")
			}
		}
	}
	if !strings.Contains(logs.String(), "agent=kid inventory: invalid config block for profile bad") {
		t.Fatalf("drop not logged: %q", logs.String())
	}
	if strings.Contains(logs.String(), "CANARY") {
		t.Fatal("the log repeats child text")
	}
}

// A relayed inventory answer reaches the admin CLI with its config blocks
// checked, and the stored inventory and its hash do not move.
func TestRelayedInventorySanitizesConfig(t *testing.T) {
	h := newTestHub(t, &captureNotifier{}, &fakeTimers{}, &fakeClock{t: sanitizeNow})
	logs := &syncBuf{}
	h.log = log.New(logs, "", 0)
	_, cred := enrollAgent(t, h.state, "kid", RoleReadWrite, CapInventory)
	if err := h.state.SaveInventory("kid", InventoryResult{System: InventorySystem{Hostname: "kid-host"}}); err != nil {
		t.Fatal(err)
	}
	before := storedInventoryFile(t, h.state)
	c := h.pollBegins("kid")
	h.pollEnds("kid", c)

	bad := validLocalBlock()
	bad.NeedsAccept = true
	bad.RemoteNames = []string{"CANARY_NAME"}
	answer := InventoryResult{
		System: InventorySystem{Hostname: "kid-host"},
		Profiles: []InventoryProfile{
			{Name: "dev", VarNames: []string{}, Config: bad},
			{Name: "ok", VarNames: []string{}, Config: validParentBlock()},
		},
	}
	res := relayAnswer(t, h, c, cred, Job{Op: OpInventory}, Result{OK: true, Inventory: &answer})
	if res.Inventory == nil || len(res.Inventory.Profiles) != 2 {
		t.Fatalf("relay: %+v", res)
	}
	if p := res.Inventory.Profiles[0]; p.Config != nil || !p.ConfigInvalid {
		t.Fatalf("invalid block relayed: %+v", p)
	}
	if p := res.Inventory.Profiles[1]; p.Config == nil || !reflect.DeepEqual(*p.Config, *validParentBlock()) {
		t.Fatalf("valid block not relayed as sent: %+v", p)
	}
	if got := storedInventoryFile(t, h.state); got != before {
		t.Fatal("a relayed inventory changed the stored one")
	}
	if !strings.Contains(logs.String(), "invalid config block for profile dev") || strings.Contains(logs.String(), "CANARY") {
		t.Fatalf("log: %q", logs.String())
	}
}

// relayAnswer relays job to the fake child c (registered as kid), posts
// answer as its result with cred and returns what the relay gave.
func relayAnswer(t *testing.T, h *Hub, c *agentConn, cred string, job Job, answer Result) Result {
	t.Helper()
	res, err := relayAnswerErr(t, h, c, cred, job, answer)
	if err != nil {
		t.Fatalf("relay: %v", err)
	}
	return res
}

func relayAnswerErr(t *testing.T, h *Hub, c *agentConn, cred string, job Job, answer Result) (Result, error) {
	t.Helper()
	type outcome struct {
		res Result
		err error
	}
	out := make(chan outcome, 1)
	go func() {
		res, err := h.Relay(context.Background(), "kid", job)
		out <- outcome{res, err}
	}()
	var pj *pendingJob
	select {
	case pj = <-c.queue:
	case <-time.After(5 * time.Second):
		t.Fatal("the job never reached the queue")
	}
	w := agentRequest(t, h, http.MethodPost, "/v1/agent/result/"+pj.job.ID, cred, answer)
	if w.Code != http.StatusNoContent {
		t.Fatalf("posting the answer: %d %s", w.Code, w.Body)
	}
	select {
	case o := <-out:
		return o.res, o.err
	case <-time.After(5 * time.Second):
		t.Fatal("the relay never ended")
	}
	return Result{}, nil
}
