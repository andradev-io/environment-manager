package remote

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// C10 fix round, package ct: templates.json, the panel's template file, is
// read and changed like the other hub state files (#31, #35).

func TestC10TemplatesFile(t *testing.T) {
	st := NewHubState(t.TempDir())
	path := filepath.Join(st.dir, templatesFile)
	if b, err := st.ReadTemplatesFile(); err != nil || b != nil {
		t.Fatalf("missing file: %d bytes (nil: %t), %v; want nil, nil", len(b), b == nil, err)
	}
	seen := []byte("not called")
	if err := st.UpdateTemplatesFile(func(old []byte) ([]byte, error) {
		seen = old
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	if seen != nil {
		t.Fatalf("update got %d bytes for a missing file, want nil", len(seen))
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an update that changed nothing wrote the file (%v)", err)
	}
	const stored = `{"a":{"vars":{"A":"1"}}}`
	if err := st.UpdateTemplatesFile(func([]byte) ([]byte, error) { return []byte(stored), nil }); err != nil {
		t.Fatal(err)
	}
	if b, err := st.ReadTemplatesFile(); err != nil || string(b) != stored {
		t.Fatalf("read back %d bytes, %v; want what was written", len(b), err)
	}
	if info, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if !isWindows() && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", info.Mode().Perm())
	}
	boom := errors.New("refused")
	err := st.UpdateTemplatesFile(func(old []byte) ([]byte, error) {
		if string(old) != stored {
			t.Errorf("update got %d bytes, want the stored content", len(old))
		}
		return []byte(`{}`), boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("a failing update returned %v, want its error", err)
	}
	if b, _ := os.ReadFile(path); string(b) != stored {
		t.Fatal("a failing update wrote the file")
	}
	entries, err := os.ReadDir(st.dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != templatesFile {
			t.Fatalf("left behind in the hub dir: %s", e.Name())
		}
	}
}

// UpdateTemplatesFile waits for the hub state lock like every state write.
func TestC10TemplatesFileWaitsForTheStateLock(t *testing.T) {
	st := NewHubState(t.TempDir())
	lock := filepath.Join(st.dir, lockFile)
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- st.UpdateTemplatesFile(func([]byte) ([]byte, error) { return []byte(`{}`), nil })
	}()
	select {
	case err := <-done:
		t.Fatalf("the update ran while the lock was held (%v)", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the update did not run once the lock was free")
	}
	if b, err := st.ReadTemplatesFile(); err != nil || string(b) != `{}` {
		t.Fatalf("read back %d bytes, %v; want what was written", len(b), err)
	}
}
