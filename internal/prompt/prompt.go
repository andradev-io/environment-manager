// Package prompt is plain line input for the setup wizard: terminal checks,
// one-line answers, confirmations and numbered menus that honour a context.
//
// Input is read from the *os.File itself, one byte at a time up to the
// newline, with no buffered reader in between, so an answer never swallows
// the input that a child process (sudo, git, gopass, a package manager)
// started after it should receive. See Reader for how a read is cancelled on
// each operating system. Hidden input (API keys) lives in secret*.go, owned
// separately.
//
// Everything this package prints that came from a caller (question text,
// menu labels, validation errors) is passed through Printable first.
package prompt

import (
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mattn/go-isatty"
)

// IsTerminal reports whether f is a terminal: a console or tty, or a Cygwin
// or MSYS pty (mintty, Git Bash). nil is not a terminal.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// IsCygwinTerminal reports whether f is a Cygwin or MSYS pty (mintty, Git
// Bash on Windows): line input works there, but the console API that hides
// typed characters does not.
func IsCygwinTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	return isatty.IsCygwinTerminal(f.Fd())
}

// Printable escapes control and format characters (escape sequences, carriage
// returns, newlines, the line and paragraph separators U+2028 and U+2029,
// bidirectional overrides...) and invalid UTF-8 in text that came from a
// file, a tool or a step, so that it cannot rewrite what the terminal shows.
// Other text is returned unchanged. It matches dotfiles.Printable, which this
// package does not import.
func Printable(s string) string {
	clean := true
	for _, r := range s {
		if r == utf8.RuneError || escaped(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r < 0x100 && unicode.IsControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		case escaped(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// escaped: control (Cc), format (Cf), line separator (Zl) and paragraph
// separator (Zp) characters.
func escaped(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// hasUnprintable reports whether s holds anything Printable would escape.
func hasUnprintable(s string) bool { return Printable(s) != s }
