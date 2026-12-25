package dotfiles

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Root is a folder nothing may be linked at, above or inside.
type Root struct {
	Name string // shown in errors: "the repository", "ENVMGR_HOME"...
	Path string
}

// Guard holds what every destination is checked against, at plan time and
// again right before each write (the plan can go stale while entries are
// written, and a repository can commit symlinks).
type Guard struct {
	Repo      string // the repository: every source must resolve inside it
	Home      string // what ~ and $HOME mean (--home): a destination may not be it or above it
	RealHome  string // the user's real home when --home names another folder; protected the same way
	Protected []Root // the repository, ENVMGR_HOME, the tools folder(s)
}

// NewGuard protects home and realHome, the repository, envmgrHome
// (ENVMGR_HOME), the tools folder of each home and the trust anchors of each
// home (TrustAnchors). Empty values are left out.
func NewGuard(repo, home, realHome, envmgrHome, goos string, env func(string) string) Guard {
	g := Guard{Repo: repo, Home: home, RealHome: realHome}
	roots := []Root{
		{"the repository", repo},
		{"ENVMGR_HOME", envmgrHome},
		{"the envmgr tools folder", ToolsDir(home, goos, env)},
	}
	if realHome != "" {
		if t := ToolsDir(realHome, goos, env); !samePath(t, roots[2].Path) {
			roots = append(roots, Root{"the envmgr tools folder of your real home", t})
		}
	}
	roots = append(roots, TrustAnchors(home, goos, env)...)
	if realHome != "" && !samePath(realHome, home) {
		roots = append(roots, TrustAnchors(realHome, goos, env)...)
	}
	for _, r := range roots {
		if r.Path != "" && !hasRoot(g.Protected, r.Path) {
			g.Protected = append(g.Protected, r)
		}
	}
	return g
}

func hasRoot(roots []Root, p string) bool {
	for _, r := range roots {
		if samePath(r.Path, p) {
			return true
		}
	}
	return false
}

// TrustAnchors are folders that secure the user's secrets: gopass's
// configuration (~/.config/gopass, $XDG_CONFIG_HOME/gopass, and on Windows
// %APPDATA%\gopass), the password store (~/.password-store) and GnuPG's home
// (~/.gnupg, and on Windows %APPDATA%\gnupg). Nothing may be linked at, above
// or inside them, and no repository may be cloned or registered there. They
// are protected before they exist. GNUPGHOME and PASSWORD_STORE_DIR are not
// read. A variable that is not an absolute path is ignored.
func TrustAnchors(home, goos string, env func(string) string) []Root {
	if home == "" {
		return nil
	}
	if env == nil {
		env = os.Getenv
	}
	roots := []Root{
		{"gopass's configuration", filepath.Join(home, ".config", "gopass")},
		{"the password store", filepath.Join(home, ".password-store")},
		{"GnuPG's home", filepath.Join(home, ".gnupg")},
	}
	if x := env("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		roots = append(roots, Root{"gopass's configuration", filepath.Join(x, "gopass")})
	}
	if goos == "windows" {
		appData := env("APPDATA")
		if !filepath.IsAbs(appData) {
			appData = filepath.Join(home, "AppData", "Roaming")
		}
		roots = append(roots,
			Root{"gopass's configuration", filepath.Join(appData, "gopass")},
			Root{"GnuPG's home", filepath.Join(appData, "gnupg")})
	}
	return roots
}

