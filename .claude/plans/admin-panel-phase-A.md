# Admin Panel Phase A: Background Service and Inventory

## 1. Scope and Non-Goals

**Delivers:**
- Background service install/uninstall/status for `parent serve` and `agent run` on Windows (scheduled task), Linux (systemd user unit), macOS (launchd agent). Tested with fakes only.
- New `inventory` capability grant (on by default for new invites; existing children keep working without it).
- New `inventory` operation on the child: system info, profiles (names/var names/flags only), hosts block, dotfiles summary, packages Check result. No secrets, no values, no reference details.
- Periodic inventory report every 10 minutes and after local changes; hash-only when unchanged. Stored on hub.
- Older child "unknown operation" handling: hub maps to structured result, CLI surfaces "update envmgr on this machine".
- `envmgr parent inventory <agent>` CLI command.
- Tests with real hub on 127.0.0.1:0; no values in inventory; grant checked at hub and child.
- Docs updates: remote.md, goals.md (close service open question), README, CLAUDE.md Current state, indexes.

**Does NOT deliver:**
- Web UI or web listener (Phase B).
- API tokens, webhooks, audit log (Phases C/D).
- Profile/hosts writes from panel (Phase C).
- Remote dotfiles or packages operations (Phases E/F).
- Any write operations through inventory.
- Real service installation on the development machine.

## 2. Service Layout Per OS

### Windows: User-Selectable (Scheduled Task or Service)

**Decision:** Let the user choose between Scheduled Task and Windows Service via `--mode task|service` flag on `service install`. Default is `task`.

**Scheduled Task mode (`--mode task`, default):**
- Runs as current user at logon, no elevation needed.
- Task name: `envmgr-parent-serve` or `envmgr-agent-run`.
- Trigger: at user logon.
- Action: `<binary> parent serve` or `<binary> agent run`.
- Restart policy: on failure, restart after 1 minute, up to 3 times.
- Logs: `<ENVMGR_HOME>/parent/service.log` or `<ENVMGR_HOME>/agent/service.log`.

**Service mode (`--mode service`):**
- Requires elevation to install (prompt or fail with clear message).
- Runs under LocalSystem or a configurable service account.
- Service name: `envmgr-parent-serve` or `envmgr-agent-run`.
- Start type: automatic.
- Recovery: restart on failure, 1 minute delay, up to 3 times.
- Logs: Windows Event Log + file log in ENVMGR_HOME.
- Note: ENVMGR_HOME must be accessible to the service account; the install command warns if it is under a user profile and suggests setting ENVMGR_HOME explicitly.

**Common:**
- Binary path: resolved from `os.Executable()` at install time.
- Uninstall: removes task or service by name. Idempotent. Detects which mode was installed.
- Status: reports mode (task/service), installed/not-installed, running/stopped, last run time, exit code.

### Linux: systemd User Unit

**Template (`envmgr-parent-serve.service` / `envmgr-agent-run.service`):**
```ini
[Unit]
Description=envmgr parent hub / envmgr child agent
After=network-online.target

[Service]
ExecStart=<binary> parent serve / agent run
Restart=on-failure
RestartSec=5
Environment=ENVMGR_HOME=%h/.envmgr

[Install]
WantedBy=default.target
```

> Note (2026-12-09): the unit envmgr writes now has no `Environment=` line. When `ENVMGR_HOME` is set at install time, the home reaches the service as `--home <dir>` in `ExecStart`, as on every other platform and mode; see `.claude/docs/remote.md`, "Background service".

**Install:** writes unit to `$XDG_CONFIG_HOME/systemd/user/` (or `~/.config/systemd/user/`), runs `systemctl --user daemon-reload`, `systemctl --user enable <unit>`. Prints note about `loginctl enable-linger $USER` for persistence after logout.

**Uninstall:** `systemctl --user disable --now <unit>`, removes unit file, `daemon-reload`.

**Status:** parses `systemctl --user status <unit>` output.

### macOS: launchd Agent

**Plist template (`com.envmgr.parent-serve.plist` / `com.envmgr.agent-run.plist`):**
```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "...">
<plist version="1.0">
<dict>
    <key>Label</key><string>com.envmgr.parent-serve</string>
    <key>ProgramArguments</key>
    <array><string><binary></string><string>parent</string><string>serve</string></array>
    <key>RunAtLoad</key><true/>
    <key>KeepAlive</key><true/>
    <key>StandardOutPath</key><string><ENVMGR_HOME>/parent/service.log</string>
    <key>StandardErrorPath</key><string><ENVMGR_HOME>/parent/service.log</string>
</dict>
</plist>
```

