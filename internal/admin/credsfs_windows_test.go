//go:build windows

package admin

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// errLinkUnsupported is what os.Link answers on a volume without hard links.
var errLinkUnsupported error = windows.ERROR_NOT_SUPPORTED

// A read that meets a sharing violation (a rename in progress) is retried.
func TestCurrentAdminIDRetriesASharingViolation(t *testing.T) {
	dir := t.TempDir()
	_, c, err := InitCreds(dir, "vini", "testpassword123")
	if err != nil {
		t.Fatal(err)
	}
	prev := credsReadFile
	t.Cleanup(func() { credsReadFile = prev })
	fails := 2
	calls := 0
	credsReadFile = func(p string) ([]byte, error) {
		calls++
		if fails > 0 {
			fails--
			return nil, &os.PathError{Op: "open", Path: p, Err: windows.ERROR_SHARING_VIOLATION}
		}
		return prev(p)
	}
	if id, err := CurrentAdminID(dir); err != nil || id != c.AdminID || calls != 3 {
		t.Fatalf("id %q err %v calls %d", id, err, calls)
	}
	// Five sharing violations in a row: no id (fail closed).
	fails, calls = 99, 0
	if _, err := CurrentAdminID(dir); err == nil || calls != readRetries {
		t.Fatalf("err %v calls %d", err, calls)
	}
	// Any other error is not retried.
	calls = 0
	credsReadFile = func(p string) ([]byte, error) {
		calls++
		return nil, &os.PathError{Op: "open", Path: p, Err: windows.ERROR_ACCESS_DENIED}
	}
	if _, err := CurrentAdminID(dir); err == nil || calls != 1 {
		t.Fatalf("err %v calls %d", err, calls)
	}
}

// A rename answering a sharing violation twice, then success, is retried.
func TestReplaceCredsRetriesTheRename(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := InitCreds(dir, "vini", "testpassword123"); err != nil {
		t.Fatal(err)
	}
	prev := renameFile
	t.Cleanup(func() { renameFile = prev })
	fails, calls := 2, 0
	renameFile = func(o, n string) error {
		calls++
		if fails > 0 {
			fails--
			return &os.LinkError{Op: "rename", Old: o, New: n, Err: windows.ERROR_SHARING_VIOLATION}
		}
		return prev(o, n)
	}
	c := &AdminCreds{Username: "other"}
	if err := ReplaceCreds(dir, c); err != nil || calls != 3 {
		t.Fatalf("err %v calls %d", err, calls)
	}
	if got, _ := LoadCreds(dir); got == nil || got.Username != "other" {
		t.Fatalf("replaced %+v", got)
	}
	// A rename that never clears gives up after renameRetries and leaves no
	// temp file.
	fails, calls = 99, 0
	if err := ReplaceCreds(dir, &AdminCreds{Username: "third"}); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || calls != renameRetries {
		t.Fatalf("err %v calls %d", err, calls)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, credsFile+".*.tmp"))
	if len(matches) != 0 {
		t.Fatalf("temp files left: %v", matches)
	}
}
