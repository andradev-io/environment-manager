package mcp

import (
	"bufio"
	"bytes"
	ctx "context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/exitcode"
	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/andradev-io/environment-manager/internal/mcpserver/mcptest"
	"github.com/andradev-io/environment-manager/internal/mcpview"
	"github.com/spf13/cobra"
)

// runMCP runs `envmgr mcp args...` through cobra with the given stdin and
// returns stdout, stderr and the error main would report.
func runMCP(t *testing.T, stdin io.Reader, args ...string) (string, string, error) {
	t.Helper()
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(nil, root)
	var out, errb bytes.Buffer
	root.SetIn(stdin)
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs(append([]string{"mcp"}, args...))
	err := root.Execute()
	return out.String(), errb.String(), err
}

// assertJSONLines fails unless every line of out is one JSON value.
func assertJSONLines(t *testing.T, out string) []map[string]any {
	t.Helper()
	var msgs []map[string]any
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if line == "" && out == "" {
			break
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("stdout line is not JSON: %q (%v)", line, err)
		}
		msgs = append(msgs, m)
	}
	return msgs
}

const (
	initLine   = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`
	notifyLine = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	listLine   = `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
)

func TestRefusals(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	cases := map[string][]string{
		"unknown grant":   {"--allow", "write-profiles"},
		"unknown in list": {"--allow", "gopass,nope"},
		"unknown flag":    {"--reveal"},
		"argument":        {"extra"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			out, _, err := runMCP(t, strings.NewReader(""), args...)
			if code := exitcode.Code(err); code != exitcode.Refused {
				t.Errorf("exit code %d (%v), want %d", code, err, exitcode.Refused)
			}
			if out != "" {
				t.Errorf("stdout %q", out)
			}
		})
	}
	t.Run("bad timeout", func(t *testing.T) {
		t.Setenv(mcpserver.TimeoutEnv, "soon")
		out, _, err := runMCP(t, strings.NewReader(""))
		if code := exitcode.Code(err); code != exitcode.Refused {
			t.Errorf("exit code %d (%v)", code, err)
		}
		if out != "" {
			t.Errorf("stdout %q", out)
		}
	})
}

func TestKnownGrantsAndCleanEOF(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	out, _, err := runMCP(t, strings.NewReader(""), "--allow", "gopass,hub", "--allow", "gopass")
	if err != nil {
		t.Fatalf("err %v", err)
	}
	if out != "" {
		t.Errorf("stdout %q", out)
	}
}

func TestStdoutPurity(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	inputs := map[string]string{
		"garbage":            "hello\r\nnot json at all {{{\n",
		"binary":             "\x00\x01\xff\xfe\n",
		"json not rpc":       "{\"a\":1}\n",
		"session then junk":  initLine + "\n" + notifyLine + "\n" + listLine + "\nGARBAGE\n",
		"half a frame (EOF)": `{"jsonrpc":"2.0","id":1,"meth`,
	}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			out, _, _ := runMCP(t, strings.NewReader(in))
			assertJSONLines(t, out)
		})
	}
}

func TestSessionOverStreams(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	// CR LF framing, as a Windows client may send it.
	in := initLine + "\r\n" + notifyLine + "\r\n" + listLine + "\r\n"
	pr, pw := io.Pipe()
	go func() {
		_, _ = io.WriteString(pw, in)
		time.Sleep(200 * time.Millisecond) // let the answers out before EOF
		_ = pw.Close()
	}()
	out, _, err := runMCP(t, pr)
	if err != nil {
		t.Fatalf("err %v", err)
	}
	msgs := assertJSONLines(t, out)
	if len(msgs) != 2 {
		t.Fatalf("want 2 answers, got %d: %s", len(msgs), out)
	}
	if !strings.Contains(out, `"envmgr_overview"`) || !strings.Contains(out, "untrusted") {
		t.Errorf("answers %s", out)
	}
}

