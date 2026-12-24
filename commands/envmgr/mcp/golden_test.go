package mcp

import (
	"bytes"
	ctx "context"
	"flag"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/andradev-io/environment-manager/internal/mcpserver/mcptest"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/")

// golden compares got with testdata/<name>.golden, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test ./commands/envmgr/mcp -run TestGoldenTranscripts -update to create it)", err)
	}
	want := strings.ReplaceAll(string(b), "\r\n", "\n")
	if got != want {
		t.Errorf("%s differs from %s:\n--- got ---\n%s\n--- want ---\n%s", name, path, got, want)
	}
}

// wireLog holds every byte that crossed the wire in each direction.
type wireLog struct {
	mu       sync.Mutex
	c2s, s2c bytes.Buffer
	markC    int // c2s bytes already taken by take
	markS    int // s2c bytes already taken by take
}

type wireWriter struct {
	l   *wireLog
	buf *bytes.Buffer
}

func (w wireWriter) Write(p []byte) (int, error) {
	w.l.mu.Lock()
	defer w.l.mu.Unlock()
	return w.buf.Write(p)
}

// take returns the client and server frames written since the last take.
func (l *wireLog) take() (client, server []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.c2s.Bytes()[l.markC:]
	s := l.s2c.Bytes()[l.markS:]
	l.markC, l.markS = l.c2s.Len(), l.s2c.Len()
	return splitFrames(c), splitFrames(s)
}

func splitFrames(b []byte) []string {
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimRight(line, "\r")
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// recServer records the raw frames of a session. The server's answers are
// logged before they reach the client, so a call that returned has its answer
// in the log.
type recServer struct {
	mcpserver.Server
	log *wireLog
}

func (r recServer) Serve(c ctx.Context, in io.Reader, out io.Writer) error {
	return r.Server.Serve(c,
		io.TeeReader(in, wireWriter{r.log, &r.log.c2s}),
		io.MultiWriter(wireWriter{r.log, &r.log.s2c}, out))
}

// goldenClock is the fixed clock of the golden transcripts.
var goldenClock = time.Date(2026, 1, 2, 4, 4, 5, 0, time.UTC)

// scrubbers make a transcript machine independent. Each matches a JSON key
// written plainly ("k":"v") or inside a text block (\"k\":\"v\").
var scrubbers = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`(\\?"(?:os|arch)\\?":\\?")[^"\\]*(\\?")`), `${1}<scrubbed>${2}`},
	{regexp.MustCompile(`(\\?"version\\?":\\?")[^"\\]*(\\?")`), `${1}<version>${2}`},
	{regexp.MustCompile(`(\\?"(?:managers|notes)\\?":\[)[^\]]*(\])`), `${1}<scrubbed>${2}`},
}

func scrub(s string, paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		for _, form := range pathForms(p) {
			s = strings.ReplaceAll(s, form, "<tmp>")
		}
	}
	for _, sc := range scrubbers {
		s = sc.re.ReplaceAllString(s, sc.repl)
	}
	return s
}

// TestGoldenTranscripts records the raw JSON-RPC frames of a session for
// each protocol revision the server speaks, against a fixed home and clock.
func TestGoldenTranscripts(t *testing.T) {
	for _, version := range []string{mcptest.Latest, mcptest.Legacy} {
		t.Run(version, func(t *testing.T) {
			h := sfSeed(t, sfSeedOptions{benign: true, now: goldenClock})
			log := &wireLog{}
			srv := mcpserver.New(mcpserver.Options{Version: "golden", Log: testLog{t}})
			registerTools(srv, h.env)
			c := mcptest.Start(t, recServer{srv, log}, mcptest.Options{ProtocolVersion: version})

			var b strings.Builder
			step := func(title string) {
				client, server := log.take()
				b.WriteString("# " + title + "\n")
				for _, l := range client {
					// The SDK client sends notifications/initialized
					// asynchronously, so which step it lands in is a race:
					// leave it out of the transcript.
					if strings.Contains(l, `"notifications/initialized"`) {
						continue
					}
					b.WriteString("--> " + l + "\n")
				}
				for _, l := range server {
					b.WriteString("<-- " + l + "\n")
				}
			}
			step("handshake")

			bg := ctx.Background()
			if _, _, err := c.ListTools(bg); err != nil {
				t.Fatal(err)
			}
			step("tools/list")

			calls := []struct {
				title, tool string
				args        any
				protoErr    bool
			}{
				{"envmgr_overview", "envmgr_overview", nil, false},
				{"envmgr_profiles_list", "envmgr_profiles_list", map[string]any{}, false},
				{"envmgr_profile_get", "envmgr_profile_get", map[string]any{"name": "staging"}, false},
				{"envmgr_profile_preview_use", "envmgr_profile_preview_use", map[string]any{"name": "staging"}, false},
				{"envmgr_selected_get", "envmgr_selected_get", nil, false},
				{"envmgr_config_status", "envmgr_config_status", map[string]any{}, false},
				{"envmgr_hosts_status", "envmgr_hosts_status", nil, false},
				{"envmgr_dotfiles_status", "envmgr_dotfiles_status", map[string]any{"limit": 10}, false},
				{"envmgr_packages_plan", "envmgr_packages_plan", map[string]any{}, false},
				{"envmgr_packages_check", "envmgr_packages_check", nil, false},
				{"unknown tool", "envmgr_nope", map[string]any{}, true},
				{"bad arguments: invalid name", "envmgr_profile_get", map[string]any{"name": "../x"}, false},
				{"bad arguments: unknown key", "envmgr_profile_get", map[string]any{"name": "dev", "reveal": true}, false},
				{"bad arguments: missing profile", "envmgr_profile_get", map[string]any{"name": "missing"}, false},
				{"oversize limit", "envmgr_profiles_list", map[string]any{"limit": 501}, false},
				{"oversize cursor", "envmgr_profiles_list", map[string]any{"cursor": strings.Repeat("x", 65)}, false},
			}
			if len(toolNames) != 10 {
				t.Fatalf("the transcript calls 10 tools, %d are registered: update it", len(toolNames))
			}
			for _, cl := range calls {
				_, err := c.CallTool(bg, cl.tool, cl.args)
				if (err != nil) != cl.protoErr {
					t.Fatalf("%s: err %v", cl.title, err)
				}
				step("tools/call " + cl.title)
			}
			got := scrub(b.String(), h.home, h.userHome, h.repo, h.hostsPath, h.binDir)
			golden(t, "transcript-"+version, got)
		})
	}
}
