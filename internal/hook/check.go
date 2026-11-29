package hook

import (
	"errors"
	"fmt"
	"strings"

	"github.com/andradev-io/environment-manager/internal/shell"
)

// ErrDamaged and ErrUnsupportedEncoding mark a profile file that install and
// uninstall leave alone (Change.Refused); match them with errors.Is.
var (
	ErrDamaged             = errors.New("damaged envmgr hook block")
	ErrUnsupportedEncoding = errors.New("unsupported encoding")
)

// DamagedError says which line of a profile file has an unbalanced marker.
type DamagedError struct {
	Line   int    // 1-based line of the offending marker
	Reason string // what is wrong with it
}

func (e *DamagedError) Error() string {
	return fmt.Sprintf("line %d: %s", e.Line, e.Reason)
}

func (e *DamagedError) Unwrap() error { return ErrDamaged }

// EncodingError says why a profile file's bytes are not treated as text.
type EncodingError struct {
	Encoding string // e.g. "UTF-16 (little endian)"
}

func (e *EncodingError) Error() string {
	return "the file is " + e.Encoding + "; envmgr only edits UTF-8 or ANSI text files"
}

func (e *EncodingError) Unwrap() error { return ErrUnsupportedEncoding }

// checkContent reports why content must not be edited, or nil.
func checkContent(content string) error {
	if err := checkEncoding(content); err != nil {
		return err
	}
	return checkMarkers(content)
}

// checkEncoding refuses UTF-16/UTF-32 content (Windows PowerShell 5.1
// redirection writes UTF-16 with a byte order mark): appending ASCII to it
// would corrupt the file. A NUL byte never occurs in a text profile, so it
// also catches UTF-16 without a byte order mark.
func checkEncoding(content string) error {
	switch {
	case strings.HasPrefix(content, "\xff\xfe"):
		return &EncodingError{Encoding: "UTF-16 (little endian)"}
	case strings.HasPrefix(content, "\xfe\xff"):
		return &EncodingError{Encoding: "UTF-16 (big endian)"}
	case strings.IndexByte(content, 0) >= 0:
		return &EncodingError{Encoding: "not plain text (it contains NUL bytes, e.g. UTF-16 without a byte order mark)"}
	}
	return nil
}

// checkMarkers requires every begin marker to be followed by its own end
// marker before the next begin marker, and every end marker to close a begin
// marker. Otherwise the block's extent is a guess, and a guess can delete the
// user's own lines.
func checkMarkers(content string) error {
	open := -1 // offset of the begin marker waiting for its end marker
	for pos := 0; ; {
		b := strings.Index(content[pos:], BeginMarker)
		e := strings.Index(content[pos:], EndMarker)
		switch {
		case b < 0 && e < 0:
			if open >= 0 {
				return damagedAt(content, open, "\""+BeginMarker+"\" has no \""+EndMarker+"\" after it")
			}
			return nil
		case e < 0 || (b >= 0 && b < e):
			at := pos + b
			if open >= 0 {
				return damagedAt(content, open, "\""+BeginMarker+"\" has no \""+EndMarker+"\" before the next \""+BeginMarker+"\"")
			}
			open, pos = at, at+len(BeginMarker)
		default:
			at := pos + e
			if open < 0 {
				return damagedAt(content, at, "\""+EndMarker+"\" has no \""+BeginMarker+"\" before it")
			}
			open, pos = -1, at+len(EndMarker)
		}
	}
}

func damagedAt(content string, offset int, reason string) error {
	return &DamagedError{Line: strings.Count(content[:offset], "\n") + 1, Reason: reason}
}

// ManualLine is the line a user can add to the profile file of shell k by hand
// when envmgr refuses to edit it ("" for a shell without a hook).
func ManualLine(k shell.Kind) string {
	switch k {
	case shell.PowerShell:
		return "envmgr hook powershell | Out-String | Invoke-Expression"
	case shell.Bash, shell.Zsh:
		return "eval \"$(envmgr hook " + string(k) + ")\""
	case shell.Fish:
		return "envmgr hook fish | source"
	}
	return ""
}