**Install:** writes plist to `~/Library/LaunchAgents/`, runs `launchctl load <plist>`.

**Uninstall:** `launchctl unload <plist>`, removes plist.

**Status:** `launchctl list | grep com.envmgr`.

### Fake Strategy for Tests

New package `internal/service/` defines:
```go
type Manager interface {
    Install(cfg Config) error
    Uninstall(name string) error
    Status(name string) (Status, error)
}

type Config struct {
    Name       string
    BinaryPath string
    Args       []string
    LogFile    string
    Env        map[string]string
}

type Status struct {
    Installed  bool
    Running    bool
    LastRun    time.Time
    ExitCode   int
    Error      string
}
```

Production implementations: `windowsManager`, `systemdManager`, `launchdManager` — each calls OS APIs/executables.

Test fake: `FakeManager` (in-memory map of installed services, records calls, configurable responses). All tests use `FakeManager`; no test ever calls real OS service APIs.

The `internal/service/` package also provides `NewManager(goos string) Manager` factory; tests pass `"fake"` or use build tags.

## 3. Inventory Capability (`CapInventory`)

**Constant:** `CapInventory = "inventory"` added to `internal/remote/ops.go` alongside `CapHosts`.

**Default-on for new invites:** `HubState.CreateInvite` adds `CapInventory` to caps when the caller does not explicitly exclude it. New flag `--no-inventory` on `parent invite` opts out (rare; for minimal-footprint children). Existing code that passes explicit caps continues to work.

**Backward compatibility:**
- Existing children have no `CapInventory` in their `AgentRecord.Caps` and no `CapInventory` in their `Binding.Caps`. They continue to work for all existing operations.
- When the hub receives an `inventory` op request for a child without `CapInventory`, it returns `ErrAgentNoInventory` (new sentinel) mapped to HTTP 403 with message "inventory not granted".
- When a child without `CapInventory` receives an `inventory` job, `ExecuteJob` returns `Result{Code: CodeNotGranted, Error: "inventory was not granted to this parent"}`.
- An older child (pre-inventory) returns `unknown_operation`; see section 6.

**Validation:** `ValidCaps` updated to accept `CapInventory` and `CapHosts`.

## 4. Inventory Payload Contract

New types in `internal/remote/ops.go`:

```go
const OpInventory = "inventory"

// InventoryResult is the child's answer to an inventory op.
// It contains NO values, NO secret references, NO file paths beyond informational hostname.
type InventoryResult struct {
    System      InventorySystem    `json:"system"`
    Profiles    []InventoryProfile `json:"profiles"`
    Hosts       *InventoryHosts    `json:"hosts,omitempty"`
    Dotfiles    *InventoryDotfiles `json:"dotfiles,omitempty"`
    Packages    *InventoryPackages `json:"packages,omitempty"`
    Hash        string             `json:"hash"` // SHA-256 of canonical JSON of fields above (excluding Hash itself)
    CollectedAt time.Time          `json:"collectedAt"`
}

type InventorySystem struct {
    OS              string           `json:"os"`                       // runtime.GOOS
    Arch            string           `json:"arch"`                     // runtime.GOARCH
    DistroID        string           `json:"distroId,omitempty"`       // os-release ID
    DistroVer       string           `json:"distroVersion,omitempty"`  // os-release VERSION_ID
    WSL             bool             `json:"wsl,omitempty"`
    Hostname        string           `json:"hostname"`
    EnvmgrVer       string           `json:"envmgrVersion"`
    Shells          []InventoryShell `json:"shells"`
    TrayRunning     bool             `json:"trayRunning"`
    SelectedProfile string           `json:"selectedProfile,omitempty"`
}

type InventoryShell struct {
    Kind          string `json:"kind"` // shell.Kind.String()
    Path          string `json:"path"`
    HookInstalled bool   `json:"hookInstalled"`
}

type InventoryProfile struct {
    Name            string   `json:"name"`
    VarNames        []string `json:"varNames"`          // sorted, no values
    HostsEntryCount int      `json:"hostsEntryCount"`
    RemoteWritten   bool     `json:"remoteWritten"`
    HasReferences   bool     `json:"hasReferences"`     // true if Secrets map non-empty
}

type InventoryHosts struct {
    ManagedBlock   string `json:"managedBlock"`             // text content of envmgr block
    AppliedProfile string `json:"appliedProfile,omitempty"` // name of currently applied profile
}

type InventoryDotfiles struct {
    RepoURL     string `json:"repoUrl,omitempty"`      // registered source URL
    Branch      string `json:"branch,omitempty"`
    Behind      int    `json:"behind"`
    Ahead       int    `json:"ahead"`
    LinksOK     int    `json:"linksOk"`                // count of links in expected state
    LinksBroken int    `json:"linksBroken"`            // count of links missing/mismatched
}

type InventoryPackages struct {
    PackageFileExists bool               `json:"packageFileExists"`
    Groups            []string           `json:"groups,omitempty"`
    Packages          []InventoryPackage `json:"packages,omitempty"`
}

type InventoryPackage struct {
    ID      string `json:"id"`
    Present bool   `json:"present"`
}
```

