package remote

import (
	"errors"
	"testing"
	"time"
)

// The hub's own invites and admin.json (which `parent invite` reads) carry
// InviteAddr when it is set, else the address the hub listens on.
func TestHubInviteAddr(t *testing.T) {
	for _, public := range []string{"", "hub.example:7777"} {
		dir := t.TempDir()
		rh, err := StartHub(HubConfig{State: NewHubState(dir), InviteAddr: public}, "127.0.0.1:0", WebConfig{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = rh.Close() })
		want := public
		if want == "" {
			want = rh.PublicAddr
		}
		if got, err := rh.Hub.InviteAddr(); err != nil || got != want {
			t.Errorf("InviteAddr() = %q, %v; want %q", got, err, want)
		}
		ai, err := ReadAdminInfo(dir)
		if err != nil || ai.PublicAddr != want {
			t.Errorf("admin.json: %+v, %v; want %q", ai, err, want)
		}
		code, _, err := rh.Hub.CreateJoinCode("kid", RoleReadWrite, time.Minute, CapInventory)
		if err != nil {
			t.Fatal(err)
		}
		if jc, err := DecodeJoinCode(code); err != nil || jc.Addr != want || jc.FP != rh.Identity.Fingerprint {
			t.Errorf("join code for %q (%v), want %q and the hub's certificate", jc.Addr, err, want)
		}
		if _, _, err := rh.Hub.CreateJoinCode("kid", RoleReadWrite, time.Minute); !errors.Is(err, ErrInvitePending) {
			t.Errorf("a second invite for the name: %v", err)
		}
	}
}

func TestHubWithoutAnInviteAddr(t *testing.T) {
	hub, err := NewHub(HubConfig{State: NewHubState(t.TempDir())})
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"", "0.0.0.0:7777", "[::]:7777", "hub.example"} {
		hub.SetInviteTarget(addr, "")
		if _, err := hub.InviteAddr(); !errors.Is(err, ErrNoInviteAddr) {
			t.Errorf("%q: %v", addr, err)
		}
		if _, _, err := hub.CreateJoinCode("kid", RoleReadWrite, time.Minute); !errors.Is(err, ErrNoInviteAddr) {
			t.Errorf("%q: %v", addr, err)
		}
	}
	var none *Hub
	if _, err := none.InviteAddr(); !errors.Is(err, ErrNoInviteAddr) {
		t.Errorf("nil hub: %v", err)
	}
}
