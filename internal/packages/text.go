package packages

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/packages/pkgid"
)

// Safe returns s when it is safe for a terminal (pkgid.CheckText: one line,
// no control, format, bidi, separator or private-use character, valid
// UTF-8), else s quoted with Go escapes. Every text this package puts in a
// note, a warning or an error that came from a file, a catalog, the machine
// or the environment goes through it.
func Safe(s string) string {
	if !strings.ContainsRune(s, utf8.RuneError) && pkgid.CheckText(s, utf8.RuneCountInString(s)) == nil {
		return s
	}
	return strconv.Quote(s)
}

// osText is an OS error's text without the path it repeats (the caller's
// message names the path, through Safe), with every character that does not
// show as itself escaped.
func osText(err error) string {
	var pe *fs.PathError
	var le *os.LinkError
	switch {
	case errors.As(err, &pe):
		err = pe.Err
	case errors.As(err, &le):
		err = le.Err
	}
	if err == nil {
		return "unknown error"
	}
	var b strings.Builder
	for _, r := range err.Error() {
		if unicode.IsPrint(r) {
			b.WriteRune(r)
			continue
		}
		q := strconv.QuoteRune(r)
		b.WriteString(q[1 : len(q)-1])
	}
	return b.String()
}

// pathError is an error about a path whose text is safe for a terminal;
// Unwrap gives the cause (errors.Is finds fs.ErrNotExist and the like).
type pathError struct {
	msg   string
	cause error
}

func (e *pathError) Error() string { return e.msg }
func (e *pathError) Unwrap() error { return e.cause }

// fileErr returns "<what> <path>: <cause without its path>".
func fileErr(what, path string, cause error) error {
	return &pathError{msg: fmt.Sprintf("%s %s: %s", what, Safe(path), osText(cause)), cause: cause}
}

const maxQuoted = 64

// quote returns s quoted with Go escapes, shortened when long.
func quote(s string) string {
	if len(s) <= maxQuoted {
		return strconv.Quote(s)
	}
	return strconv.Quote(s[:maxQuoted]) + fmt.Sprintf("... (%d bytes)", len(s))
}
