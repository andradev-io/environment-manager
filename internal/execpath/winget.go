package execpath

import "io/fs"

// wingetAliasRel is where Windows puts winget's app execution alias, relative
// to %LOCALAPPDATA%.
const wingetAliasRel = `Microsoft\WindowsApps\winget.exe`

// WingetAliasPath returns winget's fixed alias path,
// %LOCALAPPDATA%\Microsoft\WindowsApps\winget.exe, with LOCALAPPDATA read from
// env. It is "" on another OS or when LOCALAPPDATA is unset or not absolute.
func (s System) WingetAliasPath(env []string) string {
	if s.goos() != "windows" {
		return ""
	}
	local, _ := s.LookupEnv(env, "LOCALAPPDATA")
	if local == "" || !s.IsAbs(local) {
		return ""
	}
	return s.Join(local, wingetAliasRel)
}

// WingetAlias reports winget at its fixed alias path (WingetAliasPath). There
// winget is an app execution alias, a reparse point that Go (1.23 and later)
// reports as an irregular file of size 0, so Find never accepts it. This is
// the only place where such a file counts, and only at this one path: the
// other aliases in WindowsApps (the python Store stubs, for example) still do
// not. A regular file at that path counts as Find would count it.
func (s System) WingetAlias(env []string) (string, bool) {
	p := s.WingetAliasPath(env)
	if p == "" {
		return "", false
	}
	if s.IsExecutable(p) {
		return p, true
	}
	info, err := s.stat(p)
	if err != nil || info.Mode().Type() != fs.ModeIrregular || info.Size() != 0 {
		return "", false
	}
	return p, true
}
