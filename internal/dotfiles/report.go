package dotfiles

import (
	"fmt"
	"io"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// WriteItems prints one status line per entry (state, source, destination,
// real path when it differs, detail) and returns how many are not in place
// (Item.InPlace). Text from the manifest and the disk is escaped (Printable).
func WriteItems(w io.Writer, items []Item) (notInPlace int) {
	for _, it := range items {
		fmt.Fprintf(w, "%-12s %s -> %s%s%s\n", it.State, Printable(it.Link.Src), Printable(it.Dest), realNote(it), detailNote(it.Detail))
		if !it.InPlace() {
			notInPlace++
		}
	}
	return notInPlace
}

// WriteActions prints one line per action (operation, destination, real path,
// backup, note, error) and returns how many failed. Text from the manifest,
// the disk and errors is escaped (Printable).
func WriteActions(w io.Writer, acts []Action) (failed int) {
	for _, a := range acts {
		line := fmt.Sprintf("%-22s %s%s", a.Op, Printable(a.Item.Dest), realNote(a.Item))
		if a.Backup != "" && !strings.Contains(a.Op, "restored") {
			line += "  (backup: " + Printable(a.Backup) + ")"
		}
		if a.Note != "" {
			line += "  (" + Printable(a.Note) + ")"
		}
		if a.Err != nil {
			failed++
			line += "  ERROR: " + Printable(a.Err.Error())
		}
		fmt.Fprintln(w, line)
	}
	return failed
}

// realNote names where an entry really goes when it differs from the written
// destination (a parent folder is a link or a junction).
func realNote(it Item) string {
	if it.Real == "" || it.Real == it.Dest || (runtime.GOOS == "windows" && strings.EqualFold(it.Real, it.Dest)) {
		return ""
	}
	return "  (real path: " + Printable(it.Real) + ")"
}

func detailNote(d string) string {
	if d == "" {
		return ""
	}
	return "  (" + Printable(d) + ")"
}

// Printable escapes control and format characters (escape sequences,
// carriage returns, the line and paragraph separators U+2028 and U+2029,
// bidirectional overrides...) and invalid UTF-8 in text that came from a
// manifest, a file name or an error, so that it cannot rewrite what the
// terminal shows. Other text is returned unchanged.
func Printable(s string) string {
	clean := true
	for _, r := range s {
		if r == utf8.RuneError || unprintableRune(r) {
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
		case unprintableRune(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// unprintableRune: control (Cc), format (Cf), line separator (Zl) and
// paragraph separator (Zp) characters.
func unprintableRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}
