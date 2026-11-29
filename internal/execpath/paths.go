package execpath

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

// pathOps are the path rules of one OS. The host uses path/filepath itself, so
// a lookup on this machine behaves exactly as filepath does; another OS (a
// simulated machine) uses the small copies below.
type pathOps struct {
	splitList func(string) []string
	isAbs     func(string) bool
	join      func(dir, name string) string
}

var hostOps = pathOps{
	splitList: filepath.SplitList,
	isAbs:     filepath.IsAbs,
	join:      func(dir, name string) string { return filepath.Join(dir, name) },
}

var unixOps = pathOps{
	splitList: func(list string) []string {
		if list == "" {
			return []string{}
		}
		return strings.Split(list, ":")
	},
	isAbs: func(p string) bool { return strings.HasPrefix(p, "/") },
	join:  func(dir, name string) string { return path.Join(dir, name) },
}

var windowsOps = pathOps{
	splitList: windowsSplitList,
	isAbs:     windowsIsAbs,
	join: func(dir, name string) string {
		return strings.TrimRight(dir, `\/`) + `\` + strings.TrimLeft(name, `\/`)
	},
}

func (s System) ops() pathOps {
	switch goos := s.goos(); {
	case goos == runtime.GOOS:
		return hostOps
	case goos == "windows":
		return windowsOps
	default:
		return unixOps
	}
}

// windowsSplitList splits a Windows PATH like filepath.SplitList does there:
// ';' separates entries except inside double quotes, and quotes are removed.
func windowsSplitList(list string) []string {
	if list == "" {
		return []string{}
	}
	var out []string
	start, quoted := 0, false
	for i := 0; i < len(list); i++ {
		switch list[i] {
		case '"':
			quoted = !quoted
		case ';':
			if !quoted {
				out = append(out, list[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, list[start:])
	for i, entry := range out {
		out[i] = strings.ReplaceAll(entry, `"`, "")
	}
	return out
}

// windowsIsAbs: a drive letter with a separator (C:\x) or a UNC path (\\host\share).
func windowsIsAbs(p string) bool {
	if len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && isSlash(p[2]) {
		return true
	}
	return len(p) >= 2 && isSlash(p[0]) && isSlash(p[1])
}

func isSlash(c byte) bool  { return c == '\\' || c == '/' }
func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
