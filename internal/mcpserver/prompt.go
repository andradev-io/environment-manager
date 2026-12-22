package mcpserver

import (
	"context"
	"fmt"

	"github.com/andradev-io/environment-manager/internal/mcpview"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// PromptArg is one argument of a prompt.
type PromptArg struct {
	Name        string
	Description string
	Required    bool // the SDK refuses a call without it
}

// Prompt is a prompt template. Get returns the messages, each sent as a
// user-role text message, and an optional description.
type Prompt struct {
	Name        string
	Title       string
	Description string
	Args        []PromptArg
	// Get builds the prompt; args holds the client's arguments, unvalidated:
	// Get checks them (and never echoes them unescaped).
	Get func(ctx context.Context, args map[string]string) (description string, messages []string, err error)
}

type promptOut struct {
	desc string
	msgs []string
}

// AddPrompt registers p; it panics on a programming mistake.
func (s *server) AddPrompt(p Prompt) {
	if p.Name == "" || p.Get == nil {
		panic("mcpserver: a Prompt needs Name and Get")
	}
	mp := &mcp.Prompt{Name: p.Name, Title: p.Title, Description: p.Description}
	for _, a := range p.Args {
		mp.Arguments = append(mp.Arguments, &mcp.PromptArgument{Name: a.Name, Description: a.Description, Required: a.Required})
	}
	s.sdk.AddPrompt(mp, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		args := map[string]string{}
		if req.Params != nil {
			for k, v := range req.Params.Arguments {
				args[k] = v
			}
		}
		what := "prompt " + p.Name
		out, err := guard(s, ctx, what, func(ctx context.Context) (promptOut, error) {
			d, m, err := p.Get(ctx, args)
			return promptOut{d, m}, err
		})
		if err != nil {
			return nil, s.rpcError(what, "", err)
		}
		size := len(out.desc)
		res := &mcp.GetPromptResult{Description: out.desc, Messages: []*mcp.PromptMessage{}}
		for _, m := range out.msgs {
			size += len(m)
			res.Messages = append(res.Messages, &mcp.PromptMessage{Role: "user", Content: &mcp.TextContent{Text: m}})
		}
		if size > mcpview.MaxResultBytes {
			s.log.Error("prompt too large", "prompt", p.Name)
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: fmt.Sprintf("the prompt is larger than %d bytes", mcpview.MaxResultBytes)}
		}
		return res, nil
	})
}
