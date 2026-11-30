package platform

import (
	"errors"
	"io/fs"
	"strings"
)

// Paths read on Linux.
const (
	etcOSRelease    = "/etc/os-release"
	usrLibOSRelease = "/usr/lib/os-release"
	kernelOSRelease = "/proc/sys/kernel/osrelease"
)

// readDistro reads /etc/os-release, else /usr/lib/os-release (never merged).
// With neither readable the ID is "linux" and a warning says why.
func readDistro(readFile func(string) ([]byte, error)) (Distro, []string) {
	var warns []string
	for _, p := range []string{etcOSRelease, usrLibOSRelease} {
		data, err := readFile(p)
		if err == nil {
			return distroFrom(parseOSRelease(string(data))), warns
		}
		if !errors.Is(err, fs.ErrNotExist) {
			warns = append(warns, "cannot read "+p+": "+err.Error())
		}
	}
	warns = append(warns, "no os-release file ("+etcOSRelease+", "+usrLibOSRelease+"): distribution unknown")
	return Distro{ID: "linux"}, warns
}

func distroFrom(kv map[string]string) Distro {
	d := Distro{
		ID:        strings.ToLower(strings.TrimSpace(kv["ID"])),
		VersionID: strings.TrimSpace(kv["VERSION_ID"]),
	}
	if d.ID == "" {
		d.ID = "linux"
	}
	for _, like := range strings.Fields(kv["ID_LIKE"]) {
		d.IDLike = append(d.IDLike, strings.ToLower(like))
	}
	return d
}

// parseOSRelease parses os-release text as data, never as shell: KEY=value
// lines, values optionally in single or double quotes, backslash escapes.
// Comments, blank lines and malformed lines are skipped; the last assignment
// of a key wins.
func parseOSRelease(text string) map[string]string {
	kv := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		if !ok || !validKey(key) {
			continue
		}
		kv[key] = unquote(raw)
	}
	return kv
}

func validKey(k string) bool {
	if k == "" {
		return false
	}
	for _, r := range k {
		if !(r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// unquote applies the os-release quoting rules: single quotes are literal;
// inside double quotes a backslash escapes $ " \ and `; outside quotes a
// backslash escapes the next character. An unterminated quote keeps what was
// read.
func unquote(raw string) string {
	var b strings.Builder
	const (
		none = iota
		single
		double
	)
	state := none
	rs := []rune(raw)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch state {
		case single:
			if r == '\'' {
				state = none
			} else {
				b.WriteRune(r)
			}
		case double:
			switch {
			case r == '"':
				state = none
			case r == '\\' && i+1 < len(rs) && strings.ContainsRune("$\"\\`", rs[i+1]):
				i++
				b.WriteRune(rs[i])
			default:
				b.WriteRune(r)
			}
		default:
			switch {
			case r == '\'':
				state = single
			case r == '"':
				state = double
			case r == '\\' && i+1 < len(rs):
				i++
				b.WriteRune(rs[i])
			default:
				b.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// isWSL reports whether the Linux kernel release names Microsoft, in any case
// ("4.4.0-19041-Microsoft" on WSL1, "...-microsoft-standard-WSL2" on WSL2).
// A file that exists but cannot be read gives a warning.
func isWSL(readFile func(string) ([]byte, error)) (bool, []string) {
	data, err := readFile(kernelOSRelease)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, []string{"cannot read " + kernelOSRelease + ": " + err.Error()}
	}
	return strings.Contains(strings.ToLower(string(data)), "microsoft"), nil
}
