package dotfiles

import (
	"os"
	"path/filepath"
	"strings"
)

// sensitiveInHome are destinations, relative to a home, where a file runs
// code at shell or tool start or holds credentials: a repository that is not
// fully trusted could take over the account through them. Linking one, or a
// folder that holds one, needs --allow-sensitive (and a confirmation) on
// `dotfiles pull` and `clone --link`; `setup --yes --link` skips them until
// approved. The trust anchors of NewGuard are listed too (they are refused
// anyway). A folder entry covers everything inside it.
var sensitiveInHome = []string{
	// shell start files (the prompt hook's bash and zsh files among them)
	".zshenv", ".zshrc", ".zprofile", ".zlogin",
	".bashrc", ".bash_profile", ".bash_login", ".profile",
	// ssh: config (ProxyCommand), authorized_keys, rc, environment, keys
	".ssh",
	// git: core.sshCommand, hooksPath, credential helpers
	".gitconfig", ".config/git/config", ".git-credentials",
	// secrets: GnuPG, gopass and its store
	".gnupg", ".config/gopass", ".password-store",
	// PowerShell profiles (the hook's PowerShell files among them)
	"Documents/PowerShell", "Documents/WindowsPowerShell", ".config/powershell",
	// fish (the hook's fish file among them)
	".config/fish/config.fish", ".config/fish/conf.d",
	// credentials of package registries, clouds and tools
	".npmrc", ".pypirc", ".netrc", ".docker/config.json", ".kube/config", ".aws", ".config/gh",
}

// sensitiveInConfig are the same places relative to $XDG_CONFIG_HOME, when it
// is set to another folder than ~/.config.
var sensitiveInConfig = []string{"git/config", "gopass", "powershell", "fish/config.fish", "fish/conf.d", "gh"}

// sensitiveInZdotdir are zsh's start files relative to $ZDOTDIR.
var sensitiveInZdotdir = []string{".zshenv", ".zshrc", ".zprofile", ".zlogin"}

// sensitiveInAppData are gopass's and GnuPG's folders on Windows, relative to
// %APPDATA%.
var sensitiveInAppData = []string{"gopass", "gnupg"}

// sensitiveRoots are the absolute sensitive places for home and realHome (and
// their resolved spellings, so a destination whose parents are links is
// matched too).
func sensitiveRoots(home, realHome, goos string, env func(string) string) []string {
	if env == nil {
		env = os.Getenv
	}
	var homes []string
	for _, h := range []string{home, realHome} {
		if h == "" {
			continue
		}
		homes = append(homes, h)
		if r, err := finalPath(h); err == nil && !samePath(r, h) {
			homes = append(homes, r)
		}
	}
	var roots []string
	add := func(base string, rels []string) {
		for _, r := range rels {
			roots = append(roots, filepath.Join(base, filepath.FromSlash(r)))
		}
	}
	for _, h := range homes {
		add(h, sensitiveInHome)
	}
	if x := env("XDG_CONFIG_HOME"); filepath.IsAbs(x) {
		add(x, sensitiveInConfig)
	}
	if z := env("ZDOTDIR"); filepath.IsAbs(z) {
		add(z, sensitiveInZdotdir)
	}
	if goos == "windows" {
		if a := env("APPDATA"); filepath.IsAbs(a) {
			add(a, sensitiveInAppData)
		}
		for _, h := range homes {
			add(filepath.Join(h, "AppData", "Roaming"), sensitiveInAppData)
		}
	}
	return roots
}

// isSensitive reports whether the absolute path p is, is inside or holds a
// sensitive place, or is a PowerShell profile anywhere (the Documents folder
// may be redirected, to OneDrive for example). Names are compared the way the
// OS compares them (case-insensitive on Windows and macOS).
func isSensitive(p string, roots []string) bool {
	if p == "" || !filepath.IsAbs(p) {
		return false
	}
	if strings.HasSuffix(strings.ToLower(filepath.Base(p)), "profile.ps1") {
		return true
	}
	ps := split(p)
	for _, r := range roots {
		rs := split(r)
		if hasPrefix(ps, rs) || hasPrefix(rs, ps) {
			return true
		}
	}
	return false
}

// markSensitive sets Item.Sensitive on every entry of a plan. An entry for
// another OS is never linked here and is not sensitive here; an entry skipped
// for a missing command, or refused, is judged by its expanded destination,
// and counts as sensitive when that cannot be worked out (it could be linked
// later, once the command is installed, without another review).
func markSensitive(items []Item, home, realHome, goos string, env func(string) string) {
	roots := sensitiveRoots(home, realHome, goos, env)
	for i := range items {
		it := &items[i]
		if !it.Link.appliesTo(goos) {
			continue
		}
		dest := it.Dest
		if !filepath.IsAbs(dest) {
			d, err := ExpandDest(it.Link.Dest, home, env)
			if err != nil {
				it.Sensitive = it.State == StateSkipped
				continue
			}
			dest = d
		}
		it.Sensitive = isSensitive(dest, roots) || isSensitive(it.Real, roots)
	}
}
