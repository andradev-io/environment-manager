package dotfiles

import (
	"os"
	"testing"
)

// A manifest that is a link to a share is refused by name: opening it would
// contact the server (and offer it the user's credentials).
func TestManifestNetworkLinkIsNeverOpened(t *testing.T) {
	repo, p := manifestRepo(t)
	if err := os.WriteFile(p, []byte(goodManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(repo); err != nil {
		t.Fatalf("before the link: %v", err)
	}
	fakeLinks(t, map[string]string{p: `\\127.0.0.1\share\x`})
	hits := networkOnly(t)
	if _, err := LoadManifest(repo); err == nil {
		t.Fatal("a manifest on a share was accepted")
	}
	if len(*hits) != 0 {
		t.Fatalf("looked up %q", *hits)
	}
}
