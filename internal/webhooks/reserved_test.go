package webhooks

import (
	"go/scanner"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// moduleRoot is the repository root, two folders up from this package.
func moduleRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not found at %s: %v", root, err)
	}
	return root
}

// eventLiterals maps every webhook event name that appears as a Go string
// literal in a non-test file under internal/ and commands/, outside this
// package, to the files it appears in. The hub emits an event by its literal
// name (h.emit("machine.online", ...), hub.Emit("admin.login_failed", ...)),
// so a literal there means an emitter.
func eventLiterals(t *testing.T) map[string][]string {
	t.Helper()
	root := moduleRoot(t)
	self := filepath.Join(root, "internal", "webhooks")
	found := map[string][]string{}
	for _, top := range []string{"internal", "commands"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if path == self || d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fset := token.NewFileSet()
			var s scanner.Scanner
			s.Init(fset.AddFile(path, -1, len(src)), src, nil, 0)
			for {
				_, tok, lit := s.Scan()
				if tok == token.EOF {
					break
				}
				if tok != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit)
				if err != nil || !ValidEvent(v) {
					continue
				}
				rel, _ := filepath.Rel(root, path)
				found[v] = append(found[v], filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

// Reserved and emitted events split Events between them, each event in one.
func TestReservedEventsSplitEvents(t *testing.T) {
	for e := range reservedEvents {
		if !ValidEvent(e) {
			t.Errorf("reserved event %q is not in Events", e)
		}
	}
	emitted, reserved := EmittedEvents(), ReservedEvents()
	if len(emitted)+len(reserved) != len(Events) {
		t.Fatalf("emitted %v and reserved %v do not split Events %v", emitted, reserved, Events)
	}
	for _, e := range emitted {
		if Reserved(e) || slices.Contains(reserved, e) {
			t.Errorf("%q is both emitted and reserved", e)
		}
	}
	if len(reserved) == 0 {
		return
	}
	// The CLI lists the emitted events, then the reserved ones, and promises
	// the order of Events: that holds only while the reserved ones come last.
	if !slices.Equal(append(slices.Clone(emitted), reserved...), Events) {
		t.Fatalf("the reserved events %v are not the last ones of Events %v", reserved, Events)
	}
}

// An event that something emits is no longer reserved: the phase that starts
// emitting it must take it out of reservedEvents, or the CLI keeps calling it
// "not emitted yet".
func TestReservedEventsAreNotEmitted(t *testing.T) {
	lits := eventLiterals(t)
	for _, e := range ReservedEvents() {
		if files := lits[e]; len(files) > 0 {
			t.Errorf("reserved event %q is named in %v, so it looks emitted: remove it from reservedEvents", e, files)
		}
	}
}

// Every event called emitted has an emitter outside this package.
func TestEmittedEventsHaveAnEmitter(t *testing.T) {
	lits := eventLiterals(t)
	for _, e := range EmittedEvents() {
		if len(lits[e]) == 0 {
			t.Errorf("event %q is not reserved but nothing outside internal/webhooks names it: is it emitted?", e)
		}
	}
}

// The panel's subscription form offers exactly the emitted events, in order
// (panel/src/contentPhaseD.ts WEBHOOK_EVENTS).
func TestPanelOffersTheEmittedEvents(t *testing.T) {
	path := filepath.Join(moduleRoot(t), "panel", "src", "contentPhaseD.ts")
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the panel's event list: %v", err)
	}
	block := regexp.MustCompile(`(?s)export const WEBHOOK_EVENTS = \[(.*?)\] as const`).FindSubmatch(src)
	if block == nil {
		t.Fatalf("no WEBHOOK_EVENTS list in %s", path)
	}
	var panel []string
	for _, m := range regexp.MustCompile(`'([^']*)'`).FindAllSubmatch(block[1], -1) {
		panel = append(panel, string(m[1]))
	}
	if want := EmittedEvents(); !slices.Equal(panel, want) {
		t.Fatalf("the panel offers %v, the hub emits %v: update WEBHOOK_EVENTS in panel/src/contentPhaseD.ts", panel, want)
	}
}

// EventChoices lists the emitted events, then the reserved ones after one
// marker, and the store's errors (so the HTTP API's 400 answers) carry that
// same list, as the CLI does: nobody is told a reserved event is emitted.
func TestEventChoicesMarksReservedEvents(t *testing.T) {
	const marker = "; not emitted yet: "
	choices := EventChoices()
	want := strings.Join(EmittedEvents(), ", ")
	if reserved := ReservedEvents(); len(reserved) > 0 {
		want += marker + strings.Join(reserved, ", ")
	}
	if choices != want {
		t.Fatalf("EventChoices() = %q, want %q", choices, want)
	}
	if strings.Count(choices, marker) > 1 {
		t.Fatalf("more than one marker: %q", choices)
	}
	if !strings.HasSuffix(ErrNoEvents.Error(), "(valid: "+choices+")") {
		t.Fatalf("ErrNoEvents %q does not end in the marked list %q", ErrNoEvents, choices)
	}
	err := validateEvents([]string{"machine.exploded"})
	if want := `webhooks: unknown event: "machine.exploded" (valid: ` + choices + ")"; err == nil || err.Error() != want {
		t.Fatalf("unknown event: %v, want %q", err, want)
	}
}
