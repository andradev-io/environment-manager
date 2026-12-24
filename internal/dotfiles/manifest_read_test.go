package dotfiles

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const goodManifest = `{"links": [{"src": "a", "dest": "~/a"}]}`

func manifestRepo(t *testing.T) (repo, manifest string) {
	t.Helper()
	repo = t.TempDir()
	return repo, filepath.Join(repo, ManifestFile)
}

func linkTo(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlinks here: %v", err)
	}
}

// A repository decides what its manifest file is: anything but a regular file
// of a sane size is refused, with an error that names the file.
func TestManifestMustBeAPlainFile(t *testing.T) {
	t.Run("too large", func(t *testing.T) {
		repo, p := manifestRepo(t)
		big := append([]byte(goodManifest), bytes.Repeat([]byte(" "), maxManifestBytes)...)
		if err := os.WriteFile(p, big, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest(repo); err == nil || !strings.Contains(err.Error(), "limit") || !strings.Contains(err.Error(), ManifestFile) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("at the limit", func(t *testing.T) {
		repo, p := manifestRepo(t)
		b := append([]byte(goodManifest), bytes.Repeat([]byte(" "), maxManifestBytes-len(goodManifest))...)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		if m, err := LoadManifest(repo); err != nil || len(m.Links) != 1 {
			t.Fatalf("%+v %v", m, err)
		}
	})
	t.Run("folder", func(t *testing.T) {
		repo, p := manifestRepo(t)
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadManifest(repo); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err %v", err)
		}
	})
}

// A manifest that is a link is followed only inside the repository.
func TestManifestLink(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(goodManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Run("out of the repository", func(t *testing.T) {
		repo, p := manifestRepo(t)
		linkTo(t, outside, p)
		if _, err := LoadManifest(repo); err == nil || !strings.Contains(err.Error(), "out of the repository") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("a device", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no /dev/zero")
		}
		repo, p := manifestRepo(t)
		linkTo(t, "/dev/zero", p)
		if _, err := LoadManifest(repo); err == nil || !strings.Contains(err.Error(), "out of the repository") {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("inside", func(t *testing.T) {
		repo, p := manifestRepo(t)
		if err := os.WriteFile(filepath.Join(repo, "real.json"), []byte(goodManifest), 0o644); err != nil {
			t.Fatal(err)
		}
		linkTo(t, "real.json", p)
		if m, err := LoadManifest(repo); err != nil || len(m.Links) != 1 {
			t.Fatalf("%+v %v", m, err)
		}
	})
	t.Run("leads nowhere", func(t *testing.T) {
		repo, p := manifestRepo(t)
		linkTo(t, "gone.json", p)
		if _, err := LoadManifest(repo); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("err %v", err)
		}
	})
	t.Run("the repository folder itself is a link", func(t *testing.T) {
		repo, p := manifestRepo(t)
		if err := os.WriteFile(p, []byte(goodManifest), 0o644); err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(t.TempDir(), "dots")
		linkTo(t, repo, alias)
		if m, err := LoadManifest(alias); err != nil || len(m.Links) != 1 {
			t.Fatalf("%+v %v", m, err)
		}
	})
}
