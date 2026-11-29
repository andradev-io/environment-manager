package execpath

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The functions below are a verbatim copy of the lookup as it was in
// internal/secrets/environ.go before it moved here (only renamed with a
// legacy prefix). TestFindMatchesTheCodeItReplaced proves the move changed
// nothing on this OS. Do not edit them.

func legacyFindExecutable(env []string, name string) (string, bool) {
	pathValue, _ := legacyLookupEnv(env, "PATH")
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		if found, ok := legacyFirstExecutable(legacyExecutableCandidates(env, filepath.Join(dir, name))); ok {
			return found, true
		}
	}
	return "", false
}

func legacyFirstExecutable(candidates []string) (string, bool) {
	for _, candidate := range candidates {
		if legacyIsExecutableFile(candidate) {
			return candidate, true
		}
	}
	return "", false
}

func legacyExecutableCandidates(env []string, base string) []string {
	if runtime.GOOS != "windows" {
		return []string{base}
	}
	exts := legacyWindowsExecutableExts(env)
	candidates := make([]string, 0, len(exts))
	for _, ext := range exts {
		candidates = append(candidates, base+ext)
	}
	return candidates
}

func legacyWindowsExecutableExts(env []string) []string {
	pathExt, _ := legacyLookupEnv(env, "PATHEXT")
	var exts []string
	for _, ext := range strings.Split(strings.ToLower(pathExt), ";") {
		if (ext == ".com" || ext == ".exe") && !legacyContainsName(exts, ext) {
			exts = append(exts, ext)
		}
	}
	if len(exts) == 0 {
		return []string{".com", ".exe"}
	}
	return exts
}

func legacyIsExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0
}

func legacyEnvName(entry string) string {
	if entry == "" {
		return ""
	}
	end := strings.IndexByte(entry[1:], '=')
	if end < 0 {
		return entry
	}
	return entry[:end+1]
}

func legacyEnvValue(entry string) string {
	name := legacyEnvName(entry)
	if len(entry) <= len(name) {
		return ""
	}
	return entry[len(name)+1:]
}

func legacyLookupEnv(env []string, name string) (string, bool) {
	for i := len(env) - 1; i >= 0; i-- {
		if legacySameName(legacyEnvName(env[i]), name) {
			return legacyEnvValue(env[i]), true
		}
	}
	return "", false
}

