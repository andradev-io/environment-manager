package pkgfile

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, FileName)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocate(t *testing.T) {
	dots, home, other := t.TempDir(), t.TempDir(), t.TempDir()
	empty1, empty2 := t.TempDir(), t.TempDir()
	dotsFile := writeFile(t, dots, pub)
	homeFile := writeFile(t, home, pub)
	explicit := filepath.Join(other, "mine.yaml")
	if err := os.WriteFile(explicit, []byte(pub), 0o600); err != nil {
		t.Fatal(err)
	}
	dirAsFile := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirAsFile, FileName), 0o700); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(other, "a-file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name                     string
		explicit, dotfiles, home string
		want                     Location
		err                      string
	}{
		{name: "explicit", explicit: explicit, dotfiles: dots, home: home,
			want: Location{Path: explicit, Origin: Origin{Kind: OriginPath, Ref: explicit}}},
		{name: "explicit missing", explicit: filepath.Join(other, "nope.yaml"), dotfiles: dots, home: home, err: "does not exist"},
		{name: "explicit directory", explicit: other, err: "is a directory"},
		{name: "dotfiles only", dotfiles: dots, home: empty1,
			want: Location{Path: dotsFile, Origin: Origin{Kind: OriginDotfiles, Ref: dotsFile}}},
		{name: "home only", dotfiles: empty1, home: home,
			want: Location{Path: homeFile, Origin: Origin{Kind: OriginHome, Ref: homeFile}}},
		{name: "home, no dotfiles repo", home: home,
			want: Location{Path: homeFile, Origin: Origin{Kind: OriginHome, Ref: homeFile}}},
		{name: "both", dotfiles: dots, home: home,
			want: Location{Path: dotsFile, Origin: Origin{Kind: OriginDotfiles, Ref: dotsFile}, Ignored: []string{homeFile}}},
		{name: "same folder", dotfiles: dots, home: dots,
			want: Location{Path: dotsFile, Origin: Origin{Kind: OriginDotfiles, Ref: dotsFile}}},
		{name: "dotfiles unusable does not fall through", dotfiles: dirAsFile, home: home, err: "is a directory"},
		{name: "home unusable", dotfiles: empty1, home: dirAsFile, err: "is a directory"},
		{name: "ignored home may be unusable", dotfiles: dots, home: dirAsFile,
			want: Location{Path: dotsFile, Origin: Origin{Kind: OriginDotfiles, Ref: dotsFile}, Ignored: []string{filepath.Join(dirAsFile, FileName)}}},
		{name: "dotfiles path is a file", dotfiles: notDir, home: home, err: "is not a folder; register the repository again"},
		{name: "dotfiles repository missing", dotfiles: filepath.Join(other, "gone"), home: home, err: "does not exist (moved, deleted or not mounted?)"},
		{name: "home is a file", dotfiles: empty1, home: notDir, err: "is not a folder; check ENVMGR_HOME"},
		{name: "home missing", dotfiles: dots, home: filepath.Join(other, "gone"),
			want: Location{Path: dotsFile, Origin: Origin{Kind: OriginDotfiles, Ref: dotsFile}}},
		{name: "none, home missing", dotfiles: empty1, home: filepath.Join(other, "gone"), err: "no package file: looked for"},
		{name: "none", dotfiles: empty1, home: empty2, err: "no package file: looked for"},
		{name: "nothing to look in", err: "no dotfiles repository and no envmgr home"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Locate(tc.explicit, tc.dotfiles, tc.home)
			if tc.err != "" {
				if err == nil {
					t.Fatalf("no error: %+v", got)
				}
				if !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error %q does not contain %q", err, tc.err)
				}
				noFile := strings.HasPrefix(tc.name, "none") || strings.HasPrefix(tc.name, "nothing")
				if errors.Is(err, ErrNoFile) != noFile {
					t.Fatalf("ErrNoFile = %v for %v", !noFile, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}

	var nf *NotFoundError
	_, err := Locate("", empty1, empty2)
	if !errors.As(err, &nf) || !reflect.DeepEqual(nf.Looked, []string{filepath.Join(empty1, FileName), filepath.Join(empty2, FileName)}) {
		t.Fatalf("looked: %v", err)
	}
}

func TestLocateRelativeExplicit(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, pub)
	t.Chdir(dir)
	got, err := Locate(FileName, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got.Path) || filepath.Base(got.Path) != FileName || got.Origin.Kind != OriginPath {
		t.Fatalf("relative: %+v", got)
	}
}

// symlinkOrSkip creates a symbolic link or skips (Windows without
// Developer Mode).
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symbolic links here: %v", err)
	}
}

func TestLocateLinks(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	homeFile := writeFile(t, home, pub)

	real := filepath.Join(dir, "real.yaml")
	if err := os.WriteFile(real, []byte(pub), 0o600); err != nil {
		t.Fatal(err)
	}
	good := t.TempDir()
	symlinkOrSkip(t, real, filepath.Join(good, FileName))
	got, err := Locate("", good, home)
	if err != nil || got.Path != filepath.Join(good, FileName) || !reflect.DeepEqual(got.Ignored, []string{homeFile}) {
		t.Fatalf("link to a file: %+v %v", got, err)
	}
	if data, err := Read(got); err != nil || string(data) != pub {
		t.Fatalf("read through link: %q %v", data, err)
	}

	dangling := t.TempDir()
	symlinkOrSkip(t, filepath.Join(dir, "missing.yaml"), filepath.Join(dangling, FileName))
	if _, err := Locate("", dangling, home); err == nil || !strings.Contains(err.Error(), "leads nowhere") {
		t.Fatalf("dangling link must not fall through: %v", err)
	}
	if _, err := Locate(filepath.Join(dangling, FileName), "", ""); err == nil || !strings.Contains(err.Error(), "leads nowhere") {
		t.Fatalf("dangling explicit link: %v", err)
	}

	toDir := t.TempDir()
	symlinkOrSkip(t, dir, filepath.Join(toDir, FileName))
	if _, err := Locate("", toDir, home); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("link to a directory: %v", err)
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, sample)
	loc, err := Locate("", dir, "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := Read(loc)
	if err != nil || string(data) != sample {
		t.Fatalf("read: %q %v", data, err)
	}
	if _, err := Parse(data, Private); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(p, make([]byte, MaxBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(loc); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("large file: %v", err)
	}
	if err := os.WriteFile(p, make([]byte, MaxBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := Read(loc); err != nil || len(data) != MaxBytes {
		t.Fatalf("file at the limit: %d %v", len(data), err)
	}

	if _, err := Read(Location{}); err == nil {
		t.Fatal("empty location read")
	}
	if _, err := Read(Location{Path: FileName}); err == nil || !strings.Contains(err.Error(), "not absolute") {
		t.Fatalf("relative read: %v", err)
	}
	if _, err := Read(Location{Path: dir}); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Fatalf("directory read: %v", err)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(loc); err == nil {
		t.Fatal("removed file read")
	}
}
