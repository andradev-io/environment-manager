package pkgid

import (
	"fmt"
	"regexp"
	"strings"
)

// MaxIDLen is the longest package id for every manager except flatpak.
const MaxIDLen = 128

// MaxFlatpakIDLen is the longest flatpak application id.
const MaxFlatpakIDLen = 255

// forbidden lists the characters no id may contain unless its manager's rule
// allows it (section 4.2). The per-manager patterns exclude them too; this
// list exists so that the error names the character.
const forbidden = "/\\:=#@%!^&|<>*?[]{}();$'\"`,~"

// idRule is the closed rule for one manager's ids.
type idRule struct {
	max int
	// underscoreFirst allows '_' as the first character (nix only).
	underscoreFirst bool
	// allowAt allows '@' after the first character (pacman, brew).
	allowAt bool
	re      *regexp.Regexp
	shape   string // what re accepts, for the error message
	// refuse returns a reason when an id that matches re is still refused
	// (special forms of that manager), or "".
	refuse func(id string) string
}

var idRules = map[Manager]idRule{
	Apt: {
		max:    MaxIDLen,
		re:     regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]+$`),
		shape:  "apt ids are at least 2 characters of lower-case letters, digits, '+', '.' and '-'",
		refuse: refuseApt,
	},
	Dnf: {
		max:   MaxIDLen,
		re:    regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`),
		shape: "dnf ids use letters, digits, '.', '_', '+' and '-'",
		refuse: func(id string) string {
			return refuseSuffix(id, "a local package file", ".rpm")
		},
	},
	Pacman: {
		max:     MaxIDLen,
		allowAt: true,
		re:      regexp.MustCompile(`^[a-z0-9][a-z0-9@._+-]*$`),
		shape:   "pacman ids use lower-case letters, digits, '@', '.', '_', '+' and '-'",
		refuse: func(id string) string {
			if strings.Contains(strings.ToLower(id), ".pkg.tar") {
				return "a .pkg.tar name is a package file, not a repository package"
			}
			return ""
		},
	},
	Brew:     brewRule("brew"),
	BrewCask: brewRule("brew-cask"),
	Winget: {
		max:   MaxIDLen,
		re:    regexp.MustCompile(`^[A-Za-z0-9_+-]+(\.[A-Za-z0-9_+-]+){1,7}$`),
		shape: "winget ids are 2 to 8 dot-separated parts of letters, digits, '_', '+' and '-' (Publisher.Package); Store ids are not supported",
	},
	Scoop: {
		max:   MaxIDLen,
		re:    regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`),
		shape: "scoop ids use letters, digits, '.', '_', '+' and '-'; the bucket is a separate field",
		refuse: func(id string) string {
			return refuseSuffix(id, "a local manifest file", ".json")
		},
	},
	Choco: {
		max:    MaxIDLen,
		re:     regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`),
		shape:  "choco ids use letters, digits, '.', '_' and '-'",
		refuse: refuseChoco,
	},
	Nix: {
		max:             MaxIDLen,
		underscoreFirst: true,
		re:              regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_+-]*(\.[A-Za-z_0-9][A-Za-z0-9_+-]*)*$`),
		shape:           "nix ids are nixpkgs attribute paths: dot-separated parts of letters, digits, '_', '+' and '-', starting with a letter or '_' (envmgr adds \"nixpkgs#\" itself)",
	},
	Flatpak: {
		max:   MaxFlatpakIDLen,
		re:    regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*(\.[A-Za-z_][A-Za-z0-9_-]*){2,}$`),
		shape: "flatpak ids are full application ids of 3 or more dot-separated parts (org.example.App), each starting with a letter or '_'",
		refuse: func(id string) string {
			return refuseSuffix(id, "a flatpak bundle or reference file", ".flatpakref", ".flatpakrepo", ".flatpak")
		},
	},
}