func legacySameName(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func legacyContainsName(names []string, name string) bool {
	for _, n := range names {
		if legacySameName(n, name) {
			return true
		}
	}
	return false
}

// layout builds real folders, each holding a different mix of candidates
// for the name "tool", and returns them by label.
func layout(t *testing.T) map[string]string {
	t.Helper()
	root := t.TempDir()
	dirs := map[string]string{}
	mk := func(label string, files map[string]os.FileMode, subdirs ...string) {
		d := filepath.Join(root, label)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, mode := range files {
			p := filepath.Join(d, name)
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
		for _, s := range subdirs {
			if err := os.MkdirAll(filepath.Join(d, s), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		dirs[label] = d
	}
	mk("empty", nil)
	mk("cmd", map[string]os.FileMode{"tool.cmd": 0o755, "tool.bat": 0o755})
	mk("exe", map[string]os.FileMode{"tool.exe": 0o755})
	mk("com", map[string]os.FileMode{"tool.com": 0o755})
	mk("both", map[string]os.FileMode{"tool.com": 0o755, "tool.exe": 0o755})
	mk("bare", map[string]os.FileMode{"tool": 0o755})
	mk("noexec", map[string]os.FileMode{"tool": 0o644, "tool.exe": 0o644})
	mk("dirs", nil, "tool", "tool.exe", "tool.com")
	mk("upper", map[string]os.FileMode{"TOOL.EXE": 0o755})
	if runtime.GOOS != "windows" {
		d := filepath.Join(root, "links")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dirs["bare"], "tool"), filepath.Join(d, "tool")); err != nil {
			t.Fatal(err)
		}
		dirs["links"] = d
		d = filepath.Join(root, "dangling")
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(root, "nowhere"), filepath.Join(d, "tool")); err != nil {
			t.Fatal(err)
		}
		dirs["dangling"] = d
	}
	return dirs
}

// TestFindMatchesTheCodeItReplaced compares Find with the old secrets code on
// every folder and every ordered pair of folders, with PATH spelled several
// ways (relative and empty entries, quotes, a trailing separator, a second
// PATH entry, name case) and several PATHEXT values. It is kept small (a few
// thousand lookups): it runs beside timing-sensitive tests of other packages.
func TestFindMatchesTheCodeItReplaced(t *testing.T) {
	dirs := layout(t)
	labels := make([]string, 0, len(dirs))
	for l := range dirs {
		labels = append(labels, l)
	}
	sep := string(os.PathListSeparator)
	var paths []string
	for _, a := range labels {
		paths = append(paths, dirs[a])
		for _, b := range labels {
			paths = append(paths, dirs[a]+sep+dirs[b])
		}
		paths = append(paths,
			"relative"+sep+dirs[a],
			sep+sep+dirs[a],
			`"`+dirs[a]+`"`+sep+dirs["exe"],
			"."+sep+dirs[a],
			dirs[a]+string(filepath.Separator)+sep+dirs["bare"],
		)
	}
	paths = append(paths, "", "relative", sep)
	pathExts := []string{"", ".CMD;.BAT", ".EXE;.COM;.exe;;"}
	checked := 0
	for _, p := range paths {
		for _, ext := range pathExts {
			envs := [][]string{
				{"PATH=" + p, "PATHEXT=" + ext},
				{"PATH=" + dirs["exe"], "Path=" + p, "pathext=" + ext},
			}
			for _, env := range envs {
				for _, name := range []string{"tool", "missing", "TOOL"} {
					{
						wantPath, wantOK := legacyFindExecutable(env, name)
						gotPath, gotOK := Find(env, name)
						if gotPath != wantPath || gotOK != wantOK {
							t.Fatalf("env %q name %q: Find = %q, %v; old code = %q, %v", env, name, gotPath, gotOK, wantPath, wantOK)
						}
						checked++
					}
				}
			}
		}
	}
	t.Logf("%d lookups agree", checked)
}

func TestEnvHelpersMatchTheCodeTheyReplaced(t *testing.T) {
	entries := []string{"", "=", "A", "A=", "A=b", "=C:=C:\\x", "a=1=2", "Path=x", "PATH=y", "path=z", "==", "=A"}
	for _, e := range entries {
		if EnvName(e) != legacyEnvName(e) || envValue(e) != legacyEnvValue(e) {
			t.Errorf("entry %q: EnvName %q/%q value %q/%q", e, EnvName(e), legacyEnvName(e), envValue(e), legacyEnvValue(e))
		}
	}
	names := []string{"PATH", "Path", "path", "A", "a", "", "=C:", "GOPASS_DEBUG"}
	for _, a := range names {
		for _, b := range names {
			if SameName(a, b) != legacySameName(a, b) {
				t.Errorf("SameName(%q, %q) differs", a, b)
			}
		}
		if ContainsName(names[:3], a) != legacyContainsName(names[:3], a) {
			t.Errorf("ContainsName(%q) differs", a)
		}
		for i := range entries {
			env := append(append([]string{}, entries[:i]...), a+"=last")
			v1, ok1 := LookupEnv(env, a)
			v2, ok2 := legacyLookupEnv(env, a)
			if v1 != v2 || ok1 != ok2 {
				t.Errorf("LookupEnv(%q, %q) = %q,%v; old %q,%v", env, a, v1, ok1, v2, ok2)
			}
		}
	}
	for _, e := range entries {
		for _, n := range names {
			env := []string{e, "X=1", e}
			v1, ok1 := LookupEnv(env, n)
			v2, ok2 := legacyLookupEnv(env, n)
			if v1 != v2 || ok1 != ok2 {
				t.Error(fmt.Sprintf("LookupEnv(%q, %q) differs", env, n))
			}
		}
	}
}
