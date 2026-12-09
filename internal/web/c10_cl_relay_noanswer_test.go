package web

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"testing"

	"github.com/andradev-io/environment-manager/internal/remote"
)

// TestC10clHandedOverWriteTimeout (C10 #7): a write the child was handed
// and did not answer in time (remote.ErrRelayNoAnswer) may have been
// applied. It is answered 504 with code timeout and a text that says so,
// and audited as "no answer; the change may have been applied", not as the
// plain timeout of a job that never left the hub. The plain timeout keeps
// its answer and audit text. Neither is logged as a relay failure.
func TestC10clHandedOverWriteTimeout(t *testing.T) {
	var logBuf bytes.Buffer
	h := &apiHandlers{log: log.New(&logBuf, "", 0)}
	job := remote.Job{Op: remote.OpSet, Args: remote.JobArgs{Profile: "dev", Var: "API_URL"}}
	for _, c := range []struct {
		err            error
		message, audit string
	}{
		{remote.ErrRelayNoAnswer, "agent did not answer in time; the change may have been applied", "no answer; the change may have been applied"},
		{fmt.Errorf("relay: %w", remote.ErrRelayNoAnswer), "agent did not answer in time; the change may have been applied", "no answer; the change may have been applied"},
		{remote.ErrRelayTimeout, "agent did not answer in time", "agent did not answer in time"},
		{fmt.Errorf("relay: %w", remote.ErrRelayTimeout), "agent did not answer in time", "agent did not answer in time"},
	} {
		out := h.hdlRelayErr("kid", job, c.err)
		if out.OK || out.Offline || out.Code != "timeout" || out.Status != http.StatusGatewayTimeout || out.Message != c.message || out.Audit != c.audit {
			t.Fatalf("%v: got %+v, want 504 timeout %q, audited %q", c.err, out, c.message, c.audit)
		}
		if got := relayAuditMessage(c.err); got != c.audit {
			t.Fatalf("relayAuditMessage(%v) = %q, want %q", c.err, got, c.audit)
		}
	}
	if logBuf.Len() != 0 {
		t.Fatalf("a timeout was logged as a relay failure: %q", logBuf.String())
	}
}
