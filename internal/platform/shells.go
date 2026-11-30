package platform

import (
	"strings"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// detectShells lists the shells installed on the machine by looking for their
// executables (fixed locations and PATH); nothing is started. It does not use
// shell.Detect, which always says PowerShell on Windows.
//
// Windows: Windows PowerShell 5.1, PowerShell 7 (pwsh) and Git Bash. The bash
// on PATH is never used there: C:\Windows\System32\bash.exe is the WSL
// launcher, so Git Bash is found at its install folder or next to git.exe.
// Elsewhere: bash, zsh, fish and pwsh, PATH first, then common folders. In WSL
// the Windows drive mounts (/mnt/<letter>/) and *.exe are skipped.
func detectShells(in inputs, wsl bool) []Shell {
	if in.goos == "windows" {
		return windowsShells(in)
	}
	return unixShells(in, wsl)
}

func windowsShells(in inputs) []Shell {
	var out []Shell
	add := func(kind shell.Kind, variant, path string) {
		if path != "" {
			out = append(out, Shell{Kind: kind, Variant: variant, Path: path})
		}
	}
	dirs := pathDirs(in, false)
	sysRoot := in.getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	add(shell.PowerShell, "windows-powershell",
		firstExecutable(in, winJoin(sysRoot, `System32\WindowsPowerShell\v1.0\powershell.exe`)))

	var pwsh []string
	if pf := in.getenv("ProgramFiles"); pf != "" {
		pwsh = append(pwsh, winJoin(pf, `PowerShell\7\pwsh.exe`))
	}
	pwsh = append(pwsh, inDirs(in, dirs, "pwsh.exe")...)
	add(shell.PowerShell, "pwsh", firstExecutable(in, pwsh...))

	var gitBash []string
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if v := in.getenv(env); v != "" {
			gitBash = append(gitBash, winJoin(v, `Git\bin\bash.exe`))
		}
	}
	if v := in.getenv("LOCALAPPDATA"); v != "" {
		gitBash = append(gitBash, winJoin(v, `Programs\Git\bin\bash.exe`))
	}
	for _, d := range dirs {
		if root, ok := gitRoot(d); ok && firstExecutable(in, winJoin(d, "git.exe")) != "" {
			gitBash = append(gitBash, winJoin(root, `bin\bash.exe`))
		}
	}
	add(shell.Bash, "git-bash", firstExecutable(in, gitBash...))
	return out
}

// gitRoot maps a folder holding Git for Windows' git.exe to the install root.
func gitRoot(dir string) (string, bool) {
	d := strings.TrimRight(dir, `\/`)
	low := strings.ToLower(d)
	for _, suffix := range []string{`\mingw64\bin`, `\cmd`, `\bin`} {
		if strings.HasSuffix(low, suffix) {
			return d[:len(d)-len(suffix)], true
		}
	}
	return "", false
}

func unixShells(in inputs, wsl bool) []Shell {
	dirs := pathDirs(in, wsl)
	fallback := []string{"/bin", "/usr/bin", "/usr/local/bin", "/opt/homebrew/bin"}
	var out []Shell
	for _, s := range []struct {
		name    string
		kind    shell.Kind
		variant string
	}{
		{"bash", shell.Bash, ""},
		{"zsh", shell.Zsh, ""},
		{"fish", shell.Fish, ""},
		{"pwsh", shell.PowerShell, "pwsh"},
	} {
		cands := append(inDirs(in, dirs, s.name), inDirs(in, fallback, s.name)...)
		if p := firstExecutable(in, cands...); p != "" {
			out = append(out, Shell{Kind: s.kind, Variant: s.variant, Path: p})
		}
	}
	return out
}

// pathDirs returns the absolute PATH entries, in order, without duplicates.
// In WSL the Windows drive mounts are dropped.
func pathDirs(in inputs, wsl bool) []string {
	sep := ":"
	if in.goos == "windows" {
		sep = ";"
	}
	seen := map[string]bool{}
	var out []string
	for _, d := range strings.Split(in.getenv("PATH"), sep) {
		d = strings.TrimSpace(d)
		if in.goos == "windows" {
			d = strings.Trim(d, `"`)
		}
		if !isAbs(in.goos, d) || (wsl && isWindowsMount(d)) {
			continue
		}
		key := d
		if in.goos == "windows" {
			key = strings.ToLower(strings.TrimRight(d, `\/`))
		}
		if !seen[key] {
			seen[key] = true
			out = append(out, d)
		}
	}
	return out
}

func isAbs(goos, p string) bool {
	if goos == "windows" {
		if strings.HasPrefix(p, `\\`) {
			return true
		}
		return len(p) >= 3 && isLetter(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
	}
	return strings.HasPrefix(p, "/")
}

// isWindowsMount reports a WSL drive mount such as /mnt/c or /mnt/c/Windows.
func isWindowsMount(p string) bool {
	rest, ok := strings.CutPrefix(p, "/mnt/")
	if !ok || rest == "" || !isLetter(rest[0]) {
		return false
	}
	return len(rest) == 1 || rest[1] == '/'
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func inDirs(in inputs, dirs []string, name string) []string {
	out := make([]string, 0, len(dirs))
	for _, d := range dirs {
		if in.goos == "windows" {
			out = append(out, winJoin(d, name))
		} else {
			out = append(out, strings.TrimRight(d, "/")+"/"+name)
		}
	}
	return out
}

func winJoin(dir, rest string) string { return strings.TrimRight(dir, `\/`) + `\` + rest }

// firstExecutable returns the first candidate that is an executable file:
// a regular file (on unix with an execute bit). On unix *.exe never counts.
func firstExecutable(in inputs, cands ...string) string {
	for _, c := range cands {
		if in.goos != "windows" && strings.HasSuffix(strings.ToLower(c), ".exe") {
			continue
		}
		fi, err := in.stat(c)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if in.goos != "windows" && fi.Mode().Perm()&0o111 == 0 {
			continue
		}
		return c
	}
	return ""
}
