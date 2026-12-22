package mcp

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/andradev-io/environment-manager/internal/mcpserver/mcptest"
	"github.com/andradev-io/environment-manager/internal/mcpview"
)

// FuzzToolArguments sends random bytes as the arguments of each tool to one
// in-memory server over a seeded home (plain `go test` runs only the seeds).
// The server must never panic, never take more than 5 s to answer, never
// return a result over the size cap, and never send a canary, a temporary
// path, or outside text outside untrusted.
func FuzzToolArguments(f *testing.F) {
	h := sfSeed(f, sfSeedOptions{})
	env := h.env
	env.Grants = map[string]bool{"gopass": true, "hub": true}
	// A deadline under the 5 s the harness waits, so a slow handler is
	// answered with a timeout error instead of failing as a hang.
	srv := mcpserver.New(mcpserver.Options{Version: "fuzz", Timeout: 3 * time.Second, Log: io.Discard})
	registerTools(srv, env)
	s := sfStartRaw(f, srv, mcptest.Legacy)
	chk := newSFChecker(f, h)
	chk.skipEcho = true

	profiles := []string{"dev", "staging", "remote"}
	for i, tool := range toolNames {
		valid, _ := json.Marshal(sfValidArgs(tool, profiles)[0])
		for _, seed := range []string{string(valid), `{}`, `{"name":"dev\u001b[31m","limit":1e400,"cursor":"by0x"}`, `[]`} {
			f.Add(uint8(i), []byte(seed))
		}
	}

	var mu sync.Mutex
	f.Fuzz(func(t *testing.T, toolIdx uint8, args []byte) {
		mu.Lock()
		defer mu.Unlock()
		s.t, chk.t = t, t // the session and checker report to this input
		tool := toolNames[int(toolIdx)%len(toolNames)]
		var arg any = json.RawMessage(args)
		if !json.Valid(args) {
			arg = string(args) // still a well-formed frame: a string argument
		}
		start := len(s.frames())
		r, err := s.request("tools/call", map[string]any{"name": tool, "arguments": arg}, false)
		if err != nil {
			t.Fatalf("%s %q: %v", tool, args, err)
		}
		// A JSON-RPC error is allowed (the SDK refuses some arguments); it is
		// checked like any frame below.
		if r.Error == nil {
			tr, ok := sfToolResult(r)
			if !ok {
				t.Fatalf("%s %q: not a tool result: %.300s", tool, args, r.Raw)
			}
			if n := len(tr.StructuredContent); n > mcpview.MaxResultBytes {
				t.Errorf("%s %q: structuredContent of %d bytes", tool, args, n)
			}
			for _, c := range tr.Content {
				if n := len(c.Text); n > mcpview.MaxResultBytes {
					t.Errorf("%s %q: text block of %d bytes", tool, args, n)
				}
			}
		}
		for _, fr := range s.frames()[start:] {
			chk.check(tool, fr)
		}
	})
}

// cursorFor is the cursor mcpview hands out for an offset.
func cursorFor(off string) string {
	return base64.RawURLEncoding.EncodeToString([]byte("o" + off))
}

// FuzzCursor checks mcpview.Page on any list length, limit and cursor: it
// never panics, refuses with invalid_argument or returns a window inside the
// list no longer than the limit, and its next cursor resumes where the page
// ended.
func FuzzCursor(f *testing.F) {
	f.Add(10, 0, "")
	f.Add(10, 3, cursorFor("3"))
	f.Add(0, 1, "")
	f.Add(5, 501, "")
	f.Add(5, -1, "")
	f.Add(100, 100, cursorFor("999999999999999999999"))
	f.Add(3, 1, cursorFor("-1"))
	f.Add(3, 1, cursorFor("3"))
	f.Add(3, 1, "!!!")
	f.Add(7, 2, cursorFor("007"))
	f.Fuzz(func(t *testing.T, n, limit int, cursor string) {
		n = int(uint(n) % 100001) // a list of 0 to 100000 items
		start, end, next, e := mcpview.Page(n, limit, cursor)
		if e != nil {
			if e.Code != mcpview.CodeInvalidArgument {
				t.Fatalf("Page(%d, %d, %q): code %q", n, limit, cursor, e.Code)
			}
			return
		}
		eff := limit
		if eff == 0 {
			eff = mcpview.DefaultLimit
		}
		if eff < 1 || eff > mcpview.MaxLimit {
			t.Fatalf("Page(%d, %d, %q) accepted the limit", n, limit, cursor)
		}
		if start < 0 || start > end || end > n || end-start > eff {
			t.Fatalf("Page(%d, %d, %q) = [%d, %d)", n, limit, cursor, start, end)
		}
		if (next == "") != (end == n) {
			t.Fatalf("Page(%d, %d, %q) = [%d, %d) next %q", n, limit, cursor, start, end, next)
		}
		if next == "" {
			return
		}
		if len(next) > 64 {
			t.Fatalf("next cursor %q longer than the tools' 64-character cursor", next)
		}
		s2, _, _, e2 := mcpview.Page(n, limit, next)
		if e2 != nil || s2 != end {
			t.Fatalf("next cursor %q of Page(%d, %d, %q) resumes at %d (%v), want %d", next, n, limit, cursor, s2, e2, end)
		}
	})
}
