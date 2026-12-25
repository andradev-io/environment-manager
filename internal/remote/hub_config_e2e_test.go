package remote

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/profile"
)

// Phase G end to end with the real child (needs g/wp-child's config_exec.go
// and inventory_config.go): a child that allowed config takes config.attach
// and config.detach through the hub, and the config blocks it sends pass the
// hub's sanitizer, including a person-set server it sends hidden.
func TestConfigEndToEndRealChild(t *testing.T) {
	t.Setenv("ENVMGR_CONFIG_API_KEY", "")
	e := startHub(t, nil)
	code, _, err := CreateJoinCode(e.st, e.rh.Identity.Fingerprint, e.rh.PublicAddr, "kid", RoleReadWrite, 15*time.Minute, CapInventory)
	if err != nil {
		t.Fatal(err)
	}
	c := joinChild(t, code, "kid")
	t.Setenv("ENVMGR_HOME", c.home)

	// Without the allowance the hub refuses at its mirror.
	runConfigChild(t, e, c)
	if _, err := e.rh.Hub.Relay(context.Background(), "kid", hubAttachJob()); err == nil || !strings.Contains(err.Error(), ErrAgentNoConfig.Error()) {
		t.Fatalf("attach without the allowance: %v", err)
	}
	if _, err := AllowLocalCap(context.Background(), c.dir, c.binding, CapConfig); err != nil {
		t.Fatalf("allow config: %v", err)
	}

	res, err := e.rh.Hub.Relay(context.Background(), "kid", hubAttachJob())
	if err != nil || !res.OK || res.Config == nil {
		t.Fatalf("attach: %+v %v", res, err)
	}
	if *res.Config != (ConfigResult{Changed: true, SetBy: ConfigSetByParent, KeyState: "missing", NeedsAccept: true}) {
		t.Fatalf("attach answer %+v", *res.Config)
	}
	p, err := c.store.Get("dev")
	if err != nil {
		t.Fatal(err)
	}
	if p.Source == nil || !p.SourceFromParent || !p.RemoteWritten || p.Source.Server != testConfigTarget().Server {
		t.Fatalf("child profile %+v", p)
	}
	// The same attach again changes nothing.
	res, err = e.rh.Hub.Relay(context.Background(), "kid", hubAttachJob())
	if err != nil || !res.OK || res.Config.Changed {
		t.Fatalf("repeated attach: %+v %v", res, err)
	}

	// The child reports the change in an upload, which the hub stores with
	// the block accepted.
	waitFor(t, func() bool {
		all, err := e.st.LoadInventory()
		if err != nil {
			return false
		}
		for _, ip := range all["kid"].Profiles {
			if ip.Name == "dev" && ip.Config != nil && !ip.ConfigInvalid && ip.Config.SetBy == ConfigSetByParent {
				return true
			}
		}
		return false
	})

	// A person-set source whose server the child sends hidden (too long).
	long := profile.Profile{Name: "long", Vars: map[string]string{}, Source: &profile.Source{
		Type: profile.SourceConfigServer, Server: "https://config.example.com/" + strings.Repeat("p", 300), App: "a", Env: "b"}}
	if err := c.store.Save(long); err != nil {
		t.Fatal(err)
	}
	inv := relayOK(t, e, "kid", Job{Op: OpInventory}).Inventory
	if inv == nil {
		t.Fatal("no inventory")
	}
	byName := map[string]InventoryProfile{}
	for _, ip := range inv.Profiles {
		byName[ip.Name] = ip
	}
	dev := byName["dev"]
	if dev.ConfigInvalid || dev.Config == nil || dev.Config.SetBy != ConfigSetByParent || dev.Config.KeyState != "missing" || !dev.Config.NeedsAccept || !dev.Config.NoCache {
		t.Fatalf("dev block %+v invalid=%v", dev.Config, dev.ConfigInvalid)
	}
	lp := byName["long"]
	if lp.ConfigInvalid || lp.Config == nil || !lp.Config.ServerHidden || lp.Config.Server != "" {
		t.Fatalf("long block %+v invalid=%v", lp.Config, lp.ConfigInvalid)
	}

	res, err = e.rh.Hub.Relay(context.Background(), "kid", hubDetachJob())
	if err != nil || !res.OK || res.Config == nil || !res.Config.Changed || res.Config.SetBy != "" {
		t.Fatalf("detach: %+v %v", res, err)
	}
	if p, _ := c.store.Get("dev"); p.Source != nil || p.SourceFromParent {
		t.Fatalf("detach left %+v", p)
	}
	res, err = e.rh.Hub.Relay(context.Background(), "kid", hubDetachJob())
	if err != nil || !res.OK || res.Config.Changed {
		t.Fatalf("second detach: %+v %v", res, err)
	}
	res, err = e.rh.Hub.Relay(context.Background(), "kid", Job{Op: OpConfigDetach, Args: JobArgs{Profile: "nope"}})
	if err != nil || !res.NotFound || res.Error != "profile not found" {
		t.Fatalf("detach of a missing profile: %+v %v", res, err)
	}
	// A person-set different source: source_local, with the hub's text.
	if err := c.store.Save(profile.Profile{Name: "mine", Vars: map[string]string{}, Source: &profile.Source{
		Type: profile.SourceConfigServer, Server: "https://other.example.com", App: "a", Env: "b"}}); err != nil {
		t.Fatal(err)
	}
	j := hubAttachJob()
	j.Args.Profile = "mine"
	res, err = e.rh.Hub.Relay(context.Background(), "kid", j)
	if err != nil || res.OK || res.Code != CodeSourceLocal || res.Error != ConfigErrorText(CodeSourceLocal) {
		t.Fatalf("attach over a person-set source: %+v %v", res, err)
	}
}

// runConfigChild runs c's agent with its binding directory set, so the
// child reads its local allowances (c.run leaves it empty).
func runConfigChild(t *testing.T, e *hubEnv, c *child) {
	t.Helper()
	a, err := NewAgent(c.binding, c.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	a.BindingDir = c.dir
	a.MaxBackoff = 200 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	waitFor(t, func() bool {
		st, _ := e.admin.Agents()
		for _, s := range st {
			if s.Name == c.binding.Name && s.Online {
				return true
			}
		}
		return false
	})
}
