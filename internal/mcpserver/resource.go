package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/mcpview"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/yosida95/uritemplate/v3"
)

// Resource is a static resource (URI set) or a resource template (Template
// set, RFC 6570, such as "envmgr://profiles/{name}"); exactly one of the two.
type Resource struct {
	URI         string
	Template    string
	Name        string
	Title       string
	Description string
	MIMEType    string // "application/json" when empty
	// Read returns the resource for uri; vars holds the template's variables
	// (nil for a static resource), unvalidated: Read checks them. A string or
	// []byte result is sent as is; anything else is sent as JSON. A
	// *mcpview.ToolError with code not_found answers "resource not found".
	Read func(ctx context.Context, uri string, vars map[string]string) (any, error)
}

// AddResource registers r; it panics on a programming mistake.
func (s *server) AddResource(r Resource) {
	if (r.URI == "") == (r.Template == "") {
		panic("mcpserver: a Resource needs exactly one of URI and Template")
	}
	if r.Name == "" || r.Read == nil {
		panic("mcpserver: a Resource needs Name and Read")
	}
	if r.MIMEType == "" {
		r.MIMEType = "application/json"
	}
	if r.URI != "" {
		s.sdk.AddResource(&mcp.Resource{
			URI: r.URI, Name: r.Name, Title: r.Title, Description: r.Description, MIMEType: r.MIMEType,
		}, s.resourceHandler(r, nil))
		return
	}
	tmpl, err := uritemplate.New(r.Template)
	if err != nil {
		panic(fmt.Sprintf("mcpserver: resource template %q: %v", r.Template, err))
	}
	s.sdk.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: r.Template, Name: r.Name, Title: r.Title, Description: r.Description, MIMEType: r.MIMEType,
	}, s.resourceHandler(r, tmpl))
}

func (s *server) resourceHandler(r Resource, tmpl *uritemplate.Template) mcp.ResourceHandler {
	return func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		uri := req.Params.URI
		var vars map[string]string
		if tmpl != nil {
			vals := tmpl.Match(uri)
			if vals == nil {
				return nil, mcp.ResourceNotFoundError(mcpview.Escape(uri, 0))
			}
			vars = make(map[string]string, len(vals))
			for k, v := range vals {
				vars[k] = v.String()
			}
		}
		what := "resource " + r.Name
		v, err := guard(s, ctx, what, func(ctx context.Context) (any, error) { return r.Read(ctx, uri, vars) })
		if err != nil {
			return nil, s.rpcError(what, uri, err)
		}
		var text string
		switch x := v.(type) {
		case string:
			text = x
		case []byte:
			text = string(x)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				s.log.Error("resource does not marshal", "resource", r.Name)
				return nil, internalRPC()
			}
			text = string(b)
		}
		if len(text) > mcpview.MaxResultBytes {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams,
				Message: fmt.Sprintf("the resource is larger than %d bytes; use the matching tool with a limit", mcpview.MaxResultBytes)}
		}
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: r.MIMEType, Text: text}}}, nil
	}
}

// rpcError maps a resource or prompt handler error to a JSON-RPC error (these
// methods have no isError result).
func (s *server) rpcError(what, uri string, err error) error {
	te := s.toolError(what, err)
	switch te.Code {
	case mcpview.CodeNotFound:
		if uri != "" {
			return mcp.ResourceNotFoundError(mcpview.Escape(uri, 0))
		}
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: te.Message}
	case mcpview.CodeInvalidArgument, mcpview.CodeGrantRequired:
		return &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: te.Message}
	case mcpview.CodeInternal:
		return internalRPC()
	default:
		return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: te.Message}
	}
}

func internalRPC() error {
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
}
