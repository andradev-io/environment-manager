package service

import (
	"fmt"
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The registry code, on a key of its own that no program reads.
func TestRegistryValues(t *testing.T) {
	path := fmt.Sprintf(`Software\envmgr-test-%d`, os.Getpid())
	t.Cleanup(func() { _ = registry.DeleteKey(registry.CURRENT_USER, path) })
	r := registryValues{path: path}
	if _, ok, err := r.Get("a"); ok || err != nil {
		t.Fatalf("no key: %v %v", ok, err)
	}
	if err := r.Delete("a"); err != nil {
		t.Fatalf("delete without a key: %v", err)
	}
	const line = `"C:\my apps\envmgr.exe" agent start`
	if err := r.Set("a", line); err != nil {
		t.Fatal(err)
	}
	if v, ok, err := r.Get("a"); v != line || !ok || err != nil {
		t.Fatalf("got %q %v %v", v, ok, err)
	}
	for range 2 {
		if err := r.Delete("a"); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := r.Get("a"); ok || err != nil {
		t.Fatalf("after delete: %v %v", ok, err)
	}
}
