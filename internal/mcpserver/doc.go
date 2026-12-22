// Package mcpserver is envmgr's thin layer over the MCP Go SDK
// (github.com/modelcontextprotocol/go-sdk, pinned in go.mod). Only this
// package imports the SDK, so swapping it for an in-house server is a
// one-package change. Callers see Server, Tool, Resource and Prompt.
//
// The wrapper enforces, for every tool, resource and prompt call: a deadline
// (Options.Timeout, default 10 s, ENVMGR_MCP_TIMEOUT), a result cap
// (mcpview.MaxResultBytes), panic recovery into an internal error, and the
// error shape {"error":{"code","message","hint"}} for a tool error. A tool's
// output is sent as structuredContent and as one text block of the same JSON.
//
// SDK facts checked in the module cache for v1.9.1 (2026-12-22):
//
//   - Licence: LICENSE holds Apache-2.0, with a note that older contributions
//     not yet relicensed stay MIT (the MIT text follows).
//   - Typed tools: mcp.AddTool[In, Out](s, *mcp.Tool, ToolHandlerFor[In, Out])
//     infers schemas with github.com/google/jsonschema-go (structs get
//     additionalProperties:false; fields without omitempty/omitzero are
//     required; slices are ["null","array"]). It validates input itself and
//     returns its own plain-text isError result on a bad argument, so this
//     package uses the untyped s.AddTool(*mcp.Tool, mcp.ToolHandler) and does
//     the inference, validation and output marshalling here, to keep one error
//     shape and to apply the size cap before anything is sent.
//   - mcp.ToolAnnotations: ReadOnlyHint bool, IdempotentHint bool,
//     DestructiveHint *bool (default true), OpenWorldHint *bool (default
//     true), Title. The pointers are always set here, so false is explicit.
//   - mcp.CallToolResult: Content []Content, StructuredContent any, IsError.
//   - Transports: mcp.StdioTransport (os.Stdin/os.Stdout only),
//     mcp.IOTransport{Reader, Writer} (newline-delimited JSON, CR LF accepted,
//     16 MiB frame cap), mcp.NewInMemoryTransports (net.Pipe). Serve uses
//     IOTransport so the command can pass its own streams. Malformed input
//     ends the session (the read loop stops on the first decode error); no
//     error frame is written for it.
//   - Protocol revisions: SupportedProtocolVersions() is 2026-07-28,
//     2025-11-25, 2025-06-18, 2025-03-26, 2024-11-05. The server answers both
//     server/discover (2026-07-28, stateless) and the legacy initialize
//     handshake (negotiated down to 2025-11-25 or older). The client tries
//     discover first and falls back to initialize; ClientSessionOptions
//     .ProtocolVersion picks the era (mcptest uses it to test both).
//   - mcp.ServerOptions.Instructions is returned by both initialize and
//     server/discover. ServerOptions.Capabilities nil means {"logging":{}};
//     this package sets an empty one so no logging capability is advertised
//     (tools/resources/prompts capabilities are inferred when added).
//   - Resources: s.AddResource(*mcp.Resource, ResourceHandler) and
//     s.AddResourceTemplate(*mcp.ResourceTemplate, ResourceHandler) (RFC 6570
//     templates via github.com/yosida95/uritemplate/v3; an unknown URI is
//     answered with mcp.ResourceNotFoundError). Prompts: s.AddPrompt(
//     *mcp.Prompt, PromptHandler); a missing required argument is refused by
//     the SDK before the handler runs.
//   - The SDK logs through ServerOptions.Logger (a *slog.Logger). It logs a
//     clean stop (context cancelled) at error level, so this package gives it
//     a discard logger and logs its own events to Options.Log (stderr);
//     nothing is ever logged to stdout.
package mcpserver
