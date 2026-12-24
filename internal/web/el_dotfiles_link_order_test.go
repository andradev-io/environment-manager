package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// C10 #16 on phase E's TOTP route: a real dotfiles link that the hub refuses
// anyway (an unknown machine 404, no dotfiles mirror 403 not_granted, a
// read-only machine 403 read_only, an offline machine 409) is refused before
// the TOTP code is verified, so the refusal does not spend the admin's code.
// It is answered and audited with the dotfiles texts, and a plan (the link's
// dry run) gets the same refusal for the same machine state, unaudited. The
// same code then links in the same session, once.
func TestDotfilesLinkRefusalsBeforeTheCode(t *testing.T) {
	e := dfNewEnv(t, remote.RoleReadWrite, true)
	e.enroll(t, "ro", remote.RoleReadOnly, true)      // the mirror held, the role read-only
	e.enroll(t, "plain", remote.RoleReadWrite, false) // no mirror
	e.enroll(t, "sleepy", remote.RoleReadWrite, true) // never polls: offline
	sess := e.newSession(t)
	code := e.code(t)
	link := func(machine string) *http.Request {
		return dfRequest(t, http.MethodPost, dfPath(machine, "link"), sess, "", map[string]any{"planId": dfPlanA, "mode": "link", "totpCode": code}, nil)
	}

	for _, c := range []struct {
		what, machine string
		status        int
		code          string
	}{
		{"unknown machine", "ghost", http.StatusNotFound, "not_found"},
		{"no dotfiles allowance", "plain", http.StatusForbidden, remote.CodeNotGranted},
		{"read-only machine", "ro", http.StatusForbidden, remote.CodeReadOnly},
		{"offline machine", "sleepy", http.StatusConflict, "offline"},
	} {
		text := remote.DotfilesErrorText(c.code)
		audited := len(dfAudit(t, e.dir))
		plan := e.do(t, http.MethodPost, dfPath(c.machine, "plan"), sess, "", map[string]any{"mode": "link"}, nil)
		dfWantError(t, c.what+" (plan)", plan, c.status, c.code, text)
		if n := len(dfAudit(t, e.dir)); n != audited {
			t.Fatalf("%s: the plan was audited", c.what)
		}
		dfWantError(t, c.what+" (link)", e.serve(link(c.machine)), c.status, c.code, text)
		entries := dfAudit(t, e.dir)
		if len(entries) != audited+1 {
			t.Fatalf("%s: %d new audit entries, want 1", c.what, len(entries)-audited)
		}
		last := entries[len(entries)-1]
		if last.Op != "dotfiles.link" || last.Machine != c.machine || last.Result != "error" || last.Error != text || last.Who != "admin" || last.Target != "plan="+dfPlanA+" mode=link" {
			t.Fatalf("%s: audit entry %+v", c.what, last)
		}
	}
	if jobs := e.child.received(); len(jobs) != 0 {
		t.Fatalf("refused requests relayed %d jobs", len(jobs))
	}

	// None of the refusals spent the code: it links now, in the same
	// session, and only once.
	hdlWant(t, "link with the code the refusals carried", e.serve(link("kid")), http.StatusOK)
	if n := e.child.count(remote.OpDotfilesLink); n != 1 {
		t.Fatalf("the child ran %d links, want 1", n)
	}
	hdlWant(t, "the same code again", e.serve(link("kid")), http.StatusUnauthorized)
	for name, s := range map[string]string{"web log": e.webLog.String(), "hub log": e.hubLog.String(), "audit": hdlAuditRaw(t, e.dir)} {
		if strings.Contains(s, code) {
			t.Fatalf("the TOTP code reached the %s", name)
		}
	}
}
