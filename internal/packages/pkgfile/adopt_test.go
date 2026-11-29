package pkgfile

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const originLine = `origin: {ref: "hub:ana/work", ownerId: 123}`

func TestAdoptByteExact(t *testing.T) {
	body := "version: 1\n" + originLine + "\n# keep me\ngroups:\n  base: [git, ripgrep] # trailing\n  work:\n    - my-tool: {apt: my-tool-pkg}\n"
	want := "version: 1\n# keep me\ngroups:\n  base: [git, ripgrep] # trailing\n  work:\n    - my-tool: {apt: my-tool-pkg}\n"
	cases := []struct{ name, in, out string }{
		{"lf", body, want},
		{"crlf", crlf(body), crlf(want)},
		{"bom", "\ufeff" + body, "\ufeff" + want},
		{"bom crlf", "\ufeff" + crlf(body), "\ufeff" + crlf(want)},
		{"no final newline", strings.TrimSuffix(body, "\n"), strings.TrimSuffix(want, "\n")},
		{"first line", originLine + "\nversion: 1\ngroups: {g: [a]}\n", "version: 1\ngroups: {g: [a]}\n"},
		{"first line bom", "\ufeff" + originLine + "\r\nversion: 1\r\ngroups: {g: [a]}\r\n", "\ufeffversion: 1\r\ngroups: {g: [a]}\r\n"},
		{"last line no newline", "version: 1\ngroups: {g: [a]}\n" + originLine, "version: 1\ngroups: {g: [a]}\n"},
		{"last line crlf", "version: 1\r\ngroups: {g: [a]}\r\n" + originLine + "\r\n", "version: 1\r\ngroups: {g: [a]}\r\n"},
		{"after document start", "---\n" + originLine + "\nversion: 1\ngroups: {g: [a]}\n...\n", "---\nversion: 1\ngroups: {g: [a]}\n...\n"},
		{"trailing comment removed with line", "version: 1\n" + originLine + "   # copied from the hub\ngroups: {g: [a]}\n", "version: 1\ngroups: {g: [a]}\n"},
		{"trailing spaces", "version: 1\n" + originLine + "   \ngroups: {g: [a]}\n", "version: 1\ngroups: {g: [a]}\n"},
		{"spaces around colon", "version: 1\norigin  :   {ref: \"x\"}\ngroups: {g: [a]}\n", "version: 1\ngroups: {g: [a]}\n"},
		{"quoted key", "version: 1\n\"origin\": {ref: \"x\"}\ngroups: {g: [a]}\n", "version: 1\ngroups: {g: [a]}\n"},
		{"indented document", "  version: 1\n  origin: {ref: \"x\"}\n  groups: {g: [a]}\n", "  version: 1\n  groups: {g: [a]}\n"},
		{"between groups and comment", "version: 1\ngroups:\n  g: [a]\n" + originLine + "\n# end\n", "version: 1\ngroups:\n  g: [a]\n# end\n"},
		{"binaries added to the copy", "version: 1\n" + originLine + "\ngroups:\n  g:\n    - a: {binaries: [a]}\n", "version: 1\ngroups:\n  g:\n    - a: {binaries: [a]}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := []byte(tc.in)
			got, err := Adopt(in)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.out {
				t.Fatalf("got %q\nwant %q", got, tc.out)
			}
			if string(in) != tc.in {
				t.Fatal("Adopt modified its input")
			}
			f, err := Parse(got, Private)
			if err != nil || f.Origin != nil || f.Effective != Private {
				t.Fatalf("adopted file: %+v %v", f, err)
			}
			assertOneLineRemoved(t, in, got)
		})
	}
}

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

func TestAdoptRefused(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"no origin", pub, "nothing to adopt"},
		{"invalid file", "version: 1\n" + originLine + "\ngroups: {}\n", "groups is empty"},
		{"broken origin", "version: 1\norigin: {ref: hub}\ngroups: {g: [a]}\n", "in quotes"},
		{"multi-line origin", "version: 1\norigin: {ref: \"x\",\n  ownerId: 1}\ngroups: {g: [a]}\n", "one line"},
		{"flow root one line", "{version: 1, origin: {ref: \"x\"}, groups: {g: [a]}}", "one flow mapping"},
		{"flow root origin on own line", "{version: 1, groups: {g: [a]},\norigin: {ref: \"x\"}\n}\n", "one flow mapping"},
		{"flow root first", "{origin: {ref: \"x\"},\nversion: 1, groups: {g: [a]}}\n", "one flow mapping"},
		{"marker on line", "--- " + originLine + "\n", ""},
		{"empty", "", "empty"},
		{"utf16", "\xff\xfev\x00", "UTF-16"},
		{"too large", "version: 1\n" + originLine + "\ngroups: {g: [a]}\n# " + strings.Repeat("x", MaxBytes) + "\n", "limit"},
		{"denied mapping", "version: 1\n" + originLine + "\ngroups:\n  g:\n    - a: {apt: gopass}\n", "deny list"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := Adopt([]byte(tc.in))
			if err == nil {
				t.Fatalf("adopted: %q", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q does not contain %q", err, tc.want)
			}
			if tc.name == "no origin" {
				if !errors.Is(err, ErrNothingToAdopt) {
					t.Fatalf("no origin: %v", err)
				}
			} else if !errors.Is(err, ErrInvalid) {
				t.Fatalf("%v does not match ErrInvalid", err)
			}
		})
	}
}

// TestAdoptPreferRelease: a prefer: [release] file means the same before and
// after adoption.
func TestAdoptPreferRelease(t *testing.T) {
	src := "version: 1\n" + originLine + "\nprefer: {linux: [release, native], windows: [release]}\ngroups: {g: [a]}\n"
	before, err := Parse([]byte(src), Private)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Adopt([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	after, err := Parse(out, Private)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(before.Prefer) != fmt.Sprint(after.Prefer) || !sameMeaning(before, after, 2) {
		t.Fatalf("meaning changed: %+v vs %+v", before, after)
	}
}

// assertOneLineRemoved fails unless out is in with exactly one whole line
// (with its line break) removed.
func assertOneLineRemoved(t testing.TB, in, out []byte) {
	t.Helper()
	if !oneLineRemoved(in, out) {
		t.Fatalf("output is not the input minus one line:\nin  %q\nout %q", in, out)
	}
}

func oneLineRemoved(in, out []byte) bool {
	start := 0
	if strings.HasPrefix(string(in), "\ufeff") {
		start = 3
	}
	for start < len(in) {
		end := start
		for end < len(in) && in[end] != '\n' {
			end++
		}
		if end < len(in) {
			end++
		}
		if string(in[:start])+string(in[end:]) == string(out) {
			return true
		}
		start = end
	}
	return false
}
