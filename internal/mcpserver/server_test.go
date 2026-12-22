package mcpserver_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/andradev-io/environment-manager/internal/mcpserver/mcptest"
	"github.com/andradev-io/environment-manager/internal/mcpview"
)

type echoIn struct {
	Name  string `json:"name"`
	Limit int    `json:"limit,omitempty"`
}

type echoOut struct {
	Name  string   `json:"name"`
	Items []string `json:"items"`
}

const canary = "canary-value-1"

func testServer(t *testing.T, timeout time.Duration) mcpserver.Server {
	t.Helper()
	srv := mcpserver.New(mcpserver.Options{Version: "test", Timeout: timeout})
	srv.AddTool(mcpserver.NewTool("echo", "Echoes the name.", func(_ context.Context, in echoIn) (echoOut, error) {
		return echoOut{Name: in.Name, Items: []string{"a", "b"}}, nil
	}))
	srv.AddTool(mcpserver.NewTool("missing", "Always not found.", func(_ context.Context, _ struct{}) (echoOut, error) {
		return echoOut{}, &mcpview.ToolError{Code: mcpview.CodeNotFound, Message: "no profile named dev9", Hint: "list the profiles"}
	}))
	srv.AddTool(mcpserver.NewTool("plainerr", "Fails with a plain error.", func(_ context.Context, _ struct{}) (echoOut, error) {
		return echoOut{}, errors.New("open C:/secret/" + canary)
	}))
	srv.AddTool(mcpserver.NewTool("nilerr", "Returns a nil *ToolError as its error.", func(_ context.Context, _ struct{}) (echoOut, error) {
		var te *mcpview.ToolError
		return echoOut{Name: "ok", Items: []string{}}, te
	}))
	srv.AddTool(mcpserver.NewTool("boom", "Panics.", func(_ context.Context, _ struct{}) (echoOut, error) {
		panic(canary)
	}))
	srv.AddTool(mcpserver.NewTool("slow", "Ignores its context.", func(_ context.Context, _ struct{}) (echoOut, error) {
		time.Sleep(2 * time.Second)
		return echoOut{Name: "late"}, nil
	}))
	srv.AddTool(mcpserver.NewTool("huge", "Returns too much.", func(_ context.Context, _ struct{}) (echoOut, error) {
		items := make([]string, 0, 2000)
		for range 2000 {
			items = append(items, strings.Repeat("x", 64))
		}
		return echoOut{Items: items}, nil
	}))
	srv.AddResource(mcpserver.Resource{URI: "envmgr://about/safety", Name: "safety", MIMEType: "text/plain",
		Read: func(context.Context, string, map[string]string) (any, error) { return "no values, ever", nil }})
	srv.AddResource(mcpserver.Resource{Template: "envmgr://profiles/{name}", Name: "profile",
		Read: func(_ context.Context, _ string, vars map[string]string) (any, error) {
			if vars["name"] != "dev" {
				return nil, mcpview.Err(mcpview.CodeNotFound, "no such profile")
			}
			return echoOut{Name: vars["name"], Items: []string{}}, nil
		}})
	srv.AddPrompt(mcpserver.Prompt{Name: "explain-profile-switch", Args: []mcpserver.PromptArg{{Name: "name", Required: true}},
		Get: func(_ context.Context, args map[string]string) (string, []string, error) {
			return "switch", []string{"preview use of " + mcpview.Escape(args["name"], 64)}, nil
		}})
	return srv
}

