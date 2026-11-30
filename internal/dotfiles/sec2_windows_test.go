package dotfiles

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeLink is the Lstat answer for a symlink that the test cannot create
// (a symlink to a network path needs Developer Mode).
type fakeLink string

func (f fakeLink) Name() string       { return filepath.Base(string(f)) }
func (f fakeLink) Size() int64        { return 0 }
func (f fakeLink) Mode() fs.FileMode  { return fs.ModeSymlink | 0o777 }
func (f fakeLink) ModTime() time.Time { return time.Time{} }
func (f fakeLink) IsDir() bool        { return false }
func (f fakeLink) Sys() any           { return nil }

// fakeLinks makes each key a symlink to its value for lstat and readlink;
// every other path is the real disk.
func fakeLinks(t *testing.T, links map[string]string) {
	t.Helper()
	osLstat = func(p string) (os.FileInfo, error) {
		for k := range links {
			if strings.EqualFold(filepath.Clean(p), k) {
				return fakeLink(k), nil
			}
		}
		return os.Lstat(p)
	}
	osReadlink = func(p string) (string, error) {
		for k, v := range links {
			if strings.EqualFold(filepath.Clean(p), k) {
				return v, nil
			}
		}
		return os.Readlink(p)
	}
	t.Cleanup(func() { osLstat, osReadlink = os.Lstat, os.Readlink })
}

// F3 (the logic behind TestLinksToTheNetworkAreNotFollowed, which needs
// Developer Mode): links in the repository and in a destination's parents that
// lead to the network are found top down and not followed.
func TestNetworkLinksFoundTopDown(t *testing.T) {
	w := newWorld(t)
	fakeLinks(t, map[string]string{
		filepath.Join(w.repo, "net"):    `\\127.0.0.1\share`,
		filepath.Join(w.repo, "rel"):    `net`, // relative, to the link above
		filepath.Join(w.repo, "nt"):     `\??\UNC\127.0.0.1\share`,
		filepath.Join(w.home, "netdir"): `\\127.0.0.1\share`,
		filepath.Join(w.home, "devdir"): `\\.\pipe\x`,
	})
	s := w.svc(t, `{"src": "net", "dest": "~/a"}, {"src": "net/x", "dest": "~/b"}, {"src": "rel/x", "dest": "~/c"}, {"src": "nt", "dest": "~/d"},`+
		`{"src": ".zshrc", "dest": "~/netdir/e"}, {"src": ".zshrc", "dest": "~/devdir/f"}, {"src": ".zshrc", "dest": "~/g"}`)
	hits := noRemoteLookups(t)
	p, err := s.Plan("")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range p.Items[:6] {
		if it.State != StateRefused || !strings.Contains(it.Detail, `\\`) && !strings.Contains(it.Detail, `\??\`) {
			t.Errorf("%s -> %s: %s (%s), want refused naming the network path", it.Link.Src, it.Link.Dest, it.State, it.Detail)
		}
	}
	if it := p.Items[6]; it.State != StateMissing {
		t.Errorf("a plain entry: %s (%s)", it.State, it.Detail)
	}
	if len(*hits) > 0 {
		t.Errorf("looked up network paths: %q", *hits)
	}
	if linksTo(filepath.Join(w.repo, "net"), filepath.Join(w.repo, ".zshrc")) {
		t.Error("a link to the network links to the source")
	}
}

// A home on a network share keeps working by name: destinations inside it are
// not refused as network paths, others are.
func TestRemoteHomeAllowsItsInside(t *testing.T) {
	home := `\\127.0.0.1\share\me`
	if err := remoteRefusal(`\\127.0.0.1\share\me\.zshrc`, home); err != nil {
		t.Errorf("inside the home: %v", err)
	}
	for _, p := range []string{`\\127.0.0.1\share\other`, `\\127.0.0.1\share\me2\x`, `\\127.0.0.1\other\me\x`, `\\?\UNC\127.0.0.1\share\me\x`} {
		if remoteRefusal(p, home) == nil {
			t.Errorf("%s accepted", p)
		}
	}
	got, err := ExpandDest("~/.config/nvim", home, func(string) string { return "" })
	if err != nil || got != `\\127.0.0.1\share\me\.config\nvim` {
		t.Errorf("~ in a home on a share: %q %v", got, err)
	}
	if _, err := ExpandDest("$APPDATA/x", home, func(string) string { return `\\127.0.0.1\share\roaming` }); err == nil {
		t.Error("$APPDATA on a share outside the home accepted")
	}
	g := Guard{Home: home}
	if !g.remoteOK(`\\127.0.0.1\share\me\x`) || g.remoteOK(`\\127.0.0.1\share\x`) {
		t.Error("remoteOK")
	}
}