func TestRegisteredToolsInMemory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ENVMGR_HOME", home)
	grants := map[string]bool{"hub": true}
	env, err := newEnv(grants, os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if env.Home != home {
		t.Errorf("home %q, want %q", env.Home, home)
	}
	srv := mcpserver.New(mcpserver.Options{Version: "test"})
	registerTools(srv, env)
	for _, version := range []string{mcptest.Latest, mcptest.Legacy} {
		t.Run(version, func(t *testing.T) {
			c := mcptest.Start(t, srv, mcptest.Options{ProtocolVersion: version})
			tools, _, err := c.ListTools(ctx.Background())
			if err != nil {
				t.Fatal(err)
			}
			if len(tools) != len(toolNames) {
				t.Fatalf("tools %+v", tools)
			}
			r, err := c.CallTool(ctx.Background(), "envmgr_overview", nil)
			if err != nil || r.IsError {
				t.Fatalf("call: %v %s", err, r.Raw)
			}
			var o mcpview.OverviewOut
			if err := json.Unmarshal(r.Structured, &o); err != nil {
				t.Fatal(err)
			}
			if len(o.Grants) != 1 || o.Grants[0] != "hub" || o.OS == "" {
				t.Errorf("overview %+v", o)
			}
		})
	}
}

func TestStopSignalEndsCleanly(t *testing.T) {
	t.Setenv("ENVMGR_HOME", t.TempDir())
	got := make(chan chan<- os.Signal, 1)
	oldNotify, oldStop := signalNotify, signalStop
	signalNotify = func(c chan<- os.Signal, _ ...os.Signal) { got <- c }
	signalStop = func(chan<- os.Signal) {}
	t.Cleanup(func() { signalNotify, signalStop = oldNotify, oldStop })

	pr, pw := io.Pipe() // never written: the server waits on stdin
	defer pw.Close()
	done := make(chan error, 1)
	var out bytes.Buffer
	go func() { done <- serve(ctx.Background(), pr, &out, io.Discard, nil, os.Getenv) }()
	sig := <-got
	sig <- os.Interrupt
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("err %v, want a clean stop", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop on the signal")
	}
	if out.Len() != 0 {
		t.Errorf("stdout %q", out.String())
	}
}

// TestHelperProcess is the child of TestRealPipes: it runs `envmgr mcp` on
// the process's own stdin and stdout.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("ENVMGR_MCP_HELPER") != "1" {
		t.Skip("helper process only")
	}
	root := &cobra.Command{Use: "envmgr", SilenceErrors: true}
	CreateCommand(nil, root)
	root.SetArgs([]string{"mcp"})
	os.Exit(exitcode.Report(os.Stderr, root.Execute()))
}

// TestRealPipes runs the command in a child process over OS pipes, so a write
// to os.Stdout anywhere in the process (not only cmd.OutOrStdout) is caught.
func TestRealPipes(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a process")
	}
	for name, tc := range map[string]struct {
		in       string
		wantCode int
		answers  int // -1: any number
	}{
		"session":         {initLine + "\r\n" + notifyLine + "\r\n" + listLine + "\r\n", 0, 2},
		"garbage":         {"garbage\r\n", 1, 0},
		"session garbage": {initLine + "\n" + listLine + "\n\x00junk\n", 1, -1},
		"empty":           {"", 0, 0},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
			cmd.Env = append(os.Environ(), "ENVMGR_MCP_HELPER=1", "ENVMGR_HOME="+t.TempDir())
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			var (
				mu    sync.Mutex
				lines []string
			)
			count := func() int { mu.Lock(); defer mu.Unlock(); return len(lines) }
			read := make(chan struct{})
			go func() {
				sc := bufio.NewScanner(stdout)
				sc.Buffer(make([]byte, 1<<20), 1<<20)
				for sc.Scan() {
					mu.Lock()
					lines = append(lines, sc.Text())
					mu.Unlock()
				}
				close(read)
			}()
			_, _ = io.WriteString(stdin, tc.in)
			if tc.answers > 0 {
				// Close stdin only once the answers are out: EOF ends the
				// session.
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) && count() < tc.answers {
					time.Sleep(20 * time.Millisecond)
				}
			}
			_ = stdin.Close()
			<-read
			err = cmd.Wait()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			if code != tc.wantCode {
				t.Errorf("exit code %d, want %d; stderr %s", code, tc.wantCode, stderr.String())
			}
			assertJSONLines(t, strings.Join(lines, "\n"))
			if tc.answers >= 0 && len(lines) != tc.answers {
				t.Errorf("%d answers, want %d: %q", len(lines), tc.answers, lines)
			}
		})
	}
}
