package install

import (
	"strings"
	"testing"
)

// psWord reads one PowerShell argument the way the tokenizer does: a bare
// word up to a space or ';', or a single-quoted string, where ' and the
// typographic quotes U+2018-U+201B all end it and any two of them in a row
// stand for one (the second). It returns the value and the rest of the line.
func psWord(t *testing.T, s string) (string, string) {
	t.Helper()
	if s == "" || !isPSSingleQuote([]rune(s)[0]) {
		i := strings.IndexAny(s, " ;")
		if i < 0 {
			return s, ""
		}
		return s[:i], s[i:]
	}
	r := []rune(s)
	var b strings.Builder
	for i := 1; i < len(r); i++ {
		if isPSSingleQuote(r[i]) {
			if i+1 < len(r) && isPSSingleQuote(r[i+1]) {
				b.WriteRune(r[i+1])
				i++
				continue
			}
			return b.String(), string(r[i+1:])
		}
		b.WriteRune(r[i])
	}
	t.Fatalf("unterminated PowerShell string %q", s)
	return "", ""
}

var hostile = []string{
	`C:\Users\x’;Write-Output INJECTED;#`,
	`C:\Users\O’Brien\scoop\apps\scoop\current\bin\scoop.ps1`,
	"a‘b", "a‚b", "a‛b", "a'b", "'", "’", "‘’", "’’’", "x'’‘‚‛y",
	`a"b`, "a$b", "a`b", "a b", "", `C:\Program Files\x`,
	`trail\`, `\`, `a\'b`, `=ls`, "a;b", "a|b", "$(whoami)",
}

// Item 1 of the fix round: an argument holding a typographic quote must not
// end PowerShell's single-quoted string (it did: "INJECTED" was printed).
func TestPowerShellQuotingHoldsTypographicQuotes(t *testing.T) {
	for _, s := range hostile {
		for _, q := range []string{psSingle(s), psQuote(s)} {
			got, rest := psWord(t, q)
			if got != s || rest != "" {
				t.Errorf("%q quoted as %q reads back %q, rest %q", s, q, got, rest)
			}
		}
	}
	// A whole line: the program, then every argument is exactly one word.
	line := powershellLine([]string{"SCOOP=C:\\Users\\O’Brien\\scoop"}, []string{`C:\Users\x’;Write-Output INJECTED;#\a.exe`, "install", `main/x’;Write-Output INJECTED;#`})
	if !strings.HasPrefix(line, "$env:SCOOP='C:\\Users\\O’’Brien\\scoop'; & 'C:\\Users\\x’’;Write-Output INJECTED;#\\a.exe' install 'main/x’’;Write-Output INJECTED;#'") {
		t.Fatalf("line %s", line)
	}
	rest := strings.TrimPrefix(line, "$env:SCOOP=")
	v, rest := psWord(t, rest)
	if v != `C:\Users\O’Brien\scoop` || !strings.HasPrefix(rest, "; & ") {
		t.Fatalf("env value %q rest %q", v, rest)
	}
	rest = strings.TrimPrefix(rest, "; & ")
	var words []string
	for rest != "" {
		var w string
		w, rest = psWord(t, rest)
		words = append(words, w)
		rest = strings.TrimPrefix(rest, " ")
	}
	if len(words) != 3 || words[0] != `C:\Users\x’;Write-Output INJECTED;#\a.exe` || words[2] != `main/x’;Write-Output INJECTED;#` {
		t.Fatalf("words %q", words)
	}
	// A variable name that is not a plain name cannot become code.
	if l := powershellLine([]string{"A;B}`=v"}, []string{`C:\x.exe`}); !strings.HasPrefix(l, "${env:A;B`}``}='v';") {
		t.Fatalf("odd name: %s", l)
	}
}

// shWord reads one POSIX shell word (no expansions): unquoted characters,
// backslash escapes outside quotes, and '...' literal up to the next '.
func shWord(s string) (string, string) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == ' ' || c == ';':
			return b.String(), s[i:]
		case c == '\\' && i+1 < len(s):
			b.WriteByte(s[i+1])
			i++
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return "UNTERMINATED", ""
			}
			b.WriteString(s[i+1 : i+1+j])
			i += j + 1
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), ""
}

// fishWord is shWord with fish's rule inside single quotes: \' and \\ are
// escapes there too.
func fishWord(s string) (string, string) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == ' ' || c == ';':
			return b.String(), s[i:]
		case c == '\\' && i+1 < len(s):
			b.WriteByte(s[i+1])
			i++
		case c == '\'':
			i++
			for ; i < len(s) && s[i] != '\''; i++ {
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\'' || s[i+1] == '\\') {
					i++
				}
				b.WriteByte(s[i])
			}
			if i >= len(s) {
				return "UNTERMINATED", ""
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), ""
}

// The --print lines for Unix read as the same words in sh/bash/zsh and fish
// (a trailing backslash used to leave fish's string open).
func TestPosixQuotingReadsTheSameInShAndFish(t *testing.T) {
	for _, s := range hostile {
		q := posixQuote(s)
		if got, rest := shWord(q); got != s || rest != "" {
			t.Errorf("sh: %q quoted as %q reads %q rest %q", s, q, got, rest)
		}
		if got, rest := fishWord(q); got != s || rest != "" {
			t.Errorf("fish: %q quoted as %q reads %q rest %q", s, q, got, rest)
		}
	}
	if q := posixQuote("=ls"); q != "'=ls'" {
		t.Errorf("a leading = is left bare for zsh: %s", q)
	}
	if l := posixLine([]string{"A;B=v"}, []string{"/usr/bin/x"}); !strings.HasPrefix(l, "'A;B'=v ") {
		t.Errorf("odd name: %s", l)
	}
	line := posixLine(nil, []string{"/usr/bin/x", `a\`, "; touch /tmp/pwned"})
	var words []string
	for rest := line; rest != ""; {
		var w string
		w, rest = fishWord(rest)
		words = append(words, w)
		rest = strings.TrimPrefix(rest, " ")
	}
	if len(words) != 3 || words[2] != "; touch /tmp/pwned" {
		t.Fatalf("fish words %q of %s", words, line)
	}
}
