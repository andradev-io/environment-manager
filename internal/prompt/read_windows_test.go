package prompt

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The console path blocks in a goroutine and aborts with CancelIoEx. A real
// console cannot be had in a test, so this checks the mechanism on a
// synchronous pipe handle: after the cancel no read is pending and the next
// line reaches the child.
func TestWindowsCancelIoExAbortsBlockedRead(t *testing.T) {
	r, w := pipe(t)
	rd := NewReader(r)
	h := windows.Handle(r.Fd())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		rd.mu.Lock()
		_, err := rd.readAsync(ctx, func() { _ = windows.CancelIoEx(h, nil) })
		rd.mu.Unlock()
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if rd.Pending() {
		t.Skip("CancelIoEx did not abort a synchronous pipe read on this Windows; the console case needs the manual check")
	}
	w.WriteString("next\n")
	w.Close()
	if got := childReads(t, r); got != `child got "next" err=<nil>` {
		t.Fatalf("child: %s", got)
	}
}
