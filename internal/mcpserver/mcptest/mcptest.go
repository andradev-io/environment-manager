// Package mcptest runs an MCP client against an mcpserver.Server in memory,
// over the same newline-delimited JSON framing as stdio (two io.Pipes into
// Server.Serve). Only tests import it; it keeps the SDK out of their code.
package mcptest

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/andradev-io/environment-manager/internal/mcpserver"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Protocol revisions a test may ask for.
const (
	Latest = "2026-07-28" // server/discover, no initialize
	Legacy = "2025-11-25" // initialize handshake
)

// Options of Start.
type Options struct {
	// ProtocolVersion is the revision the client asks for; Latest when empty.
	ProtocolVersion string
}

// Client is a connected test client.
type Client struct {
	t       testing.TB
	session *mcp.ClientSession
}

// Start serves srv in memory and connects a client (initialize or discover
// done). Cleanup closes the client and waits for Serve to return.
func Start(t testing.TB, srv mcpserver.Server, o Options) *Client {
	t.Helper()
	if o.ProtocolVersion == "" {
		o.ProtocolVersion = Latest
	}
	c2sR, c2sW := io.Pipe() // client -> server
	s2cR, s2cW := io.Pipe() // server -> client
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		err := srv.Serve(ctx, c2sR, s2cW)
		_ = s2cW.Close()
		served <- err
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "mcptest", Version: "0"}, nil)
	session, err := client.Connect(ctx, &mcp.IOTransport{Reader: s2cR, Writer: c2sW},
		&mcp.ClientSessionOptions{ProtocolVersion: o.ProtocolVersion})
	if err != nil {
		cancel()
		t.Fatalf("mcptest: connect: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		_ = c2sW.Close()
		select {
		case err := <-served:
			if err != nil {
				t.Errorf("mcptest: Serve returned %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Errorf("mcptest: Serve did not return after the client closed")
		}
		cancel()
	})
	return &Client{t: t, session: session}
}

// Init is what the server said about itself in initialize or discover.
type Init struct {
	ProtocolVersion string
	Instructions    string
	Name, Version   string
	Raw             json.RawMessage // the whole result, marshalled
}

// Init returns the initialize (or discover) result.
func (c *Client) Init() Init {
	r := c.session.InitializeResult()
	raw, _ := json.Marshal(r)
	out := Init{ProtocolVersion: r.ProtocolVersion, Instructions: r.Instructions, Raw: raw}
	if r.ServerInfo != nil {
		out.Name, out.Version = r.ServerInfo.Name, r.ServerInfo.Version
	}
	return out
}

// ToolInfo is one entry of tools/list.
type ToolInfo struct {
	Name         string
	Description  string
	InputSchema  json.RawMessage
	OutputSchema json.RawMessage
	Annotations  json.RawMessage
}

// ListTools returns every tool, and the raw list result.
func (c *Client) ListTools(ctx context.Context) ([]ToolInfo, json.RawMessage, error) {
	res, err := c.session.ListTools(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	raw, _ := json.Marshal(res)
	var out []ToolInfo
	for _, t := range res.Tools {
		in, _ := json.Marshal(t.InputSchema)
		var outSchema json.RawMessage
		if t.OutputSchema != nil {
			outSchema, _ = json.Marshal(t.OutputSchema)
		}
		ann, _ := json.Marshal(t.Annotations)
		out = append(out, ToolInfo{Name: t.Name, Description: t.Description, InputSchema: in, OutputSchema: outSchema, Annotations: ann})
	}
	return out, raw, nil
}

// CallResult is a tools/call result.
type CallResult struct {
	IsError    bool
	Structured json.RawMessage // structuredContent, nil when absent
	Text       []string        // text blocks
	Raw        json.RawMessage // the whole result, marshalled
}

// CallTool calls a tool; args is marshalled as the arguments (nil = none). A
// JSON-RPC error (unknown tool, protocol error) is the error result.
func (c *Client) CallTool(ctx context.Context, name string, args any) (*CallResult, error) {
	res, err := c.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(res)
	out := &CallResult{IsError: res.IsError, Raw: raw}
	if res.StructuredContent != nil {
		out.Structured, _ = json.Marshal(res.StructuredContent)
	}
	for _, ct := range res.Content {
		if tc, ok := ct.(*mcp.TextContent); ok {
			out.Text = append(out.Text, tc.Text)
		}
	}
	return out, nil
}

// ReadResource returns the text of each content of a resource, and the raw
// result.
func (c *Client) ReadResource(ctx context.Context, uri string) ([]string, json.RawMessage, error) {
	res, err := c.session.ReadResource(ctx, &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		return nil, nil, err
	}
	raw, _ := json.Marshal(res)
	var out []string
	for _, ct := range res.Contents {
		out = append(out, ct.Text)
	}
	return out, raw, nil
}

// ListResources returns the URIs of the static resources and the templates.
func (c *Client) ListResources(ctx context.Context) (uris, templates []string, err error) {
	rs, err := c.session.ListResources(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rs.Resources {
		uris = append(uris, r.URI)
	}
	ts, err := c.session.ListResourceTemplates(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range ts.ResourceTemplates {
		templates = append(templates, t.URITemplate)
	}
	return uris, templates, nil
}

// GetPrompt returns the text of each message of a prompt, and the raw result.
func (c *Client) GetPrompt(ctx context.Context, name string, args map[string]string) ([]string, json.RawMessage, error) {
	res, err := c.session.GetPrompt(ctx, &mcp.GetPromptParams{Name: name, Arguments: args})
	if err != nil {
		return nil, nil, err
	}
	raw, _ := json.Marshal(res)
	var out []string
	for _, m := range res.Messages {
		if tc, ok := m.Content.(*mcp.TextContent); ok {
			out = append(out, tc.Text)
		}
	}
	return out, raw, nil
}

// ListPrompts returns the prompt names.
func (c *Client) ListPrompts(ctx context.Context) ([]string, error) {
	res, err := c.session.ListPrompts(ctx, nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, p := range res.Prompts {
		out = append(out, p.Name)
	}
	return out, nil
}
