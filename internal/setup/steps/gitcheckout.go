package steps

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// checkout is what a folder's .git says, read from its files: no git process
// runs, because a repository's configuration may name programs to run
// (plan section 5, dotfiles: "Detection reads config and refs only").
type checkout struct {
	IsRepo  bool   // dir/.git is a folder
	GitFile bool   // dir/.git is a file (a worktree or submodule): not read
	Origin  string // remote "origin" url ("" = none found)
	HasHEAD bool   // HEAD names a commit or a branch that exists
}

const maxGitFile = 1 << 20

// readSmall reads a regular file of at most maxGitFile bytes. Anything else (a
// FIFO, whose open would wait for a writer; a device; a folder; a larger
// file) is an error and is not read. The file is opened without blocking and
// checked again once open, so a swap after the first check is caught too.
func readSmall(p string) ([]byte, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return nil, err
	}
	if err := smallRegular(p, fi); err != nil {
		return nil, err
	}
	f, err := openNoBlock(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	open, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if err := smallRegular(p, open); err != nil {
		return nil, err
	}
	if !os.SameFile(fi, open) {
		return nil, fmt.Errorf("%s changed while it was opened", p)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxGitFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxGitFile {
		return nil, fmt.Errorf("%s is larger than %d bytes", p, maxGitFile)
	}
	return b, nil
}

func smallRegular(p string, fi os.FileInfo) error {
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", p)
	}
	if fi.Size() > maxGitFile {
		return fmt.Errorf("%s is larger than %d bytes", p, maxGitFile)
	}
	return nil
}

var (
	hexID   = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	refName = regexp.MustCompile(`^refs/[A-Za-z0-9._/-]+$`)
)

// readCheckout reads dir/.git without running git.
func readCheckout(dir string) checkout {
	var c checkout
	gd := filepath.Join(dir, ".git")
	fi, err := os.Lstat(gd)
	if err != nil {
		return c
	}
	if !fi.IsDir() {
		c.GitFile = fi.Mode().IsRegular()
		return c
	}
	c.IsRepo = true
	if b, err := readSmall(filepath.Join(gd, "config")); err == nil {
		c.Origin = originURL(b)
	}
	c.HasHEAD = headResolves(gd)
	return c
}

// originURL returns the url of [remote "origin"] in a git config file. Only
// the simple syntax git itself writes is understood; include files are not
// followed (an origin found nowhere is "none", which never matches).
func originURL(b []byte) string {
	in := false
	url := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), maxGitFile)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				in = false
				continue
			}
			h := strings.TrimSpace(line[1:end])
			name, sub, _ := strings.Cut(h, " ")
			in = strings.EqualFold(name, "remote") && strings.TrimSpace(sub) == `"origin"`
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "url") {
			continue
		}
		url = configValue(strings.TrimSpace(v))
	}
	return url
}

// configValue reads a git config value: quotes removed, \" and \\ unescaped,
// an unquoted # or ; starts a comment.
func configValue(v string) string {
	var b strings.Builder
	quoted := false
	for i := 0; i < len(v); i++ {
		ch := v[i]
		switch {
		case ch == '"':
			quoted = !quoted
		case ch == '\\' && i+1 < len(v):
			i++
			switch v[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			default:
				b.WriteByte(v[i])
			}
		case !quoted && (ch == '#' || ch == ';'):
			return strings.TrimSpace(b.String())
		default:
			b.WriteByte(ch)
		}
	}
	return strings.TrimSpace(b.String())
}

// headResolves reports whether HEAD is a commit id or names a branch that has
// a commit (a loose ref or a packed one).
func headResolves(gd string) bool {
	b, err := readSmall(filepath.Join(gd, "HEAD"))
	if err != nil {
		return false
	}
	head := strings.TrimSpace(string(b))
	if hexID.MatchString(head) {
		return true
	}
	ref, ok := strings.CutPrefix(head, "ref:")
	if !ok {
		return false
	}
	ref = strings.TrimSpace(ref)
	if !refName.MatchString(ref) || strings.Contains(ref, "..") {
		return false
	}
	if b, err := readSmall(filepath.Join(gd, filepath.FromSlash(ref))); err == nil && hexID.MatchString(strings.TrimSpace(string(b))) {
		return true
	}
	packed, err := readSmall(filepath.Join(gd, "packed-refs"))
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(packed), "\n") {
		id, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if ok && name == ref && hexID.MatchString(id) {
			return true
		}
	}
	return false
}

// sameSource reports whether a checkout's origin is the requested source:
// equal text (a trailing slash aside), or the same folder for a local path.
func sameSource(origin, source string) bool {
	if origin == "" || source == "" {
		return false
	}
	a, b := strings.TrimRight(origin, "/\\"), strings.TrimRight(source, "/\\")
	if a == b {
		return true
	}
	if filepath.IsAbs(a) || filepath.IsAbs(b) {
		return samePath(absPath(a), absPath(b))
	}
	return false
}
