package dotfiles

import (
	"strings"
	"testing"
)

// RedactSource must fail closed: whatever the form, a credential never
// survives, and plain paths and scp-style sources stay readable.
func TestRedactSourceHidesCredentials(t *testing.T) {
	const tok = "TOK123secret"
	cases := []string{
		"https://" + tok + "@github.com/a/b.git",
		"https://user:" + tok + "@github.com/a/b.git",
		"https://" + tok + "@github.com/a/b%zz.git",
		"https://" + tok + "@github.com:abc/a",
		" https://" + tok + "@github.com/a/b.git",
		"https://" + tok + "@github.com/a/b.git\n",
		"\thttps://" + tok + "@github.com/a/b.git ",
		"git+https://" + tok + "@h/a",
		"https://" + tok + "@/p",
		"https:" + tok + "@h/a",
		"HTTPS://" + tok + "@h/a",
		"https://user:pa@" + tok + "@host/a",
		"https://user:" + tok + "@ss@host/a",
		"ssh://git:" + tok + "@github.com/a/b.git",
		"ssh://" + tok + ":x@github.com/a/b.git",
		"https://github.com/a/b.git?token=" + tok,
		"https://github.com/a/b.git?x=1&private_token=" + tok,
		"https://github.com/a/b.git?" + tok,
		"https://github.com/a/b.git#" + tok,
		"https://h/a?access_token=" + tok + "#frag",
		"origin::https://" + tok + "@h/a",
		"ext::ssh -i k me:" + tok + "@host",
		"git:" + tok + "@github.com:me/repo.git",
		"me:" + tok + "@github.com:me/repo.git",
		"ftp://" + tok + "@h/a",
		"file://" + tok + "@h/a",
		"https://" + strings.ToLower(tok) + "@h\\a",
	}
	for _, in := range cases {
		got := RedactSource(in)
		if strings.Contains(strings.ToLower(got), strings.ToLower(tok)) {
			t.Errorf("RedactSource(%q) = %q: the token survived", in, got)
		}
	}
}

func TestRedactSourceKeepsReadableForms(t *testing.T) {
	same := []string{
		"git@github.com:me/repo.git",
		"github.com:me/repo.git",
		"https://github.com/me/repo.git",
		"ssh://git@github.com/me/repo.git",
		"/home/me@corp/dotfiles",
		"./dot@files",
		"../a@b/c",
		`C:\Users\me@corp\dotfiles`,
		`C:/Users/me@corp/dotfiles`,
		`\\server\share\me@corp\dotfiles`,
		"dotfiles",
		"",
	}
	for _, in := range same {
		if got := RedactSource(in); got != in {
			t.Errorf("RedactSource(%q) = %q, want it unchanged", in, got)
		}
	}
	for in, want := range map[string]string{
		"https://TOK@github.com/a/b.git":     "https://***@github.com/a/b.git",
		"https://u:p@github.com/a/b.git":     "https://***@github.com/a/b.git",
		"https://h/a.git?token=T&ref=main#x": "https://h/a.git?token=***&ref=***#***",
		"git:pw@github.com:me/repo.git":      "***@github.com:me/repo.git",
	} {
		if got := RedactSource(in); got != want {
			t.Errorf("RedactSource(%q) = %q, want %q", in, got, want)
		}
	}
}