func brewRule(name string) idRule {
	return idRule{
		max:     MaxIDLen,
		allowAt: true,
		re:      regexp.MustCompile(`^[a-z0-9][a-z0-9@._+-]*$`),
		shape:   name + " ids use lower-case letters, digits, '@', '.', '_', '+' and '-' (no tap prefix)",
		refuse:  refuseBrew,
	}
}

// refuseApt rejects apt-get's action suffixes. A trailing '-' asks apt-get to
// remove the package. A trailing '+' is the "install" suffix: when no package
// has the exact name, apt-get strips it and installs another package. Which
// one applies depends on the machine's package index, so both are refused.
func refuseApt(id string) string {
	switch id[len(id)-1] {
	case '-':
		return "a trailing '-' makes apt-get remove the package"
	case '+':
		return "a trailing '+' is an apt-get action suffix: without an exact match apt-get installs the name without it"
	}
	return ""
}

// refuseBrew rejects formula and cask files and bottle archives, which brew
// reads from the current directory instead of its repositories.
func refuseBrew(id string) string {
	if strings.Contains(strings.ToLower(id), ".bottle.") {
		return "a bottle name is a local archive, not a formula"
	}
	return refuseSuffix(id, "a local file", ".rb", ".json", ".tar.gz", ".tgz")
}

// refuseChoco rejects "all" (every package of a source) and the files choco
// reads as package lists or local packages.
func refuseChoco(id string) string {
	if strings.EqualFold(id, "all") {
		return `"all" makes choco install every package of the source`
	}
	return refuseSuffix(id, "a local package or package list file", ".config", ".nupkg", ".nuspec")
}

// refuseSuffix returns a reason when id ends with one of the suffixes, ASCII
// case-insensitively (managers on Windows and macOS file systems ignore case).
func refuseSuffix(id, what string, suffixes ...string) string {
	for _, suf := range suffixes {
		if len(id) >= len(suf) && strings.EqualFold(id[len(id)-len(suf):], suf) {
			return fmt.Sprintf("the %s suffix names %s", suf, what)
		}
	}
	return ""
}

// CheckID validates a package id for manager m. It checks the form only; the
// deny list is separate (Denied). An unknown or reserved manager is an error.
func CheckID(m Manager, id string) error {
	rule, ok := idRules[m]
	if !ok {
		what := "package manager"
		if reason, isReserved := reserved[m]; isReserved {
			return invalid(what, string(m), reason)
		}
		return invalid(what, string(m), "unknown manager")
	}
	what := string(m) + " id"
	if reason := commonIDReason(rule, id); reason != "" {
		return invalid(what, id, reason)
	}
	if !rule.re.MatchString(id) {
		return invalid(what, id, rule.shape)
	}
	if rule.refuse != nil {
		if reason := rule.refuse(id); reason != "" {
			return invalid(what, id, reason)
		}
	}
	return nil
}

// commonIDReason applies the rules shared by every manager (section 4.2,
// "All"), so that the error names the exact problem.
func commonIDReason(rule idRule, id string) string {
	if id == "" {
		return "empty"
	}
	if len(id) > rule.max {
		return fmt.Sprintf("longer than %d bytes", rule.max)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 0x80:
			return "only ASCII is allowed"
		case c < 0x20 || c == 0x7f:
			return "contains a control character"
		case c == ' ':
			return "contains a space"
		}
	}
	first := id[0]
	switch {
	case first == '-':
		return "starts with '-', which a command reads as an option"
	case isASCIIAlnum(first):
	case first == '_' && rule.underscoreFirst:
	default:
		return "must start with a letter or digit"
	}
	if strings.Contains(id, "..") {
		return `contains ".."`
	}
	for i := 0; i < len(forbidden); i++ {
		c := forbidden[i]
		if c == '@' && rule.allowAt {
			continue
		}
		if strings.IndexByte(id, c) >= 0 {
			return fmt.Sprintf("contains %q", c)
		}
	}
	if id[len(id)-1] == '.' {
		return "ends with '.'"
	}
	return ""
}

func isASCIIAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}
