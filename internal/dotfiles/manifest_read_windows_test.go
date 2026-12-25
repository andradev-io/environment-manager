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
	// The repository is resolved first, so the link is looked up by its long
	// name; the temp folder can be a short one (RUNNER~1 on GitHub).
	long, err := RealPath(p, nil)
	if err != nil {
		t.Fatal(err)
	}
	fakeLinks(t, map[string]string{p: `\\127.0.0.1\share\x`, long: `\\127.0.0.1\share\x`})
	hits := networkOnly(t)
	if _, err := LoadManifest(repo); err == nil {
		t.Fatal("a manifest on a share was accepted")
	}
	if len(*hits) != 0 {
		t.Fatalf("looked up %q", *hits)
	}
}
