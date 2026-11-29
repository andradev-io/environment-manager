// Package out holds the output helpers shared by the `envmgr secrets`
// subcommands: every line goes to stderr with the "envmgr: " prefix, and
// text that may come from elsewhere (gopass output, secret names from a
// synced store, file names, error details) is escaped first so it cannot
// drive the terminal or forge lines.
package out

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/andradev-io/environment-manager/internal/profile"
	"github.com/andradev-io/environment-manager/internal/secretcheck"
)

// Clean returns s with every control, format or otherwise unprintable
// character shown escaped (\n, \x1b, \\u202e, ...). Printable text, spaces
// included, is unchanged.
func Clean(s string) string {
	if strings.IndexFunc(s, unsafeRune) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			fmt.Fprintf(&b, `\x%02x`, r)
		case unsafeRune(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func unsafeRune(r rune) bool {
	if r == ' ' {
		return false
	}
	return r == unicode.ReplacementChar || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || !unicode.IsPrint(r)
}

// Err is the escaped message of err ("" for nil).
func Err(err error) string {
	if err == nil {
		return ""
	}
	return Clean(err.Error())
}

// Describe names a reference the way `envmgr secrets ref` does, with the
// path and field quoted (and so escaped): gopass "work/db" field "user".
func Describe(r profile.SecretRef) string {
	provider := Clean(string(r.Provider))
	if r.Field == "" {
		return fmt.Sprintf("%s %q", provider, r.Path)
	}
	return fmt.Sprintf("%s %q field %q", provider, r.Path, r.Field)
}

// Line writes one "envmgr: " line. The caller escapes untrusted arguments.
func Line(w io.Writer, format string, a ...any) {
	fmt.Fprintf(w, "envmgr: "+format+"\n", a...)
}

// Status writes what is known about gopass and its store, and for a state
// other than Ready the hint saying what to do.
func Status(w io.Writer, s secretcheck.StoreStatus) {
	found := "gopass"
	if s.Version != "" {
		found += " " + Clean(s.Version)
	}
	if s.Executable != "" {
		found += " at " + Clean(s.Executable)
	}
	if s.State == secretcheck.Ready {
		Line(w, "%s", found)
		Line(w, "store: ready, %s", Plural(s.Secrets, "secret"))
		return
	}
	if s.State == secretcheck.NotInstalled {
		Line(w, "gopass: not installed")
	} else {
		Line(w, "%s: %s", found, s.State)
	}
	Line(w, "%s", Clean(secretcheck.Hint(s)))
}

// Plural is n and the noun, with an "s" unless n is 1.
func Plural(n int, noun string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