// ToolsDir is the folder the planned tool installs will use (roadmap phase 8):
// %LOCALAPPDATA%\envmgr\tools on Windows, ~/.local/share/envmgr/tools
// elsewhere. It is protected now, before it exists.
func ToolsDir(home, goos string, env func(string) string) string {
	if env == nil {
		env = os.Getenv
	}
	if goos == "windows" {
		base := env("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
		return filepath.Join(base, "envmgr", "tools")
	}
	return filepath.Join(home, ".local", "share", "envmgr", "tools")
}

// spot is a path split into its longest existing ancestor, with every link
// resolved, and the missing names below it.
type spot struct {
	real string
	rest []string
}

func (s spot) String() string { return filepath.Join(append([]string{s.real}, s.rest...)...) }

// resolve finds where p really is. An existing ancestor that is a link to
// nothing, or that is not a folder while names follow it, is an error.
func resolve(p string) (spot, error) { return newLooks().resolve(p) }

// looks remembers what one check looked up, so that a check against many
// protected roots reads each folder once and not once per root. It is made
// for one check and dropped with it: the next check (the one right before a
// write above all) reads the disk again.
type looks struct {
	infos map[string]look
	reals map[string]realLook
}

type look struct {
	fi  os.FileInfo
	err error
}

type realLook struct {
	path string
	err  error
}

func newLooks() *looks { return &looks{infos: map[string]look{}, reals: map[string]realLook{}} }

func (l *looks) stat(p string) (os.FileInfo, error) {
	r, ok := l.infos[p]
	if !ok {
		r.fi, r.err = stat(p)
		l.infos[p] = r
	}
	return r.fi, r.err
}

func (l *looks) finalPath(p string) (string, error) {
	r, ok := l.reals[p]
	if !ok {
		r.path, r.err = finalPath(p)
		l.reals[p] = r
	}
	return r.path, r.err
}

func (l *looks) resolve(p string) (spot, error) {
	if !filepath.IsAbs(p) {
		return spot{}, fmt.Errorf("%s is not absolute", p)
	}
	cur := filepath.Clean(p)
	var rest []string
	for {
		_, err := lstat(cur)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
			return spot{}, err
		}
		up := filepath.Dir(cur)
		if up == cur {
			return spot{}, fmt.Errorf("%s: nothing of it exists", p)
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = up
	}
	real, err := l.finalPath(cur)
	if err != nil {
		return spot{}, fmt.Errorf("%s is a link that leads nowhere", cur)
	}
	if len(rest) > 0 {
		fi, err := l.stat(real)
		if err != nil {
			return spot{}, err
		}
		if !fi.IsDir() {
			return spot{}, fmt.Errorf("%s is not a folder", cur)
		}
	}
	return spot{real: real, rest: rest}, nil
}

// locate is where an entry at dest is written: its parent folder resolved,
// plus its own name (dest itself is not followed: it may be a link).
func locate(dest string) (spot, error) {
	dest = filepath.Clean(dest)
	up := filepath.Dir(dest)
	if up == dest {
		return spot{real: dest}, nil // a filesystem root
	}
	s, err := resolve(up)
	if err != nil {
		return spot{}, err
	}
	s.rest = append(s.rest, filepath.Base(dest))
	return s, nil
}

// within reports whether child is parent or lies under it. Existing folders
// are compared by identity (os.SameFile), so links, Windows junctions, case and
// short names do not hide a match; missing names are compared the way the OS
// compares them. A plain comparison of the resolved strings is done as well.
func within(child, parent spot) bool { return newLooks().within(child, parent) }

func (l *looks) within(child, parent spot) bool {
	if hasPrefix(split(child.String()), split(parent.String())) {
		return true
	}
	pfi, err := l.stat(parent.real)
	if err != nil {
		return false
	}
	var between []string
	for a := child.real; ; {
		if fi, err := l.stat(a); err == nil && os.SameFile(fi, pfi) {
			names := append(append([]string(nil), between...), child.rest...)
			return hasPrefix(names, parent.rest)
		}
		up := filepath.Dir(a)
		if up == a {
			return false
		}
		between = append([]string{filepath.Base(a)}, between...)
		a = up
	}
}

func split(p string) []string {
	p = filepath.Clean(p)
	vol := filepath.VolumeName(p)
	var parts []string
	for _, s := range strings.Split(filepath.ToSlash(p[len(vol):]), "/") {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return append([]string{vol}, parts...)
}

func hasPrefix(names, prefix []string) bool {
	if len(names) < len(prefix) {
		return false
	}
	for i := range prefix {
		if !sameName(names[i], prefix[i]) {
			return false
		}
	}
	return true
}

// sameName compares one path element the way the default file system of the
// OS does (case-insensitive on Windows and macOS).
func sameName(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// checkDest refuses a destination (as locate found it) that is a filesystem
// root, home or a folder above it, or at, above or inside a protected root.
func (g Guard) checkDest(d spot) error {
	if len(d.rest) == 0 && filepath.Dir(d.real) == d.real {
		return errors.New("is a filesystem root")
	}
	if g.Home == "" {
		return errors.New("no home folder to check against")
	}
	l := newLooks()
	for _, h := range []string{g.Home, g.RealHome} {
		if h == "" {
			continue
		}
		home, err := l.resolve(h)
		if err != nil {
			return fmt.Errorf("home %s: %w", h, err)
		}
		if l.within(home, d) {
			if l.within(d, home) {
				return fmt.Errorf("is your home folder (%s)", h)
			}
			return fmt.Errorf("contains your home folder (%s)", h)
		}
	}
	for _, r := range g.Protected {
		rs, err := l.resolve(r.Path)
		if err != nil {
			return fmt.Errorf("%s (%s): %w", r.Name, r.Path, err)
		}
		switch {
		case l.within(d, rs) && l.within(rs, d):
			return fmt.Errorf("is %s", r.Name)
		case l.within(d, rs):
			return fmt.Errorf("is inside %s (%s)", r.Name, r.Path)
		case l.within(rs, d):
			return fmt.Errorf("contains %s (%s)", r.Name, r.Path)
		}
	}
	return nil
}

// checkLinks refuses p when an existing element of it is a link or junction
// to a network or device path (Windows; elsewhere such a target is a local
// path), unless that target lies inside a home or the repository that is
// itself on the network. The links are read top down without following them.
func (g Guard) checkLinks(p string) error {
	return remoteLink(p, g.remoteOK)
}

// remoteOK reports whether the network or device path p lies inside a home or
// the repository that the user put on one.
func (g Guard) remoteOK(p string) bool { return insideRemote(p, g.Home, g.RealHome, g.Repo) }

// noRemote accepts no network or device path.
func noRemote(string) bool { return false }

// checkSrc refuses a source that, with every link resolved, leaves the repository.
func (g Guard) checkSrc(src string) error {
	if err := g.checkLinks(src); err != nil {
		return err
	}
	repo, err := g.repo()
	if err != nil {
		return err
	}
	s, err := resolve(src)
	if err != nil {
		return err
	}
	if !within(s, repo) {
		return fmt.Errorf("src leads outside the repository (to %s)", s)
	}
	return nil
}

func (g Guard) repo() (spot, error) {
	r, err := resolve(g.Repo)
	if err != nil {
		return spot{}, fmt.Errorf("repository %s: %w", g.Repo, err)
	}
	if len(r.rest) > 0 {
		return spot{}, fmt.Errorf("repository %s does not exist", g.Repo)
	}
	return r, nil
}

// checkTree is the copy-mode rule for links inside a copied folder: a copy
// keeps a link's target as written, so it must be relative, stay inside the
// copied folder (then it means the same thing in the copy) and resolve inside
// the repository.
func (g Guard) checkTree(src string) error {
	repo, err := g.repo()
	if err != nil {
		return err
	}
	root, err := finalPath(src)
	if err != nil {
		return err
	}
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&(fs.ModeIrregular|fs.ModeNamedPipe|fs.ModeSocket|fs.ModeDevice|fs.ModeCharDevice) != 0 {
			// a junction (or another reparse point) inside the copied folder,
			// a pipe or a device: a copy cannot keep it, and opening it would
			// copy what a junction leads to, or wait on a pipe
			return fmt.Errorf("the copied folder holds a junction or another special file (%s); envmgr copies only files, folders and links", p)
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		return g.checkTreeLink(p, root, repo)
	})
}

func (g Guard) checkTreeLink(p, root string, repo spot) error {
	t, err := readlink(p)
	if err != nil {
		return err
	}
	if filepath.IsAbs(t) || filepath.VolumeName(t) != "" || strings.HasPrefix(t, `\`) || strings.HasPrefix(t, "/") {
		return fmt.Errorf("the copied folder holds a link with an absolute target (%s -> %s)", p, t)
	}
	target := filepath.Join(filepath.Dir(p), t)
	if !hasPrefix(split(target), split(root)) {
		return fmt.Errorf("the copied folder holds a link leading out of it (%s -> %s)", p, t)
	}
	if err := g.checkLinks(target); err != nil {
		return fmt.Errorf("%s -> %s: %w", p, t, err)
	}
	ts, err := resolve(target)
	if err != nil {
		return fmt.Errorf("%s -> %s: %w", p, t, err)
	}
	if !within(ts, repo) {
		return fmt.Errorf("the copied folder holds a link leading outside the repository (%s -> %s)", p, t)
	}
	return nil
}

// nested refuses a plan where one destination is another or lies under it.
func nested(items []Item) error {
	for i := range items {
		for j := i + 1; j < len(items); j++ {
			a, b := items[i], items[j]
			if !a.located || !b.located {
				continue
			}
			if within(a.loc, b.loc) || within(b.loc, a.loc) {
				return fmt.Errorf("links %q (%s) and %q (%s): one destination is the other or inside it; give each its own place", a.Link.Src, a.Dest, b.Link.Src, b.Dest)
			}
		}
	}
	return nil
}

// where locates dest and applies every destination rule to it: the names the
// OS would silently change (checkName), the rules on the real path
// (checkDest) and, when dest exists, its identity (checkObject). The spot is
// returned when dest could be located, also with a refusal.
func (g Guard) where(dest string) (spot, bool, error) {
	// first, before any file-system call: a network or device path, or a
	// parent that is a link to one, is never looked up
	if err := remoteRefusal(dest, g.Home, g.RealHome); err != nil {
		return spot{}, false, err
	}
	if err := remoteRefusal(filepath.Clean(dest), g.Home, g.RealHome); err != nil {
		return spot{}, false, err
	}
	if err := checkNameText(dest); err != nil {
		return spot{}, false, err
	}
	if err := g.checkLinks(filepath.Dir(filepath.Clean(dest))); err != nil {
		return spot{}, false, fmt.Errorf("dest: %w", err)
	}
	if err := checkName(dest); err != nil {
		return spot{}, false, err
	}
	loc, err := locate(dest)
	if err != nil {
		return spot{}, false, err
	}
	if err := g.checkDest(loc); err != nil {
		return loc, true, fmt.Errorf("dest %w", err)
	}
	if err := g.checkObject(dest); err != nil {
		return loc, true, fmt.Errorf("dest %w", err)
	}
	return loc, true, nil
}

// checkObject compares an existing dest by identity with each home and
// protected root and every folder above them, so no other spelling of one of
// them (short names, case, links above it) passes. dest itself is not
// followed: a link or junction there is the thing envmgr would move.
func (g Guard) checkObject(dest string) error {
	dfi, err := lstat(dest)
	if err != nil {
		return nil
	}
	targets := []Root{{"your home folder", g.Home}}
	if g.RealHome != "" {
		targets = append(targets, Root{"your home folder", g.RealHome})
	}
	for _, r := range append(targets, g.Protected...) {
		if r.Path == "" {
			continue
		}
		for a := filepath.Clean(r.Path); ; {
			for _, st := range []func(string) (os.FileInfo, error){lstat, stat} {
				if fi, err := st(a); err == nil && os.SameFile(fi, dfi) {
					if samePath(a, r.Path) {
						return fmt.Errorf("is %s (%s)", r.Name, r.Path)
					}
					return fmt.Errorf("contains %s (%s)", r.Name, r.Path)
				}
			}
			up := filepath.Dir(a)
			if up == a {
				break
			}
			a = up
		}
	}
	return nil
}

// tmpName is the temp a copy is written to: next to dest, with a random part,
// so a path of that form that exists was made by envmgr (it is created with
// exclusive create).
func tmpName(dest string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return dest + tmpSuffix + "-" + hex.EncodeToString(b), nil
}

// ownTmp reports whether tmp is a temp envmgr makes for dest: right next to
// it, named <dest>.envmgr-tmp-<16 hex>, still where the intent put it (real),
// and allowed by the guard.
func (g Guard) ownTmp(dest, tmp, real string) error {
	base := filepath.Base(dest) + tmpSuffix + "-"
	name := filepath.Base(tmp)
	if !samePath(filepath.Dir(tmp), filepath.Dir(dest)) || len(name) != len(base)+16 || !sameName(name[:len(base)], base) {
		return fmt.Errorf("%s is not a temp name envmgr makes for %s", tmp, dest)
	}
	if _, err := hex.DecodeString(name[len(base):]); err != nil {
		return fmt.Errorf("%s is not a temp name envmgr makes for %s", tmp, dest)
	}
	loc, _, err := g.where(tmp)
	if err != nil {
		return err
	}
	if real != "" && !samePath(loc.String(), filepath.Join(filepath.Dir(real), name)) {
		return fmt.Errorf("%s now leads to %s", tmp, loc)
	}
	return nil
}

// ownBackup reports whether backup is a name envmgr gives a backup of dest:
// <dest>.envmgr-bak-..., next to it. A record naming anything else (it is a
// hand-editable file) is not followed.
func ownBackup(dest, backup string) bool {
	prefix := filepath.Base(dest) + ".envmgr-bak-"
	name := filepath.Base(backup)
	return samePath(filepath.Dir(backup), filepath.Dir(dest)) && len(name) > len(prefix) && sameName(name[:len(prefix)], prefix)
}
