package parent

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/andradev-io/environment-manager/internal/prompt"
	agent "github.com/andradev-io/environment-manager/internal/remote"
)

// Text that reaches these commands from a state file, the HTTP API or a child
// is untrusted: a name can hold a newline, a tab, an ESC sequence or an
// invisible format character. Printed raw it could forge table rows or
// columns, or send escape sequences to the admin's terminal (erase a line,
// retitle the window). safeText and writeJSON keep it inert.

// safeText returns s unchanged when it is made only of printable characters
// (strconv.IsPrint: letters, marks, numbers, punctuation, symbols and the
// ASCII space) and holds no double quote. Anything else (a control character,
// a tab, an invisible format character, invalid UTF-8) makes it come back
// quoted and escaped by strconv.Quote. Only quoted text starts with a quote,
// so a raw name can never pass for a quoted one. Names that follow the naming
// rules never need it and print as before.
func safeText(s string) string {
	if !utf8.ValidString(s) {
		return strconv.Quote(s)
	}
	for _, r := range s {
		if r == '"' || !strconv.IsPrint(r) {
			return strconv.Quote(s)
		}
	}
	return s
}

// safeLine escapes one line of free text a child answered (an error, a path,
// a diff line) with prompt.Printable, the escaper the other commands use, so
// it stays readable but cannot move the cursor, break or forge a line, or
// send an escape sequence. Tabs are kept: outside a table they can do none of
// that, and hosts files hold them.
func safeLine(s string) string {
	parts := strings.Split(s, "\t")
	for i, p := range parts {
		parts[i] = prompt.Printable(p)
	}
	return strings.Join(parts, "\t")
}

// safeLines is safeLine for text made of lines, such as a diff: each line is
// escaped and the line breaks between them are kept.
func safeLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = safeLine(l)
	}
	return strings.Join(lines, "\n")
}

// writeJSON writes v as indented JSON for the --json outputs. encoding/json
// escapes the C0 controls, quotes and backslashes but writes DEL, the C1
// controls and invisible characters as they are; escapeJSONText escapes those
// too, so the output decodes to the same data and stays inert on a terminal.
func writeJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(escapeJSONText(b), '\n'))
	return err
}

// escapeJSONText rewrites DEL and every non-ASCII rune of an encoded JSON
// document that is not printable (strconv.IsPrint) as a \u escape. Outside
// its strings a JSON document holds only printable ASCII and whitespace, and
// the encoder has already escaped the C0 controls inside them, so every rune
// rewritten here sits inside a string, where \u is valid.
func escapeJSONText(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		switch {
		case r == utf8.RuneError && size == 1:
			// The encoder never writes invalid UTF-8; never pass a stray byte on.
			out = appendJSONEscape(out, utf8.RuneError)
		case r == 0x7f, r >= utf8.RuneSelf && !strconv.IsPrint(r):
			out = appendJSONEscape(out, r)
		default:
			out = append(out, b[:size]...)
		}
		b = b[size:]
	}
	return out
}

// appendJSONEscape appends r as a JSON \u escape: one for a rune of the
// Basic Multilingual Plane, a UTF-16 surrogate pair above it.
func appendJSONEscape(out []byte, r rune) []byte {
	if r <= 0xffff {
		return fmt.Appendf(out, `\u%04x`, r)
	}
	r -= 0x10000
	return fmt.Appendf(out, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
}

// configLines returns one table row ("  name\ttarget\tdetails") per profile
// that has a config-server source or whose summary the hub dropped (phase
// G). Every string the child sent goes through safeText; the details are
// fixed words. No value is ever part of an inventory.
func configLines(profiles []agent.InventoryProfile) []string {
	var out []string
	for _, p := range profiles {
		switch {
		case p.ConfigInvalid:
			out = append(out, fmt.Sprintf("  %s\t(invalid)\tthe hub could not accept the machine's summary of this source", safeText(p.Name)))
		case p.Config != nil:
			c := p.Config
			server := safeText(c.Server)
			if c.ServerHidden {
				server = "(server not shown)"
			}
			target := fmt.Sprintf("%s/%s on %s", safeText(c.App), safeText(c.Env), server)
			out = append(out, fmt.Sprintf("  %s\t%s\t%s", safeText(p.Name), target, strings.Join(configDetails(c), ", ")))
		}
	}
	return out
}

// configDetails describes a config block in fixed words: who set it,
// acceptance, the key state, the remote names and the last error code.
func configDetails(c *agent.InventoryConfig) []string {
	var d []string
	if c.SetBy == agent.ConfigSetByParent {
		d = append(d, "set by the parent")
		if c.NeedsAccept {
			d = append(d, "not accepted")
		}
	} else {
		d = append(d, "set on the machine")
	}
	switch c.KeyState {
	case "stored":
		if c.KeyScope == "server" {
			d = append(d, "key stored (server-wide)")
		} else {
			d = append(d, "key stored")
		}
	case "env":
		d = append(d, "key from $ENVMGR_CONFIG_API_KEY")
	case "missing":
		d = append(d, "no key")
	default:
		d = append(d, "key not checked yet")
	}
	switch {
	case c.NoCache:
		d = append(d, "not fetched yet")
	case c.RemoteNamesCut:
		d = append(d, fmt.Sprintf("%d remote names (%d listed)", c.RemoteCount, len(c.RemoteNames)))
	default:
		d = append(d, fmt.Sprintf("%d remote names", c.RemoteCount))
	}
	if c.LastError != "" {
		d = append(d, "last error: "+safeText(c.LastError))
	}
	return d
}
