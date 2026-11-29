package dotfiles

import (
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
	Home      string // what ~ means: a destination may not be it or above it
	Protected []Root // the repository, ENVMGR_HOME, the tools folder
}

// NewGuard protects the repository, envmgrHome (ENVMGR_HOME) and the tools
// folder. An empty repo or envmgrHome is left out.
func NewGuard(repo, home, envmgrHome, goos string, env func(string) string) Guard {
	g := Guard{Repo: repo, Home: home}
	for _, r := range []Root{
		{"the repository", repo},
		{"ENVMGR_HOME", envmgrHome},
		{"the envmgr tools folder", ToolsDir(home, goos, env)},
	} {
		if r.Path != "" {
			g.Protected = append(g.Protected, r)
		}
	}
	return g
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
func resolve(p string) (spot, error) {
	if !filepath.IsAbs(p) {
		return spot{}, fmt.Errorf("%s is not absolute", p)
	}
	cur := filepath.Clean(p)
	var rest []string
	for {
		_, err := os.Lstat(cur)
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
	real, err := finalPath(cur)
	if err != nil {
		return spot{}, fmt.Errorf("%s is a link that leads nowhere", cur)
	}
	if len(rest) > 0 {
		fi, err := os.Stat(real)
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
func within(child, parent spot) bool {
	if hasPrefix(split(child.String()), split(parent.String())) {
		return true
	}
	pfi, err := os.Stat(parent.real)
	if err != nil {
		return false
	}
	var between []string
	for a := child.real; ; {
		if fi, err := os.Stat(a); err == nil && os.SameFile(fi, pfi) {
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
	home, err := resolve(g.Home)
	if err != nil {
		return fmt.Errorf("home %s: %w", g.Home, err)
	}
	if within(home, d) {
		if within(d, home) {
			return errors.New("is your home folder")
		}
		return errors.New("contains your home folder")
	}
	for _, r := range g.Protected {
		rs, err := resolve(r.Path)
		if err != nil {
			return fmt.Errorf("%s (%s): %w", r.Name, r.Path, err)
		}
		switch {
		case within(d, rs) && within(rs, d):
			return fmt.Errorf("is %s", r.Name)
		case within(d, rs):
			return fmt.Errorf("is inside %s (%s)", r.Name, r.Path)
		case within(rs, d):
			return fmt.Errorf("contains %s (%s)", r.Name, r.Path)
		}
	}
	return nil
}

// checkSrc refuses a source that, with every link resolved, leaves the repository.
func (g Guard) checkSrc(src string) error {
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
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		return checkTreeLink(p, root, repo)
	})
}

func checkTreeLink(p, root string, repo spot) error {
	t, err := os.Readlink(p)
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
