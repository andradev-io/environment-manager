# Use and extend the MCP server (`envmgr mcp`)

What it is and its safety model: `.claude/docs/mcp.md`. The server is read-only, never returns values, needs no network, token or admin rights.

## 1. Connect Claude Code

From the Claude Code docs (https://code.claude.com/docs/en/mcp, checked 2026-12-22), the form is `claude mcp add [options] <name> -- <command> [args...]`; everything after `--` is passed to the server unchanged:

```bash
claude mcp add --transport stdio envmgr -- envmgr mcp
```

- Use another home: `claude mcp add --transport stdio --env ENVMGR_HOME=/path/to/home envmgr -- envmgr mcp`. Keep another option (here `--transport stdio`) between `--env` and the server name, or the CLI reads the name as another `KEY=value` pair.
- A longer deadline: `--env ENVMGR_MCP_TIMEOUT=30s`. Grants are extra server arguments: `-- envmgr mcp --allow hub` (no v1 tool uses a grant yet).
- `--scope project` writes the server to the project's `.mcp.json`, `--scope user` makes it available in all your projects; the default is local.
- Check it: `claude mcp list`, `claude mcp get envmgr`, or `/mcp` inside Claude Code. The `Added ...` line only means the configuration was saved.
- On Windows, if Claude Code does not find `envmgr`, give the full path to `envmgr.exe` after `--`.

## 2. Connect Claude Desktop

Edit `claude_desktop_config.json` (Settings, Developer, Edit Config) and restart Claude Desktop:

```json
{
  "mcpServers": {
    "envmgr": {
      "command": "envmgr",
      "args": ["mcp"],
      "env": { "ENVMGR_MCP_TIMEOUT": "10s" }
    }
  }
}
```

`env` is optional; add `"ENVMGR_HOME": "..."` there to point at another home. On Windows use the full path in `command` (`"C:\\Users\\you\\bin\\envmgr.exe"`) when the app's `PATH` differs from your shell's. The menu path and the file's location are from memory, not checked against the Claude Desktop docs for this repo: confirm them there.

## 3. Try it against a temp home

Never point a trial at your real home. Create a throwaway home with one profile, then connect a client with `ENVMGR_HOME` set to it (sections 1 and 2) or run the raw smoke below.

PowerShell:

```powershell
$env:ENVMGR_HOME = Join-Path $env:TEMP "envmgr-mcp-trial"
New-Item -ItemType Directory -Force $env:ENVMGR_HOME | Out-Null
envmgr set demo API_URL http://localhost:8080
envmgr list
```

bash:

```bash
export ENVMGR_HOME="$(mktemp -d)"
envmgr set demo API_URL http://localhost:8080
envmgr list
```

## 4. Manual smoke over stdin (raw JSON-RPC)

One JSON-RPC message per line. The server stops on stdin EOF and drops answers still being computed, so keep stdin open for a moment after the last request. The lines below use the legacy `initialize` handshake (2025-11-25); the 2026-07-28 `server/discover` era is covered by the Go tests, not by this smoke.

bash (run with the temp home of section 3):

```bash
{
  echo '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}'
  echo '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  echo '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"envmgr_profile_get","arguments":{"name":"demo"}}}'
  sleep 1
} | envmgr mcp; echo "exit=$?"
```

Expected: the `initialize` result (with the server's instructions) and a result whose `structuredContent` is `{"name":"demo","varNames":["API_URL"],"referenceNames":[],"hostsEntryCount":0,"source":null}`, no value, exit 0. Answers may arrive out of order (match them by `id`). Swap the call for `{"name":"nope"}` to see an `isError` result with code `not_found`.

PowerShell (Windows PowerShell 5.1 sends piped input to a native program only when the pipeline ends, then closes stdin, so the answers are lost; drive the process directly):

```powershell
$psi = New-Object System.Diagnostics.ProcessStartInfo (Get-Command envmgr).Source, 'mcp'
$psi.UseShellExecute = $false; $psi.RedirectStandardInput = $true; $psi.RedirectStandardOutput = $true
$p = [System.Diagnostics.Process]::Start($psi)
$p.StandardInput.WriteLine('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"smoke","version":"0"}}}')
$p.StandardInput.WriteLine('{"jsonrpc":"2.0","method":"notifications/initialized"}')
$p.StandardInput.WriteLine('{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"envmgr_profiles_list","arguments":{}}}')
Start-Sleep -Seconds 1
$p.StandardInput.Close()
$p.StandardOutput.ReadToEnd()
$p.WaitForExit(); "exit=$($p.ExitCode)"
```

Also check: `echo garbage | envmgr mcp` prints nothing on stdout, an error on stderr, and exits 1; `envmgr mcp --allow nope` exits 2.

Interop checklist still to record (not done yet): Claude Code and Claude Desktop each list the 10 tools, `envmgr_overview` answers, a profile with a gopass reference shows only names, the `diagnose-environment` prompt runs.

## 5. Add a tool

Follow `.claude/plans/mcp-server.md` section 3 before deciding what the tool returns. A tool that spawns a process, touches the network or the credential store, or writes anything is not a v1 tool: it needs an owner decision and, if opt-in, a grant.

1. **DTO in `internal/mcpview`.** Write `XxxIn` and `XxxOut` structs with named fields and `json` tags; fields without `omitempty` are required in the inferred schema, so mark optional ones. Add a `jsonschema:"..."` description to each field. Never a value, a reference path, a raw `profile.Profile` or a map of values. Text from outside envmgr (files, servers, other machines) goes only under an `Untrusted` struct field tagged `json:"untrusted"`, through `mcpview.Escape`.
2. **Collector.** `func Xxx(ctx context.Context, env Env, in XxxIn) (XxxOut, *ToolError)`. Read only through `Env` (store, selector, home, hosts path, config cache); never the process environment for state. Return `Err(CodeNotFound|CodeInvalidArgument|..., "envmgr-written message")` and never echo the caller's input or file text in the message. Check `ctxErr(ctx)` in loops. Use `Page` for lists and keep the result under `MaxResultBytes`. Do not import the SDK or any writer or install package.
3. **Register** in `commands/envmgr/mcp/register.go`: add an entry to `tools(env)` with `tool(env, "envmgr_<noun>_<verb>", description, schema, mcpview.Xxx)` and the name to `toolNames`. The description must contain "Never returns values" (`TestToolsList` checks it). An opt-in tool is added only when `env.Granted("<grant>")` is true (and the grant added to `knownGrants` in `mcp.go`).
4. **Schema.** If the input has strings or numbers, pass an explicit JSON schema built from the shared fragments (`nameProp`, `limitProp`, `cursorProp`, the name patterns): `additionalProperties: false`, every string with `maxLength` and a `pattern` or `enum`, integers with bounds. With no input use `""` (the empty struct's inferred schema). The wrapper validates arguments against it before decoding.
5. **Tests.**
   - In `internal/mcpview`: the collector's normal case, its refusals (hostile input not echoed), pagination and cap if paged, a cancelled context, and canaries seeded into the temp home that must not appear in the output.
   - Leak test: call the tool in `TestToolsEndToEnd` (`commands/envmgr/mcp/tools_test.go`) so its answer goes through the `leakLog`; seed any new kind of secret-like data in `seedHome` and add its marker to `canaries`. Add a bad-arguments case to `TestToolsBadArguments`.
   - Golden transcripts: none exist yet (plan section 9 item 3). If they are added with the repo's `-update` pattern (`internal/hook/hook_test.go`), regenerate with `go test ./commands/envmgr/mcp -run <Test> -update` and review the diff.
6. **Docs.** Add the tool to the table in `.claude/docs/mcp.md` (and to the `diagnose-environment` prompt text if it is a status tool).

Run: `go vet ./... && go test -buildvcs=false ./internal/mcpview/... ./internal/mcpserver/... ./commands/envmgr/mcp/...`.

## 6. Troubleshooting

- **The client says the server sent invalid JSON, or disconnects at once.** Something wrote to stdout. Only protocol frames may go there: log to stderr (`Options.Log`), never `fmt.Print*`, and never pass `os.Stdout` or `cmd.OutOrStdout()` to anything with a `Warn` or output writer. `TestStdoutPurity` and `TestRealPipes` catch it; run them after any change that touches output. A shell profile or wrapper script that prints on start breaks the server the same way: point the client at the binary itself.
- **The session ends after the first message.** The client sent something that is not JSON-RPC (stderr says so; exit 1). Check the framing: one message per line, no pretty-printed JSON.
- **Tools answer `timeout`.** A call exceeded its deadline (default 10s). Raise it with `ENVMGR_MCP_TIMEOUT` in the client's `env` (for example `30s`, at most `10m`). An invalid value stops the server at start with exit 2; the reason is on stderr.
- **`invalid_argument` "the result is larger than 65536 bytes".** Ask with a smaller `limit`, or one item at a time.
- **No profiles appear.** The client started the server with a different `ENVMGR_HOME` (or none). Set it in the client's `env`.
- **No answers in a hand-made smoke.** stdin closed before the answers were written; keep it open (section 4).
