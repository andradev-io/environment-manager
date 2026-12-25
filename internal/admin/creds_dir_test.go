package admin

import (
	"path/filepath"
	"testing"
)

// `parent admin init` runs before the hub has ever started.
func TestInitCredsCreatesTheMissingFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "home", "parent")
	if _, _, err := InitCreds(dir, DefaultUsername, "testpassword123"); err != nil {
		t.Fatalf("InitCreds: %v", err)
	}
	if _, err := LoadCreds(dir); err != nil {
		t.Fatalf("LoadCreds: %v", err)
	}
}
