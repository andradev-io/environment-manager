package strictyaml

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ErrInvalid is matched (errors.Is) by every *Error: the input is not a
// valid strict YAML file.
var ErrInvalid = errors.New("invalid YAML file")

// Error is an error about the input. Every error Parse and the Node
// accessors return is an *Error.
type Error struct {
	// Line is the 1-based line the error is about, 0 for the whole file.
	Line int
	// Key is the mapping key the error is about (the key itself, or the key
	// whose value is wrong), "" when there is none. It is file text: Error
	// quotes it.
	Key string
	// Msg is the message. It is safe for a terminal: this package quotes
	// file text with Quote, and callers of Errorf must do the same.
	Msg string
}

func (e *Error) Error() string {
	var b strings.Builder
	if e.Line > 0 {
		b.WriteString("line ")
		b.WriteString(strconv.Itoa(e.Line))
		b.WriteString(": ")
	}
	if e.Key != "" {
		b.WriteString("key ")
		b.WriteString(Quote(e.Key))
		b.WriteString(": ")
	}
	b.WriteString(e.Msg)
	return b.String()
}

// Is makes errors.Is(err, ErrInvalid) true.
func (e *Error) Is(target error) bool { return target == ErrInvalid }

// ErrorAt returns an *Error for line and key. The message is built with
// fmt.Sprintf; file text in args must be passed through Quote.
func ErrorAt(line int, key, format string, args ...any) error {
	return &Error{Line: line, Key: key, Msg: fmt.Sprintf(format, args...)}
}

// MaxQuoted caps how many bytes of file text Quote repeats.
const MaxQuoted = 64

// Quote returns s quoted with Go escapes, so that control, bidi and other
// invisible characters are visible and never reach a terminal raw, and
// shortened to MaxQuoted bytes (without splitting a UTF-8 sequence) when
// longer.
func Quote(s string) string {
	if len(s) <= MaxQuoted {
		return strconv.Quote(s)
	}
	cut := MaxQuoted
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strconv.Quote(s[:cut]) + fmt.Sprintf("... (%d bytes)", len(s))
}

// maxLibraryMessage caps the length of a message taken from the YAML library.
const maxLibraryMessage = 200

// sanitize makes a message of the YAML library safe for a terminal: only
// printable ASCII is kept, anything else is written as a \u escape, and the
// result is shortened. The library can repeat file text (an anchor name, a
// tag) without quoting it.
func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if b.Len() >= maxLibraryMessage {
			b.WriteString("...")
			break
		}
		if r >= 0x20 && r < 0x7f {
			b.WriteRune(r)
			continue
		}
		if r == '\n' {
			b.WriteString(" ")
			continue
		}
		if r > 0xffff {
			fmt.Fprintf(&b, `\U%08x`, r)
		} else {
			fmt.Fprintf(&b, `\u%04x`, r)
		}
	}
	return b.String()
}

// parserProblems are the messages of the library's parser (parserc.go,
// yaml_parser_set_parser_error and yaml_parser_set_parser_error_context).
// The library prints the line of a parser error from its 0-based mark
// without adding 1 (decode.go, parser.fail adds 1 for scanner errors only),
// so these are reported one line early. Scanner messages (scannerc.go) are
// 1-based already. Messages are matched exactly; an unknown one is taken as
// it is.
var parserProblems = map[string]bool{
	"did not find expected ',' or ']'":       true,
	"did not find expected ',' or '}'":       true,
	"did not find expected '-' indicator":    true,
	"did not find expected <document start>": true,
	"did not find expected <stream-start>":   true,
	"did not find expected key":              true,
	"did not find expected node content":     true,
	"found duplicate %TAG directive":         true,
	"found duplicate %YAML directive":        true,
	"found incompatible YAML document":       true,
	"found undefined tag handle":             true,
}

// isParserProblem reports whether msg comes from the library's parser:
// one of parserProblems, or decode.go's "expected <event> event but got
// <event>" (raised as a parser failure, without the scanner's +1).
func isParserProblem(msg string) bool {
	if parserProblems[msg] {
		return true
	}
	return strings.HasPrefix(msg, "expected ") && strings.Contains(msg, " event but got ")
}

// libraryError turns an error of the YAML library into an *Error: the
// "yaml: " prefix is dropped, a leading "line N: " becomes Line (corrected
// for parser errors, see parserProblems), and the rest is sanitized.
func libraryError(err error) error {
	msg := strings.TrimPrefix(err.Error(), "yaml: ")
	if rest, ok := strings.CutPrefix(msg, "line "); ok {
		if num, after, ok := strings.Cut(rest, ": "); ok {
			if n, convErr := strconv.Atoi(num); convErr == nil && n > 0 {
				if isParserProblem(after) {
					n++
				}
				return &Error{Line: n, Msg: "invalid YAML: " + sanitize(after)}
			}
		}
	}
	switch {
	case strings.HasPrefix(msg, "unknown anchor"):
		// Raised without a position; an alias is refused anyway.
		return &Error{Msg: "aliases (*) are not allowed (and this one names an unknown anchor)"}
	case strings.HasPrefix(msg, "attempted to go past"):
		return &Error{Msg: "invalid YAML: " + sanitize(msg)}
	}
	// The scanner and parser leave out the line when both of its marks are
	// on the first line (0-based 0, which parser.fail drops).
	return &Error{Line: 1, Msg: "invalid YAML: " + sanitize(msg)}
}

// Suggest returns the candidate closest to s, or "" when none is close
// enough to be a likely typo. Case is ignored; the distance counts
// insertions, deletions, substitutions and swaps of two neighbours. Ties go
// to the earlier candidate.
func Suggest(s string, candidates []string) string {
	if s == "" || len(s) > 64 {
		return ""
	}
	ls := strings.ToLower(s)
	limit := 1 + len(ls)/4
	best, bestDist := "", limit+1
	for _, c := range candidates {
		if c == s || len(c) > 64 {
			continue
		}
		d := distance(ls, strings.ToLower(c))
		if d < bestDist {
			best, bestDist = c, d
		}
	}
	return best
}

// distance is the optimal string alignment distance between a and b,
// counted in bytes (keys are ASCII).
func distance(a, b string) int {
	prev2 := make([]int, len(b)+1)
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				v = min(v, prev2[j-2]+1)
			}
			cur[j] = v
		}
		prev2, prev, cur = prev, cur, prev2
	}
	return prev[len(b)]
}

// UnknownKey returns the error for a mapping key that is not one of known:
// it names the line and the key, suggests a near match, and says that a
// newer envmgr may support the key.
func UnknownKey(key *Node, known []string) error {
	k := key.Raw()
	msg := "unknown key"
	if s := Suggest(k, known); s != "" {
		msg += "; did you mean " + Quote(s) + "?"
	}
	msg += " (a newer envmgr may support it)"
	return &Error{Line: key.Line(), Key: k, Msg: msg}
}
