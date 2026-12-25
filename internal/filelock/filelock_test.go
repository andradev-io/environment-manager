package filelock

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// A second TryLock on a held lock is busy (also in the same process: the
// lock is not reentrant); after unlock it is free again; the file stays.
func TestTryLockBusyThenFree(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := TryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(p); err != ErrBusy {
		t.Fatalf("second TryLock: %v, want ErrBusy (unwrapped)", err)
	}
	unlock()
	unlock() // a second call does nothing
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the lock file is gone after unlock: %v", err)
	}
	again, err := TryLock(p)
	if err != nil {
		t.Fatalf("TryLock after unlock: %v", err)
	}
	again()
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the lock file is gone: %v", err)
	}
}

func TestTryLockFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no Unix permission bits")
	}
	p := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := TryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		t.Fatalf("lock file mode %v, want no group or other bits", perm)
	}
}

// A file that cannot be opened is an *Error with OpOpen whose cause is the
// path error, not ErrBusy.
func TestTryLockOpenError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "missing", "x.lock")
	_, err := TryLock(p)
	var fe *Error
	if !errors.As(err, &fe) || fe.Op != OpOpen || fe.Path != p {
		t.Fatalf("err %v (%T), want *Error op open for %s", err, err, p)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err %v does not wrap fs.ErrNotExist", err)
	}
	var pe *fs.PathError
	if !errors.As(fe.Err, &pe) {
		t.Fatalf("cause %T, want *fs.PathError", fe.Err)
	}
	if errors.Is(err, ErrBusy) {
		t.Fatal("an open error reads as busy")
	}
}

// TryLockFor gives up with ErrBusy after its wait and gets the lock once it
// is released during the wait.
func TestTryLockForWaits(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := TryLock(p)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := TryLockFor(p, 120*time.Millisecond); !errors.Is(err, ErrBusy) {
		t.Fatalf("TryLockFor on a held lock: %v, want ErrBusy", err)
	}
	if waited := time.Since(start); waited < 100*time.Millisecond {
		t.Fatalf("TryLockFor gave up after %v, before its wait", waited)
	}
	if _, err := TryLockFor(p, 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("TryLockFor with no wait: %v, want ErrBusy", err)
	}
	released := make(chan struct{})
	go func() {
		time.Sleep(100 * time.Millisecond)
		unlock()
		close(released)
	}()
	got, err := TryLockFor(p, 5*time.Second)
	if err != nil {
		t.Fatalf("TryLockFor after release: %v", err)
	}
	<-released
	got()
}

func TestTryLockForOtherErrorReturnsAtOnce(t *testing.T) {
	p := filepath.Join(t.TempDir(), "missing", "x.lock")
	start := time.Now()
	_, err := TryLockFor(p, 5*time.Second)
	var fe *Error
	if !errors.As(err, &fe) || fe.Op != OpOpen {
		t.Fatalf("err %v, want *Error op open", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("TryLockFor waited on an error that is not busy")
	}
}
