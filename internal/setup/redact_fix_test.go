package setup

import (
	"strings"
	"testing"
)

func TestFormatCommandHidesEveryCredentialForm(t *testing.T) {
	cases := []struct {
		arg    string
		secret string
		keep   string
	}{
		{"https://user:tok3n@github.com/me/dots.git", "tok3n", "github.com/me/dots.git"},
		{"https://tok3n@github.com/me/dots.git", "tok3n", "github.com/me/dots.git"},
		{"https://github.com/me/dots.git?token=tok3n", "tok3n", "?token=***"},
		{"https://github.com/me/dots.git?a=1&access_token=tok3n#frag", "tok3n", "access_token=***"},
		{"https://github.com/me/dots.git#tok3n", "tok3n", "github.com/me/dots.git"},
		{"user:tok3n@github.com:me/dots.git", "tok3n", "@github.com:me/dots.git"},
		{"ssh://git:tok3n@host:22/r.git", "tok3n", "host:22/r.git"},
		{"--dotfiles=https://user:tok3n@github.com/me/dots.git", "tok3n", "--dotfiles=https://***@github.com"},
		{"--dotfiles=https://github.com/me/dots.git?token=tok3n", "tok3n", "--dotfiles=https://github.com/me/dots.git?token=***"},
		{"--dotfiles=user:tok3n@github.com:me/dots.git", "tok3n", "--dotfiles=***@github.com:me/dots.git"},
		{"-s=user:tok3n@host:p", "tok3n", "-s=***@host:p"},
	}
	for _, goos := range []string{"linux", "windows"} {
		for _, c := range cases {
			got := FormatCommand(goos, []string{"envmgr", "setup", c.arg})
			if strings.Contains(got, c.secret) || !strings.Contains(got, c.keep) {
				t.Errorf("%s: FormatCommand(%q) = %q (want %q kept, the secret hidden)", goos, c.arg, got, c.keep)
			}
			if r := RedactURL("clone " + c.arg + " now"); strings.Contains(r, c.secret) {
				t.Errorf("RedactURL(%q) = %q", c.arg, r)
			}
		}
	}
	// Left readable: sources without a secret, and paths.
	for _, a := range []string{"git@github.com:me/dots.git", "ssh://git@host/r.git", "/home/me@corp/dots", "--home=/tmp/x"} {
		if got := RedactURL(a); got != a {
			t.Errorf("RedactURL(%q) = %q, want it unchanged", a, got)
		}
	}
}