**Hash computation:** marshal `{System, Profiles, Hosts, Dotfiles, Packages, CollectedAt}` to canonical JSON (sorted keys, no whitespace), compute SHA-256 hex. The `Hash` field itself is excluded from the hash input.

**Safety invariants enforced at child:**
- `InventoryProfile.VarNames` contains only names, never values.
- `InventoryProfile.HasReferences` is a boolean only; no reference targets, no gopass paths.
- `InventoryHosts.ManagedBlock` is the literal text of the envmgr-managed block (already world-readable via hosts file); no secrets.
- `InventoryDotfiles.RepoURL` is the registered source (already stored locally); no credentials.
- `InventoryPackages` comes from the read-only `packages.Service.Check` path; no install commands.

## 5. Periodic Report Protocol

**Trigger points on the child (in `internal/remote/agent.go`):**

1. **On connect:** immediately after successful Ping, collect and send full inventory via `POST /v1/agent/inventory`.
2. **After local mutation:** the child monitors its own store for changes. After any successful local `use`, `set`, `unset`, `delete`, `hosts apply/unapply`, `dotfiles link/unlink/pull`, or `packages install`, it marks inventory dirty. On next tick (within 30 seconds), sends full inventory.
3. **Periodic timer:** every 10 minutes, if inventory is not dirty, compute hash only. If hash matches last-sent hash, send `{Hash: "<hash>", CollectedAt: <now>}` only (hub recognizes this as a heartbeat). If hash differs, send full inventory.

**Hub storage (in `internal/remote/hubstate.go`):**
- New file: `<ENVMGR_HOME>/parent/inventory.json` — a JSON object keyed by agent name, each value is the latest `InventoryResult`.
- Atomic writes via `writeFileAtomic` (same pattern as `agents.json`).
- Phase A keeps latest only; no history rotation. History comes in a later phase.
- New method: `HubState.SaveInventory(agent string, inv InventoryResult) error`.
- New method: `HubState.LoadInventory() (map[string]InventoryResult, error)`.

**Hub acceptance of unsolicited inventory:**
- New endpoint: `POST /v1/agent/inventory` (Bearer credential). Accepts `InventoryResult`, validates agent has `CapInventory`, stores via `HubState.SaveInventory`. Returns 204.
- This is separate from the job relay path; it is a direct upload from child to hub.
- Rate limit: at most one inventory upload per agent per minute (hub-side throttle).

## 6. Unknown Operation Handling

**Child side (older child, pre-inventory):**
- `ExecuteJob.Validate()` returns `fmt.Errorf("unknown operation %q", j.Op)` for unrecognized ops.
- The existing `once()` in `agent.go` posts this as `Result{OK: false, Error: "unknown operation \"inventory\"", Code: ""}`.

**Hub side:**
- When `Relay` receives a result with `!res.OK` and the error matches `unknown operation`, the hub maps it to `Result{OK: false, Code: CodeUnknownOperation, Error: "this agent runs an older envmgr version that does not support inventory; update envmgr on this machine"}`.
- New constant: `CodeUnknownOperation = "unknown_operation"`.

**CLI side (`envmgr parent inventory <agent>`):**
- When the result has `Code == CodeUnknownOperation`, print: `agent "<name>" runs an older envmgr version; run 'envmgr update' on that machine to enable inventory.`
- Exit code 0 (not an error; informational).

## 7. CLI: `envmgr parent inventory <agent>`

**File:** `commands/envmgr/parent/inventory.go` (new).

