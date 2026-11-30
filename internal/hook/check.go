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

const utf8BOM = "\xef\xbb\xbf"

// markerLine is a line that holds a marker and nothing else. Surrounding
// whitespace (a trailing CR included) is allowed, and on the first line a
// UTF-8 byte order mark. A marker quoted inside other text is the user's text.
// envmgr has always written each marker on a line of its own.
type markerLine struct {
	begin bool
	line  int // 1-based line number
	start int // offset of the line (after a byte order mark)
	end   int // offset just past the line break (or the end of content)
}

// markerLines returns the marker lines of content in order.
func markerLines(content string) []markerLine {
	var ms []markerLine
	for start, n := 0, 1; start < len(content); n++ {
		end := len(content)
		if i := strings.IndexByte(content[start:], '\n'); i >= 0 {
			end = start + i + 1
		}
		from := start
		if start == 0 && strings.HasPrefix(content, utf8BOM) {
			from = len(utf8BOM)
		}
		switch strings.TrimSpace(content[from:end]) {
		case BeginMarker:
			ms = append(ms, markerLine{begin: true, line: n, start: from, end: end})
		case EndMarker:
			ms = append(ms, markerLine{begin: false, line: n, start: from, end: end})
		}
		start = end
	}
	return ms
}

// firstBlock returns the extent of the first begin marker line followed by an
// end marker line: from the start of the begin line to past the end line.
func firstBlock(content string) (start, end int, ok bool) {
	ms := markerLines(content)
	for i := 0; i+1 < len(ms); i++ {
		if ms[i].begin && !ms[i+1].begin {
			return ms[i].start, ms[i+1].end, true
		}
	}
	return 0, 0, false
}

// checkMarkers requires every begin marker line to be followed by its own end
// marker line before the next begin marker line, and every end marker line to
// close a begin marker line. Otherwise the block's extent is a guess, and a
// guess can delete the user's own lines.
func checkMarkers(content string) error {
	var open *markerLine // the begin marker waiting for its end marker
	ms := markerLines(content)
	for i := range ms {
		m := &ms[i]
		switch {
		case m.begin && open != nil:
			return &DamagedError{Line: open.line, Reason: "\"" + BeginMarker + "\" has no \"" + EndMarker + "\" before the next \"" + BeginMarker + "\""}
		case m.begin:
			open = m
		case open == nil:
			return &DamagedError{Line: m.line, Reason: "\"" + EndMarker + "\" has no \"" + BeginMarker + "\" before it"}
		default:
			open = nil
		}
	}
	if open != nil {
		return &DamagedError{Line: open.line, Reason: "\"" + BeginMarker + "\" has no \"" + EndMarker + "\" after it"}
	}
	return nil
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
