package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/andradev-io/environment-manager/internal/mcpview"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Annotations are the tool hints sent to the client. They are advisory: the
// server enforces read-only behaviour itself, whatever the client does.
type Annotations struct {
	Title       string
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
	// OpenWorld is true when the tool reaches outside envmgr's own files
	// (network, other programs). False for every v1 tool.
	OpenWorld bool
}

// ReadOnly are the annotations of every v1 tool: read-only, not destructive,
// idempotent, closed world.
func ReadOnly() Annotations {
	return Annotations{ReadOnly: true, Idempotent: true}
}

// Tool is a tool definition built by NewTool. The exported fields may be
// changed before Server.AddTool.
type Tool struct {
	Name        string
	Description string
	Annotations Annotations
	// InputSchema, when set, replaces the schema inferred from the input
	// type (to add maxLength, pattern, enum...). It must be a JSON object
	// schema with "type":"object"; arguments are validated against it before
	// they are decoded into the input type.
	InputSchema json.RawMessage

	bind func(s *server, t Tool) (*mcp.Tool, mcp.ToolHandler, error)
}

var toolNameRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,64}$`)

// NewTool defines a tool whose arguments decode into In and whose result is
// Out. In and Out must be structs (their JSON schemas are objects); a field
// without omitempty is required in the schema. The handler returns a
// *mcpview.ToolError for an expected failure; any other error is reported as
// an internal error without its text. Annotations default to ReadOnly().
func NewTool[In, Out any](name, description string, h func(ctx context.Context, in In) (Out, error)) Tool {
	return Tool{
		Name:        name,
		Description: description,
		Annotations: ReadOnly(),
		bind: func(s *server, t Tool) (*mcp.Tool, mcp.ToolHandler, error) {
			in, inResolved, err := inputSchema[In](t.InputSchema)
			if err != nil {
				return nil, nil, fmt.Errorf("input schema: %w", err)
			}
			out, err := jsonschema.For[Out](nil)
			if err != nil {
				return nil, nil, fmt.Errorf("output schema: %w", err)
			}
			if out.Type != "object" {
				return nil, nil, fmt.Errorf("output type must be a struct (schema type object)")
			}
			outResolved, err := out.Resolve(nil)
			if err != nil {
				return nil, nil, fmt.Errorf("output schema: %w", err)
			}
			destructive, openWorld := t.Annotations.Destructive, t.Annotations.OpenWorld
			tool := &mcp.Tool{
				Name:         t.Name,
				Description:  t.Description,
				InputSchema:  in,
				OutputSchema: out,
				Annotations: &mcp.ToolAnnotations{
					Title:           t.Annotations.Title,
					ReadOnlyHint:    t.Annotations.ReadOnly,
					IdempotentHint:  t.Annotations.Idempotent,
					DestructiveHint: &destructive,
					OpenWorldHint:   &openWorld,
				},
			}
			handler := func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				var raw json.RawMessage
				if req != nil && req.Params != nil {
					raw = req.Params.Arguments
				}
				arg, terr := decodeArgs[In](raw, inResolved)
				if terr != nil {
					return errorResult(terr), nil
				}
				outv, err := guard(s, ctx, "tool "+t.Name, func(ctx context.Context) (Out, error) {
					return h(ctx, arg)
				})
				if err != nil {
					return errorResult(s.toolError("tool "+t.Name, err)), nil
				}
				return s.successResult(t.Name, outv, outResolved), nil
			}
			return tool, handler, nil
		},
	}
}

// AddTool registers t; it panics on a programming mistake.
func (s *server) AddTool(t Tool) {
	if t.bind == nil {
		panic("mcpserver: AddTool needs a Tool built by NewTool")
	}
	if !toolNameRe.MatchString(t.Name) {
		panic(fmt.Sprintf("mcpserver: invalid tool name %q", t.Name))
	}
	if s.names[t.Name] {
		panic(fmt.Sprintf("mcpserver: tool %q added twice", t.Name))
	}
	tool, h, err := t.bind(s, t)
	if err != nil {
		panic(fmt.Sprintf("mcpserver: tool %q: %v", t.Name, err))
	}
	s.names[t.Name] = true
	s.sdk.AddTool(tool, h)
}

// inputSchema returns the schema of In, or the override.
func inputSchema[In any](override json.RawMessage) (*jsonschema.Schema, *jsonschema.Resolved, error) {
	var sch *jsonschema.Schema
	if len(override) > 0 {
		sch = new(jsonschema.Schema)
		if err := json.Unmarshal(override, sch); err != nil {
			return nil, nil, err
		}
	} else {
		var err error
		if sch, err = jsonschema.For[In](nil); err != nil {
			return nil, nil, err
		}
	}
	if sch.Type != "object" {
		return nil, nil, fmt.Errorf(`must have "type":"object"`)
	}
	resolved, err := sch.Resolve(nil)
	if err != nil {
		return nil, nil, err
	}
	return sch, resolved, nil
}

// decodeArgs validates raw against the input schema and decodes it into In.
// Missing or null arguments are an empty object.
func decodeArgs[In any](raw json.RawMessage, resolved *jsonschema.Resolved) (In, *mcpview.ToolError) {
	var in In
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		raw = []byte("{}")
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return in, badArgs("the arguments are not valid JSON")
	}
	if _, ok := generic.(map[string]any); !ok {
		return in, badArgs("the arguments must be a JSON object")
	}
	if err := resolved.Validate(generic); err != nil {
		// The validator's text may quote the arguments: escaped and capped.
		e := badArgs("the arguments do not match the tool's input schema")
		e.Hint = mcpview.Escape(err.Error(), mcpview.MaxTextRunes)
		return in, e
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, badArgs("the arguments do not match the tool's input types")
	}
	return in, nil
}

func badArgs(msg string) *mcpview.ToolError {
	return mcpview.Err(mcpview.CodeInvalidArgument, msg)
}

// errorResult is the isError result for e: one text block holding
// {"error":{"code","message","hint"}} and no structured content.
func errorResult(e *mcpview.ToolError) *mcp.CallToolResult {
	b, err := json.Marshal(struct {
		Error *mcpview.ToolError `json:"error"`
	}{e})
	if err != nil { // cannot happen: three strings
		b = []byte(`{"error":{"code":"internal","message":"internal error"}}`)
	}
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(b)}}}
}

// successResult marshals v, checks it against the output schema and the size
// cap, and sends it as structuredContent plus the same JSON as text.
func (s *server) successResult(name string, v any, outResolved *jsonschema.Resolved) *mcp.CallToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		s.log.Error("tool output does not marshal", "tool", name, "error", fmt.Sprintf("%T", err))
		return errorResult(mcpview.Err(mcpview.CodeInternal, "internal error"))
	}
	if len(b) > mcpview.MaxResultBytes {
		e := mcpview.Err(mcpview.CodeInvalidArgument, fmt.Sprintf("the result is larger than %d bytes", mcpview.MaxResultBytes))
		e.Hint = "ask for fewer items (a smaller limit) or for one item at a time"
		return errorResult(e)
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil || outResolved.Validate(generic) != nil {
		// A drifted DTO: never send output its own schema does not allow.
		s.log.Error("tool output does not match its schema", "tool", name)
		return errorResult(mcpview.Err(mcpview.CodeInternal, "internal error"))
	}
	return &mcp.CallToolResult{
		Content:           []mcp.Content{&mcp.TextContent{Text: string(b)}},
		StructuredContent: json.RawMessage(b),
	}
}