**Usage:** `envmgr parent inventory <agent> [--json]`

**Behavior:**
1. Read admin token from `admin.json`.
2. GET `/admin/v1/inventory/<agent>` from the loopback admin API (new endpoint).
3. If hub has stored inventory for this agent, return it.
4. If not stored, attempt live relay: POST `/admin/v1/relay` with `{agent, job: {op: "inventory"}}`. Wait up to 15 seconds.
5. If relay succeeds, return the result (and hub stores it).
6. If agent offline, print error and exit 1.

**Output formats:**
- Default (human-readable): table format showing system info, profile list, hosts status, dotfiles summary, packages summary.
- `--json`: raw `InventoryResult` JSON to stdout.

**Exit codes:**
- 0: success (including `CodeUnknownOperation` — informational).
- 1: agent offline, hub unreachable, permission denied.
- 2: usage error (missing agent name).

**Admin API addition (in `hub.go` AdminHandler):**
- `GET /admin/v1/inventory/{agent}` — returns stored `InventoryResult` or 404 if none stored.

## 8. Storage Additions

**New file:** `<ENVMGR_HOME>/parent/inventory.json`

**Format:**
```json
{
  "laptop": { "...InventoryResult..." },
  "desktop": { "...InventoryResult..." }
}
```

**Write strategy:** atomic via `writeFileAtomic` (temp + rename), same as `agents.json`. Mode 0600.

**Rotation:** Phase A keeps latest only. Each `SaveInventory` overwrites the agent's entry. No history, no JSONL, no rotation. A future phase adds `inventory-history.jsonl` with timestamps.

**Concurrency:** protected by the existing `state.lock` cross-process lock (same lock as agents/invites). The hub holds the lock only during the write; reads are lock-free with retry (same pattern as `readStateFile`).

## 9. Work Packages

### P1: Service Install

**Owns exclusively:**
- `internal/service/` (new package): `manager.go` (interface, Config, Status), `fake.go` (FakeManager), `windows.go`, `systemd.go`, `launchd.go`, `factory.go`.
- `commands/envmgr/parent/service.go` (new): `parent service install|uninstall|status`.
- `commands/envmgr/agent/service.go` (new): `agent service install|uninstall|status`.

**Dependencies:** `internal/platform` (for GOOS detection), `internal/buildinfo` (for binary path).

**Does NOT touch:** any file in `internal/remote/`, any existing command file.

### P2: Inventory Operation

**Owns exclusively:**
- Additions to `internal/remote/ops.go`: `OpInventory`, `CapInventory`, `CodeUnknownOperation`, `InventoryResult` and sub-types, `Validate` case for `OpInventory`, `ExecuteJob` case for `OpInventory`.
- Additions to `internal/remote/hub.go`: `POST /v1/agent/inventory` handler, inventory throttle, `CodeUnknownOperation` mapping in result handler.
- Additions to `internal/remote/agent.go`: periodic inventory timer, dirty tracking, hash computation, unsolicited inventory upload, change trigger hooks.
- Additions to `internal/remote/hubstate.go`: `SaveInventory`, `LoadInventory`, `inventory.json` read/write.
- New test files: `internal/remote/inventory_test.go`, `internal/remote/inventory_periodic_test.go`.

**Dependencies:** `internal/platform` (Detect), `internal/profile` (Store.List, HasSecrets), `internal/hosts` (managed block read), `internal/dotfiles` (Store.LoadConfig, status), `internal/packages` (Service.Check or equivalent read-only check), `internal/hook` (Inspect for hook status), `internal/buildinfo` (version), `internal/selected` (current profile).

**Does NOT touch:** any file in `commands/`, any file in `internal/service/`.

### P3: Parent Inventory CLI

**Owns exclusively:**
- `commands/envmgr/parent/inventory.go` (new).

**Dependencies:** P2's types (`InventoryResult`, etc.) imported from `internal/remote`. Reads from hub admin API or hub state files directly. Does NOT depend on P2's implementation details (timer, triggers).

**Does NOT touch:** any file in `internal/remote/`, any file in `internal/service/`.

## 10. Acceptance Criteria Per Package

