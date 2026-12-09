package remote

import (
	"testing"
	"time"
)

// TestC10clAdminInventoryEscapesTheName: AdminClient.Inventory puts the
// agent name into the URL path as one escaped segment, so a name carrying
// '?', '#' or '/' never reads another machine's stored inventory: the hub
// looks the whole name up and finds none (404). A plain name still reads its
// own copy.
func TestC10clAdminInventoryEscapesTheName(t *testing.T) {
	e := startHub(t, nil)
	inv, _, err := e.st.CreateInvite("evil", RoleReadWrite, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.st.Enroll(inv, ""); err != nil {
		t.Fatal(err)
	}
	stored := InventoryResult{System: InventorySystem{Hostname: "evil-host"}}
	if err := e.st.SaveInventory("evil", stored); err != nil {
		t.Fatal(err)
	}
	got, err := e.admin.Inventory("evil")
	if err != nil || got.System.Hostname != "evil-host" {
		t.Fatalf("Inventory(evil): %+v %v", got.System, err)
	}
	for _, name := range []string{"evil?x=1", "evil#frag", "evil/", "evil/../evil", "evil%3F", "ev il"} {
		got, err := e.admin.Inventory(name)
		if err == nil || got.System.Hostname != "" {
			t.Fatalf("Inventory(%q) read %+v (%v), want no inventory", name, got.System, err)
		}
		if StatusOf(err) != 0 {
			t.Fatalf("Inventory(%q): %v, want the hub's 404 (no stored inventory)", name, err)
		}
	}
}
