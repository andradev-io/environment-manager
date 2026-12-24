package agent

// E7 fix round, finding 10 (CLI half): when the binding lock stays busy,
// leave says itself whether the parent was told, and never says it was when
// it could not notify the parent.

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	remote "github.com/andradev-io/environment-manager/internal/remote"
)

// The parent is offline and another envmgr holds the binding lock: leave
// says it could not notify the parent and that the parent was not told,
// nothing that says it was, and parent.json stays.
func TestLeaveBindingLockBusyParentNotTold(t *testing.T) {
	t.Parallel()
	p := newFakeParent(t)
	dir := withAllowance(t, p.binding("hub"), time.Now().Add(-time.Hour))
	p.srv.Close() // offline
	before := bindingBytes(t, dir)
	holdBindingLock(t, dir)
	out, errOut, err := run(t, (&fakeTTY{}).deps(dir), "agent", "leave")
	if !errors.Is(err, remote.ErrBindingBusy) {
		t.Fatalf("leave with the lock held: %v", err)
	}
	said := errOut + "\n" + err.Error()
	if !strings.Contains(errOut, "could not notify the parent") || !strings.Contains(err.Error(), "the parent was not told") || strings.Contains(said, "the parent was told") {
		t.Fatalf("leave with the parent offline and the lock held said:\n%s", said)
	}
	if !strings.Contains(err.Error(), "run `envmgr agent leave` again") {
		t.Fatalf("leave does not say what to do: %v", err)
	}
	if !bytes.Equal(before, bindingBytes(t, dir)) {
		t.Fatal("leave changed parent.json with the lock held")
	}
	if out != "" {
		t.Fatalf("stdout %q", out)
	}
}