### P1: Service Install
- [ ] `internal/service/Manager` interface defined with Install, Uninstall, Status methods.
- [ ] `FakeManager` implements Manager; records all calls; configurable responses.
- [ ] `windowsManager`, `systemdManager`, `launchdManager` implement Manager using OS-specific APIs/executables.
- [ ] `parent service install|uninstall|status` commands registered and functional with FakeManager.
- [ ] `agent service install|uninstall|status` commands registered and functional with FakeManager.
- [ ] All tests use FakeManager; no test calls real OS service APIs.
- [ ] Install generates correct task/unit/plist configuration (verified against FakeManager recorded calls).
- [ ] Uninstall is idempotent.
- [ ] Status reports correct state for installed/running/stopped/not-installed.
- [ ] `go vet ./internal/service/...` and `go test ./internal/service/...` pass.

### P2: Inventory Operation
- [ ] `CapInventory` constant defined; `ValidCaps` accepts it.
- [ ] `OpInventory` constant defined; `Validate` accepts it with no args.
- [ ] `ExecuteJob` handles `OpInventory`: collects system info, profiles (names/varnames/flags only), hosts block, dotfiles summary, packages check.
- [ ] Inventory result contains NO values, NO secret reference targets, NO arbitrary paths.
- [ ] Hub refuses `inventory` op for agents without `CapInventory` (403).
- [ ] Child refuses `inventory` job without `CapInventory` in binding (CodeNotGranted).
- [ ] New invite includes `CapInventory` by default; `--no-inventory` flag opts out.
- [ ] Existing children without `CapInventory` continue to work for all existing ops.
- [ ] Child sends full inventory on connect.
- [ ] Child sends full inventory after local mutation (profile/hosts/dotfiles/packages change).
- [ ] Child sends hash-only every 10 minutes when unchanged; full when changed.
- [ ] Hub stores inventory in `parent/inventory.json` atomically.
- [ ] Hub accepts unsolicited inventory via `POST /v1/agent/inventory`.
- [ ] Older child "unknown operation" mapped to `CodeUnknownOperation` with user-friendly message.
- [ ] Tests use real hub on 127.0.0.1:0 with temp ENVMGR_HOME.
- [ ] Tests verify no values or references appear in any inventory payload.
- [ ] Tests verify grant enforcement at both hub and child.
- [ ] `go vet ./internal/remote/...` and `go test ./internal/remote/...` pass.

### P3: Parent Inventory CLI
- [ ] `envmgr parent inventory <agent>` command registered.
- [ ] Human-readable table output by default.
- [ ] `--json` flag outputs raw JSON.
- [ ] Reads from hub admin API first; falls back to live relay.
- [ ] Handles `CodeUnknownOperation` gracefully (exit 0, informational message).
- [ ] Handles offline agent (exit 1, clear error).
- [ ] Handles missing agent (exit 1, clear error).
- [ ] `go vet ./commands/envmgr/parent/...` and `go test ./commands/envmgr/parent/...` pass.

## 11. Security Considerations

- **Inventory never leaks values or references.** `InventoryProfile` carries only `VarNames` (sorted strings) and `HasReferences` (boolean). The child constructs this under the store lock, reading profile metadata without exposing `Vars` or `Secrets` maps. Test assertion: marshal any `InventoryResult` and grep for known secret values — must find none.
- **Grant enforced at both hub and child.** Hub checks `CapInventory` before relaying or accepting inventory uploads. Child checks `CapInventory` in binding before executing inventory job. Defense in depth.
- **Service install does not weaken TLS/auth.** The service runs the same binary with the same arguments as the foreground command. No new network listeners, no new credentials, no privilege escalation. The scheduled task/systemd unit/launchd agent runs as the current user.
- **Inventory upload rate-limited.** Hub accepts at most one inventory upload per agent per minute to prevent abuse.
- **No new attack surface on child.** The child still opens no port. Inventory is uploaded over the existing authenticated TLS connection. The `POST /v1/agent/inventory` endpoint requires the same Bearer credential as all other agent endpoints.
- **Hash-only heartbeats are safe.** The hash is SHA-256 of non-secret metadata. Even if intercepted, it reveals nothing beyond "something changed."

## 12. Decisions (Owner 2026-12-06)

1. **Windows service model:** User-selectable via `--mode task|service` on `service install`. Default is `task`. See section 2.
2. **Inventory upload endpoint:** Dedicated `POST /v1/agent/inventory`. See section 5.
3. **Change detection:** Dirty flag — any local mutation marks inventory dirty; re-collect on next tick. No field-level diffing.
4. **`--no-inventory` flag:** Included on `parent invite`; default is inventory-on for new invites.
5. **Collection timeout:** 5 seconds max; partial results with warnings on timeout.