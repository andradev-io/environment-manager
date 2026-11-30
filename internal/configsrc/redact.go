package configsrc

import (
	"encoding/json"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Redacted replaces the API key wherever server-controlled text can carry it.
const Redacted = "[redacted]"

// withheldBody replaces a response body that still holds the key in a form
// redaction could not take out (or that holds a key too short to replace
// without mangling the text).
const withheldBody = "(response body withheld: it contained the API key)"

// minRedactRunes is the shortest key that is replaced inside text. A shorter
// key would match ordinary words; text holding one is withheld whole instead.
const minRedactRunes = 8

// keyForms are the spellings of key that a server or a URL can echo: as is,
// URL-encoded (query and path rules), JSON-escaped (with and without HTML
// escaping, with "\/"), and as the sanitiser leaves it.
func keyForms(key string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	add(key)
	add(url.QueryEscape(key))
	add(url.PathEscape(key))
	add(strings.ReplaceAll(url.QueryEscape(key), "+", "%20"))
	if b, err := json.Marshal(key); err == nil {
		j := strings.Trim(string(b), `"`)
		add(j)
		add(strings.ReplaceAll(j, "/", `\/`))
	}
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	if enc.Encode(key) == nil {
		add(strings.Trim(strings.TrimSpace(sb.String()), `"`))
	}
	add(sanitize(key))
	return out
}

// redactForms replaces every form of key in s (case-insensitively, so
// %2f/%2F and \u00XX in either case are caught). It changes nothing for an
// empty or short key.
func redactForms(s, key string) string {
	if utf8.RuneCountInString(key) < minRedactRunes {
		return s
	}
	forms := keyForms(key)
	// Longest first, so a longer encoding is not half-replaced by a shorter one.
	for i := 1; i < len(forms); i++ {
		for j := i; j > 0 && len(forms[j]) > len(forms[j-1]); j-- {
			forms[j], forms[j-1] = forms[j-1], forms[j]
		}
	}
	for _, f := range forms {
		if f == "" {
			continue
		}
		s = regexp.MustCompile(`(?i)`+regexp.QuoteMeta(f)).ReplaceAllString(s, Redacted)
	}
	return s
}

// leaksKey reports whether s still shows key, read as is, after percent
// decoding, after JSON unescaping, or both, ignoring case, white space and
// what the sanitiser drops (a server can wrap or split the key).
func leaksKey(s, key string) bool {
	k := squash(key)
	if k == "" {
		return false
	}
	for _, v := range []string{s, percentDecode(s), jsonUnescape(s), jsonUnescape(percentDecode(s)), percentDecode(jsonUnescape(s))} {
		if strings.Contains(squash(v), k) {
			return true
		}
	}
	return false
}

// squash is s sanitised, lower-cased and without white space.
func squash(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(sanitize(s)), ""))
}

// redactFragments replaces every run of at least minRedactRunes runes of s
// that is also part of key (ignoring case): a server that echoes only a
// piece of the key (a prefix, a name cut at '=', the key wrapped over two
// lines) does not show it either.
func redactFragments(s, key string) string {
	if utf8.RuneCountInString(key) < minRedactRunes {
		return s
	}
	k := strings.ToLower(key)
	rs := []rune(s)
	low := []rune(strings.ToLower(s))
	if len(low) != len(rs) { // a case mapping changed the length: compare as is
		low = rs
		k = key
	}
	var b strings.Builder
	for i := 0; i < len(rs); {
		n := 0
		for j := i + 1; j <= len(rs) && strings.Contains(k, string(low[i:j])); j++ {
			n = j - i
		}
		if n >= minRedactRunes {
			b.WriteString(Redacted)
			i += n
			continue
		}
		b.WriteRune(rs[i])
		i++
	}
	return b.String()
}

// redactText is server-controlled text with the key taken out; when it
// cannot be taken out, the whole text is replaced by withheld.
func redactText(s, key, withheld string) string {
	if key == "" {
		return s
	}
	s = redactFragments(redactForms(s, key), key)
	if leaksKey(s, key) {
		return withheld
	}
	return s
}

// safeBody is an error response body made safe to print: the key is
// redacted before sanitising and again after it (sanitising can join the
// key's pieces), before the length cap (so the cap cannot cut the key and
// leave a prefix), and a body that still shows it is withheld.
func safeBody(body []byte, key string) string {
	s := sanitize(redactForms(string(body), key))
	// Only the start is shown: bound the work on a large body, keeping
	// enough past the cap that a key across it is still seen whole.
	limit := maxSnippetRunes + 2*utf8.RuneCountInString(key) + 16
	cut := false
	if rs := []rune(s); len(rs) > limit {
		s, cut = string(rs[:limit]), true
	}
	s = redactText(s, key, withheldBody)
	if s == withheldBody {
		return s
	}
	if out := capRunes(s); out != s || !cut {
		return out
	}
	return s + "..."
}

// percentDecode decodes valid %XX escapes and '+' and keeps anything else.
func percentDecode(s string) string {
	if !strings.ContainsAny(s, "%+") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '+':
			b.WriteByte(' ')
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			b.WriteByte(unhex(s[i+1])<<4 | unhex(s[i+2]))
			i += 2
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// jsonUnescape decodes JSON string escapes anywhere in s and keeps anything
// it cannot decode.
func jsonUnescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		n := s[i+1]
		switch n {
		case '"', '\\', '/':
			b.WriteByte(n)
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'u':
			if i+5 < len(s) && isHex(s[i+2]) && isHex(s[i+3]) && isHex(s[i+4]) && isHex(s[i+5]) {
				r := rune(unhex(s[i+2]))<<12 | rune(unhex(s[i+3]))<<8 | rune(unhex(s[i+4]))<<4 | rune(unhex(s[i+5]))
				b.WriteRune(r)
				i += 5
				continue
			}
			b.WriteByte(c)
			continue
		default:
			b.WriteByte(c)
			continue
		}
		i++
	}
	return b.String()
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func unhex(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}

// redactErr returns err with the key taken out of its text. The result
// still unwraps to err (errors.Is/As keep working); only the text changes.
// known is text of envmgr's own (the request URL) ignored by the leak check,
// so a short key matching it does not hide a useful message.
func redactErr(err error, key, known, withheld string) error {
	if err == nil || key == "" {
		return err
	}
	msg := err.Error()
	red := redactFragments(redactForms(msg, key), key)
	check := red
	if known != "" {
		check = strings.ReplaceAll(check, known, "")
	}
	if leaksKey(check, key) {
		return &worded{msg: withheld, err: err}
	}
	if red == msg {
		return err
	}
	return &worded{msg: red, err: err}
}