func errorOf(t *testing.T, r *mcptest.CallResult) mcpview.ToolError {
	t.Helper()
	if !r.IsError {
		t.Fatalf("want an isError result, got %s", r.Raw)
	}
	if r.Structured != nil {
		t.Fatalf("an error result must carry no structuredContent: %s", r.Raw)
	}
	if len(r.Text) != 1 {
		t.Fatalf("want one text block, got %d: %s", len(r.Text), r.Raw)
	}
	var body struct {
		Error mcpview.ToolError `json:"error"`
	}
	dec := json.NewDecoder(strings.NewReader(r.Text[0]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		t.Fatalf("error text %q: %v", r.Text[0], err)
	}
	return body.Error
}

func TestRoundTripBothProtocolEras(t *testing.T) {
	for _, version := range []string{mcptest.Latest, mcptest.Legacy} {
		t.Run(version, func(t *testing.T) {
			c := mcptest.Start(t, testServer(t, time.Second), mcptest.Options{ProtocolVersion: version})
			init := c.Init()
			if init.ProtocolVersion != version {
				t.Errorf("negotiated %q, want %q", init.ProtocolVersion, version)
			}
			if init.Instructions != mcpserver.Instructions || !strings.Contains(init.Instructions, "untrusted") {
				t.Errorf("instructions = %q", init.Instructions)
			}
			if init.Name != "envmgr" || init.Version != "test" {
				t.Errorf("server info %q %q", init.Name, init.Version)
			}
			if strings.Contains(string(init.Raw), `"logging"`) {
				t.Errorf("logging capability advertised: %s", init.Raw)
			}
			ctx := context.Background()
			tools, _, err := c.ListTools(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var echo *mcptest.ToolInfo
			for i := range tools {
				if tools[i].Name == "echo" {
					echo = &tools[i]
				}
			}
			if echo == nil {
				t.Fatalf("echo not listed: %+v", tools)
			}
			var ann map[string]any
			if err := json.Unmarshal(echo.Annotations, &ann); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false}
			for k, v := range want {
				if ann[k] != v {
					t.Errorf("annotation %s = %v, want %v (%s)", k, ann[k], v, echo.Annotations)
				}
			}
			var in map[string]any
			if err := json.Unmarshal(echo.InputSchema, &in); err != nil {
				t.Fatal(err)
			}
			if in["type"] != "object" || in["additionalProperties"] != false {
				t.Errorf("input schema %s", echo.InputSchema)
			}
			if len(echo.OutputSchema) == 0 {
				t.Errorf("no output schema")
			}

			r, err := c.CallTool(ctx, "echo", map[string]any{"name": "dev"})
			if err != nil {
				t.Fatal(err)
			}
			if r.IsError || len(r.Text) != 1 {
				t.Fatalf("result %s", r.Raw)
			}
			var fromText, fromStruct echoOut
			if err := json.Unmarshal([]byte(r.Text[0]), &fromText); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(r.Structured, &fromStruct); err != nil {
				t.Fatal(err)
			}
			if fromText.Name != "dev" || fromStruct.Name != "dev" || len(fromStruct.Items) != 2 {
				t.Errorf("text %+v structured %+v", fromText, fromStruct)
			}
		})
	}
}

func TestToolErrors(t *testing.T) {
	c := mcptest.Start(t, testServer(t, 200*time.Millisecond), mcptest.Options{})
	ctx := context.Background()
	call := func(name string, args any) *mcptest.CallResult {
		t.Helper()
		r, err := c.CallTool(ctx, name, args)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.Contains(string(r.Raw), canary) {
			t.Errorf("%s leaked the canary: %s", name, r.Raw)
		}
		return r
	}

	if e := errorOf(t, call("missing", nil)); e.Code != mcpview.CodeNotFound || e.Message != "no profile named dev9" || e.Hint != "list the profiles" {
		t.Errorf("missing: %+v", e)
	}
	if e := errorOf(t, call("plainerr", nil)); e.Code != mcpview.CodeInternal || e.Message != "internal error" {
		t.Errorf("plainerr: %+v", e)
	}
	if r := call("nilerr", nil); r.IsError || !strings.Contains(string(r.Structured), `"ok"`) {
		t.Errorf("a nil *ToolError must count as success: %s", r.Raw)
	}
	if e := errorOf(t, call("boom", nil)); e.Code != mcpview.CodeInternal {
		t.Errorf("boom: %+v", e)
	}
	start := time.Now()
	if e := errorOf(t, call("slow", nil)); e.Code != mcpview.CodeTimeout {
		t.Errorf("slow: %+v", e)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Errorf("the deadline was not enforced: %s", d)
	}
	if e := errorOf(t, call("huge", nil)); e.Code != mcpview.CodeInvalidArgument || !strings.Contains(e.Message, "65536") {
		t.Errorf("huge: %+v", e)
	}
	if e := errorOf(t, call("echo", map[string]any{"name": "dev", "extra": canary})); e.Code != mcpview.CodeInvalidArgument {
		t.Errorf("unknown key: %+v", e)
	}
	if e := errorOf(t, call("echo", map[string]any{"name": 3})); e.Code != mcpview.CodeInvalidArgument {
		t.Errorf("wrong type: %+v", e)
	}
	if e := errorOf(t, call("echo", nil)); e.Code != mcpview.CodeInvalidArgument {
		t.Errorf("missing required: %+v", e)
	}
	if _, err := c.CallTool(ctx, "nope", nil); err == nil {
		t.Errorf("an unknown tool must be a JSON-RPC error")
	}
}

func TestResourcesAndPrompts(t *testing.T) {
	c := mcptest.Start(t, testServer(t, time.Second), mcptest.Options{})
	ctx := context.Background()
	uris, templates, err := c.ListResources(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(uris) != 1 || uris[0] != "envmgr://about/safety" || len(templates) != 1 || templates[0] != "envmgr://profiles/{name}" {
		t.Errorf("resources %v %v", uris, templates)
	}
	texts, _, err := c.ReadResource(ctx, "envmgr://about/safety")
	if err != nil || len(texts) != 1 || texts[0] != "no values, ever" {
		t.Errorf("safety: %v %v", texts, err)
	}
	texts, _, err = c.ReadResource(ctx, "envmgr://profiles/dev")
	if err != nil || len(texts) != 1 || !strings.Contains(texts[0], `"name":"dev"`) {
		t.Errorf("profile: %v %v", texts, err)
	}
	if _, _, err := c.ReadResource(ctx, "envmgr://profiles/other"); err == nil {
		t.Errorf("a missing profile resource must be an error")
	}
	if _, _, err := c.ReadResource(ctx, "envmgr://nothing"); err == nil {
		t.Errorf("an unknown resource must be an error")
	}
	names, err := c.ListPrompts(ctx)
	if err != nil || len(names) != 1 {
		t.Fatalf("prompts %v %v", names, err)
	}
	msgs, _, err := c.GetPrompt(ctx, "explain-profile-switch", map[string]string{"name": "dev"})
	if err != nil || len(msgs) != 1 || msgs[0] != "preview use of dev" {
		t.Errorf("prompt %v %v", msgs, err)
	}
	if _, _, err := c.GetPrompt(ctx, "explain-profile-switch", nil); err == nil {
		t.Errorf("a missing required prompt argument must be an error")
	}
}

func TestServeEndsOnEOFAndOnGarbage(t *testing.T) {
	srv := testServer(t, time.Second)
	var out bytes.Buffer
	if err := srv.Serve(context.Background(), strings.NewReader(""), &out); err != nil {
		t.Errorf("EOF: %v", err)
	}
	if out.Len() != 0 {
		t.Errorf("EOF wrote %q", out.String())
	}
	out.Reset()
	if err := srv.Serve(context.Background(), strings.NewReader("garbage\n{not json\n"), &out); err == nil {
		t.Errorf("garbage must end Serve with an error")
	}
	if out.Len() != 0 {
		t.Errorf("garbage wrote %q", out.String())
	}
}

func TestServeStopsWhenCancelled(t *testing.T) {
	srv := testServer(t, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	blocked := blockingReader{make(chan struct{})}
	defer close(blocked.c)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, blocked, &bytes.Buffer{}) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop after cancel")
	}
}

type blockingReader struct{ c chan struct{} }

func (b blockingReader) Read([]byte) (int, error) {
	<-b.c
	return 0, context.Canceled
}

func TestTimeoutFromEnv(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == mcpserver.TimeoutEnv {
				return v
			}
			return ""
		}
	}
	if d, err := mcpserver.TimeoutFromEnv(env("")); err != nil || d != mcpserver.DefaultTimeout {
		t.Errorf("empty: %v %v", d, err)
	}
	if d, err := mcpserver.TimeoutFromEnv(env("2m")); err != nil || d != 2*time.Minute {
		t.Errorf("2m: %v %v", d, err)
	}
	for _, bad := range []string{"10", "abc", "0s", "-1s", "11m"} {
		if _, err := mcpserver.TimeoutFromEnv(env(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAddToolRefusesMistakes(t *testing.T) {
	mustPanic := func(name string, f func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s: no panic", name)
			}
		}()
		f()
	}
	srv := mcpserver.New(mcpserver.Options{})
	ok := mcpserver.NewTool("t1", "d", func(context.Context, struct{}) (echoOut, error) { return echoOut{}, nil })
	srv.AddTool(ok)
	mustPanic("duplicate", func() { srv.AddTool(ok) })
	mustPanic("bad name", func() {
		srv.AddTool(mcpserver.NewTool("bad name", "d", func(context.Context, struct{}) (echoOut, error) { return echoOut{}, nil }))
	})
	mustPanic("non-object output", func() {
		srv.AddTool(mcpserver.NewTool("t2", "d", func(context.Context, struct{}) ([]string, error) { return nil, nil }))
	})
	mustPanic("bare Tool", func() { srv.AddTool(mcpserver.Tool{Name: "t3"}) })
	over := mcpserver.NewTool("t4", "d", func(context.Context, echoIn) (echoOut, error) { return echoOut{}, nil })
	over.InputSchema = json.RawMessage(`{"type":"array"}`)
	mustPanic("non-object input override", func() { srv.AddTool(over) })
}

func TestInputSchemaOverrideIsEnforced(t *testing.T) {
	srv := mcpserver.New(mcpserver.Options{})
	tool := mcpserver.NewTool("named", "d", func(_ context.Context, in echoIn) (echoOut, error) {
		return echoOut{Name: in.Name}, nil
	})
	tool.InputSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["name"],
		"properties":{"name":{"type":"string","maxLength":64,"pattern":"^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$"}}}`)
	srv.AddTool(tool)
	c := mcptest.Start(t, srv, mcptest.Options{})
	r, err := c.CallTool(context.Background(), "named", map[string]any{"name": "../etc"})
	if err != nil {
		t.Fatal(err)
	}
	if e := errorOf(t, r); e.Code != mcpview.CodeInvalidArgument {
		t.Errorf("pattern not enforced: %+v", e)
	}
	r, err = c.CallTool(context.Background(), "named", map[string]any{"name": "dev"})
	if err != nil || r.IsError {
		t.Fatalf("valid call: %v %s", err, r.Raw)
	}
}
