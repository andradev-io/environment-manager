package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// c10cwRefsInventory marks the profile refs as holding secret references.
var c10cwRefsInventory = remote.InventoryResult{
	Profiles: []remote.InventoryProfile{{Name: "refs", HasReferences: true}},
}

// C10 #9: the hub refuses a write for its own reasons (a read-only or
// offline machine, a hosts apply without the hosts grant) before the
// reference check from cached inventory, so the answer and the audit line
// do not depend on what that cache says about the profile. Before the fix
// each of these answered 400 "profile has secret references" because the
// inventory marked the profile.
func TestC10cwHubRefusalsBeforeReferenceCheck(t *testing.T) {
	writes := []struct {
		what, method, suffix, op string
		body                     any
	}{
		{"a put", http.MethodPut, "", "profiles.put", putProfileRequest{Vars: map[string]string{"A_VAR": c10cwValue}}},
		{"a set", http.MethodPost, "/set", "profiles.set", setVarRequest{Variable: "A_VAR", Value: c10cwValue}},
		{"an unset", http.MethodPost, "/unset", "profiles.unset", unsetVarRequest{Variable: "A_VAR"}},
	}
	check := func(t *testing.T, e *writeEnv, machine string, status int, answer, audit string) {
		t.Helper()
		if err := e.state.SaveInventory(machine, c10cwRefsInventory); err != nil {
			t.Fatal(err)
		}
		for _, wr := range writes {
			rec := e.writeReq(t, wr.method, "/api/v1/machines/"+machine+"/profiles/refs"+wr.suffix, authFull, wr.body)
			c10cwNoTrace(t, e, rec, c10cwValue)
			hdlWant(t, wr.what, rec, status)
			if got := hdlErrorText(t, rec); got != answer {
				t.Fatalf("%s: error %q, want %q", wr.what, got, answer)
			}
			last := hdlLastEntry(t, e.state.Dir())
			if last.Op != wr.op || last.Machine != machine || last.Result != "error" || last.Error != audit {
				t.Fatalf("%s: audit entry %+v, want op %s, error %q", wr.what, last, wr.op, audit)
			}
		}
	}

	t.Run("a read-only machine", func(t *testing.T) {
		e := newWriteEnv(t, remote.RoleReadOnly)
		check(t, e, "kid", http.StatusForbidden, remote.ErrAgentReadOnly.Error(), "agent is read-only")
	})

	t.Run("an offline machine", func(t *testing.T) {
		e := newWriteEnv(t, remote.RoleReadWrite)
		inv, _, err := e.state.CreateInvite("sleepy", remote.RoleReadWrite, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := e.state.Enroll(inv, ""); err != nil {
			t.Fatal(err)
		}
		check(t, e, "sleepy", http.StatusConflict, "agent is offline", "offline")
	})

	t.Run("a hosts apply without the hosts grant", func(t *testing.T) {
		e := newHostsEnv(t) // kid holds no grant
		if err := e.state.SaveInventory("kid", c10cwRefsInventory); err != nil {
			t.Fatal(err)
		}
		const apply = "/api/v1/machines/kid/profiles/refs/apply"
		rec := hdlDo(t, e.handler, http.MethodPost, apply, e.sess, "", map[string]any{"dryRun": true})
		hdlWant(t, "a dry run", rec, http.StatusForbidden)
		if got := hdlErrorText(t, rec); got != remote.ErrAgentNoHosts.Error() {
			t.Fatalf("a dry run: error %q", got)
		}
		rec = hdlDo(t, e.handler, http.MethodPost, apply, e.sess, "", map[string]any{"totpCode": e.code(t)})
		hdlWant(t, "an apply", rec, http.StatusForbidden)
		last := hdlLastEntry(t, e.state.Dir())
		if last.Op != "hosts.apply-profile" || last.Result != "error" || last.Error != "hosts editing was not granted" {
			t.Fatalf("apply audit entry %+v", last)
		}
	})

	t.Run("the reference check still runs last", func(t *testing.T) {
		e := newWriteEnv(t, remote.RoleReadWrite)
		check(t, e, "kid", http.StatusBadRequest,
			"profile has secret references; the panel cannot change it (manage it on the machine)", "profile has secret references")
	})
}
