# Admin Panel Phase B: Web Listener, Login, Read-Only Panel

## 1. Scope and Non-Goals

**Delivers:**
- Third HTTPS listener in `parent serve` (`--web`, `--web-addr`, `--web-cert`, `--web-key`) that never serves `/v1/agent/*`.
- Non-loopback bind refusal until admin exists with TOTP; warning printed on loopback.
- `envmgr parent admin init` (local only): argon2id password hash, in-house RFC 6238 TOTP, terminal QR code, 10 one-time recovery codes.
- Login endpoint, session cookies (`HttpOnly; Secure; SameSite=Strict`, 30 min idle, 12 h absolute), CSRF tokens, lockout per IP and account.
- Read-only API: `GET /api/v1/machines`, `GET /api/v1/machines/{name}`, `GET /api/v1/machines/{name}/inventory`, `GET /api/v1/profiles`, `GET /api/v1/profiles/{name}` (masked).
- Value reveal: `POST /api/v1/profiles/{name}/reveal` gated by TOTP re-check; reference profiles refuse entirely.
- UI scaffold: Vite + React + MUI under `panel/`, embedded via `go:embed`, placeholder page when UI not built, CI builds UI before `go build`.
- UI screens: login, machine list, machine detail (inventory tabs), profile list, profile detail (masked vars, reveal button).
- Tests: Go API tests, UI behaviour tests, full security list.
- Docs: `.claude/docs/admin-panel.md`, `admin init` instruction, README, CLAUDE.md, indexes.

**Does NOT deliver:**
- Write operations (profile/hosts edits, grant removal) — Phase C.
- Audit log — Phase C.
- API tokens, webhooks, idempotency — Phase D.
- Remote dotfiles or packages — Phases E/F.
- Multiple users or roles.
- Any modification to child behavior or enrollment flow.

## 2. Web Listener Architecture

### Third Listener in `parent serve`

The existing `StartHub` in `internal/remote/admin.go` creates two listeners: public (children) and admin (loopback CLI). Phase B adds a third: the web listener for the browser panel.

**Flag design on `parent serve`:**
- `--web` (bool): enables the web listener. Off by default. Without this flag, no web server starts and no admin init check runs.
- `--web-addr` (string, default `127.0.0.1:7780`): listen address for the web listener.
- `--web-cert` (string, optional): path to TLS certificate file. When omitted, reuses the hub's identity certificate (browser shows warning; fingerprint printed at start).
- `--web-key` (string, optional): path to TLS private key file. Required if `--web-cert` is given.

**Route separation (hard rule):**
- The web listener serves `/api/v1/*` and the embedded SPA (`/`, `/assets/*`). It NEVER serves `/v1/agent/*` or `/admin/v1/*`.
- The child listener (`PublicHandler`) continues to serve only `/v1/agent/*` and `/v1/enroll`. It NEVER serves the panel or `/api/v1/*`.
- The admin listener (`AdminHandler`) continues to serve only `/admin/v1/*` on loopback. Unchanged.
- Each listener gets its own `http.ServeMux`; there is no shared mux.

**Integration with StartHub:**

Extend `RunningHub` in `internal/remote/admin.go`:
- New fields: `WebAddr string`, `web *http.Server`, `webClosed chan error`.
- `StartHub` gains optional parameters (new struct `WebConfig` passed alongside `HubConfig`): `Enabled bool`, `Addr string`, `CertFile string`, `KeyFile string`.
- When `WebConfig.Enabled` is true:
  1. Check admin exists with TOTP (read `admin-creds.json`; see section 9). If non-loopback and no admin+TOTP, return error refusing to start.
  2. Load TLS cert: use `--web-cert`/`--web-key` if provided, otherwise reuse `Identity.Cert`.
  3. Listen on `WebConfig.Addr`.
  4. Serve `WebHandler()` (new method on Hub, see below) through TLS.
- `Close()` shuts down the web listener alongside public and admin.
- `admin.json` gains a `WebAddr` field (empty string when web is off) so the CLI can discover it.

**New method `Hub.WebHandler()`:**
- Returns an `http.Handler` that routes:
  - `/api/v1/*` → API handlers (section 5).
  - Everything else → embedded SPA handler (section 6).
- Applies session middleware (section 4) to `/api/v1/*` routes.
- Does NOT apply agent auth or admin token auth. Uses session-based auth instead.

### Non-Loopback Bind Refusal

Before starting the web listener on a non-loopback address:
1. Read `<ENVMGR_HOME>/parent/admin-creds.json`.
2. If the file does not exist or has no TOTP secret, refuse to start with error: `"refusing to bind web listener to non-loopback address %s: run 'envmgr parent admin init' first"`.
3. On loopback, print a warning to stderr: `"WARNING: web listener on loopback only; use --web-addr <lan-ip>:7780 after 'envmgr parent admin init' to expose on LAN"`.

This mirrors the existing pattern in `serve.go` lines 26-29 for the child listener.

## 3. Admin Init (`envmgr parent admin init`)

### CLI Flow

New command: `commands/envmgr/parent/admin.go` registers `parent admin init` as a leaf command.

**Preconditions:**
- Must run locally (no remote execution possible; it is a CLI subcommand).
- Refuses if a hub is currently running (checks `admin.json` existence and PID liveness). Reason: writing credentials while the hub runs risks race conditions.
- Refuses if `admin-creds.json` already exists (re-init requires explicit `--force` flag, which deletes the old file first). This prevents accidental overwrite.

**Interactive flow:**
1. Prompt for password (hidden input, min 12 chars). Use existing `internal/prompt` package.
2. Prompt for password confirmation.
3. Generate TOTP secret (20 bytes, base32-encoded, RFC 6238 parameters: SHA-1, 30s period, 6 digits).
4. Hash password with argon2id (parameters: time=3, memory=65536 KB, threads=4, salt=16 bytes random).
5. Generate 10 recovery codes (16 chars each, alphanumeric, grouped 4-4-4-4 for readability).
6. Render QR code in terminal containing `otpauth://totp/envmgr:<hostname>?secret=<base32>&issuer=envmgr&algorithm=SHA1&digits=6&period=30`.
7. Print recovery codes in a box with warning: "Store these securely. Each code works once."
8. Write `admin-creds.json` atomically (mode 0600).
9. Print success message with next steps.

### Argon2id Parameters

Using `golang.org/x/crypto/argon2`:
- Algorithm: argon2id (hybrid, resistant to side-channel and GPU attacks).
- Time cost: 3 iterations.
- Memory cost: 64 MB (65536 KB). Sufficient for single-admin use without excessive delay on modest hardware.
- Parallelism: 4 threads.
- Salt: 16 random bytes, stored alongside the hash.
- Output: 32 bytes, hex-encoded.
- Stored format: `$argon2id$v=19$m=65536,t=3,p=4$<hex-salt>$<hex-hash>` (PHC string format for portability).

### TOTP Implementation (In-House, ~100 Lines)

RFC 6238 compliant, written in `internal/admin/totp.go`:
- Secret generation: 20 random bytes from `crypto/rand`, base32-encoded (no padding).
- Code generation: HMAC-SHA1 of big-endian uint64(time/period), dynamic truncation per RFC 4226 section 5.4, modulo 10^digits, zero-padded.
- Verification: accepts current step and one adjacent step (previous or next) to tolerate clock skew of up to 30 seconds. Returns matched step index for replay prevention.
- No external dependency. Approximately 80-100 lines including tests.

### Terminal QR Rendering

Written in `internal/admin/qr.go`, approximately 100 lines:
- Encode the `otpauth://` URI into a QR matrix using a minimal QR encoder (version auto-selected, error correction level M).
- Render to terminal using Unicode block characters (half-block technique: two rows per character line, using upper-half block U+2580, lower-half block U+2584, full block U+2588, and space).
- Fallback: if stdout is not a terminal or encoding fails, print the `otpauth://` URI as text with a note to use an authenticator app manually.
- No external dependency.

### Recovery Codes

- 10 codes, each 16 alphanumeric characters (a-z, 0-9, excluding ambiguous chars 0/O/1/I/l).
- Displayed grouped: `abcd-efgh-ijkl-mnop`.
- Stored as bcrypt hashes (one-way, cheap to verify since codes are high-entropy). Each code hashed independently with cost 10.
- Consumed on use: the matching entry is removed from the array and the file rewritten atomically.
- When all codes are consumed, the array is empty. Admin must re-init with `--force` to regenerate.

### Local-Only Enforcement

The command checks:
1. `ReadAdminInfo(dir)` — if no error and PID is alive, refuse: `"a hub is running (pid %d); stop it before initializing admin credentials"`.
2. The command does not open any network listener. It only writes to disk.

## 4. Authentication and Sessions

### Login Endpoint

`POST /api/v1/login`

Request body:
```json
{
  "password": "string",
  "totpCode": "string"    // 6-digit TOTP code
}
```

Response on success (200):
```json
{
  "csrfToken": "string"   // also set as cookie; see below
}
```

Sets session cookie on success.

Response on failure (401):
```json
{
  "error": "invalid credentials"
}
```

No detail about whether password or TOTP failed (constant-time comparison, same error message).

### Session Cookie Specification

Cookie name: `envmgr_session`

Attributes:
- `HttpOnly`: JavaScript cannot read it.
- `Secure`: sent only over HTTPS (always true since the web listener is TLS-only).
- `SameSite=Strict`: not sent on cross-site requests, preventing CSRF via navigation.
- `Path=/`: valid for all routes.
- `Max-Age`: not set (session cookie, expires on browser close). Absolute timeout enforced server-side.

Session value: 32 random bytes, hex-encoded (64 chars). Generated with `crypto/rand`.

### Session Store

In-memory map in the web server process: `map[string]*Session` protected by `sync.RWMutex`.

```go
type Session struct {
    ID           string
    CreatedAt    time.Time
    LastAccessAt time.Time
}
```

- **Idle timeout (30 min):** on each request, update `LastAccessAt`. If `now - LastAccessAt > 30 min`, destroy session and return 401.
- **Absolute timeout (12 h):** if `now - CreatedAt > 12 h`, destroy session regardless of activity and return 401.
- Sessions are lost on restart (acceptable for single-admin tool; re-login required).
- No persistence to disk (avoids complexity; sessions are short-lived).
- Cleanup goroutine runs every 5 minutes to evict expired sessions (prevents unbounded growth from abandoned sessions).

### CSRF Token Mechanism

Double-submit cookie pattern:

1. On login success, generate a 32-byte random CSRF token. Set it as cookie `envmgr_csrf` (NOT HttpOnly, so JS can read it; `Secure; SameSite=Strict; Path=/`).
2. Also include the token in the login response body (for SPAs that prefer header-based submission).
3. On every state-changing request (`POST`, `PUT`, `DELETE`, `PATCH` to `/api/v1/*`):
   - Read `X-CSRF-Token` header from the request.
   - Read `envmgr_csrf` cookie from the request.
   - Compare both values in constant time. Reject with 403 if missing or mismatched.
4. GET requests do not require CSRF tokens.
5. The CSRF token is bound to the session: stored in the session struct. A new session gets a new token. Logout invalidates the token.

Why double-submit: the panel is a same-origin SPA. Double-submit avoids server-side token storage beyond the session itself, and `SameSite=Strict` provides defense-in-depth.

### Lockout Thresholds and Backoff

Reuses the existing `authLimiter` pattern from `internal/remote/hub.go` (the `limiter` field and `rateLimited` method).

New limiter instance for web login, separate from the child enrollment limiter:
- **Per IP:** 5 failures → exponential backoff starting at 1 second, doubling each failure, capped at 60 seconds. Success resets.
- **Per account:** tracked by a second map keyed by username (always "admin"). 10 failures → lock the account for 15 minutes regardless of IP. This prevents distributed brute-force.
- Both limiters checked on `POST /api/v1/login`. IP limiter checked first (cheaper).
- Lockout events logged to stderr (not to any file that might contain sensitive data).

### TOTP Verification on Dangerous Actions

Phase B has only one dangerous action: value reveal (section 8). Future phases add more.

Pattern: the reveal endpoint requires a `totpCode` field in the request body. The server verifies it against the admin's TOTP secret using the same verification function as login. The same replay-prevention window applies (current ± 1 step).

### Recovery Code Consumption

`POST /api/v1/login` accepts `recoveryCode` as an alternative to `totpCode`:
```json
{
  "password": "string",
  "recoveryCode": "string"   // instead of totpCode
}
```

When a valid recovery code is provided:
1. Find the matching hash in `admin-creds.json` (constant-time scan of all remaining codes).
2. Remove it from the array.
3. Rewrite `admin-creds.json` atomically.
4. Issue a session normally.
5. Log "recovery code used; N remaining" to stderr.

If both `totpCode` and `recoveryCode` are provided, reject with 400 ("provide either totpCode or recoveryCode, not both").

## 5. Read-Only API Contract

All endpoints are under `/api/v1/`. All require a valid session cookie except `POST /api/v1/login`. All responses are JSON with `Content-Type: application/json`. Error responses use the shape `{"error": "message"}`.

### GET /api/v1/machines

Returns enrolled agents with online state and latest inventory summary.

Response (200):
```json
{
  "machines": [
    {
      "name": "laptop",
      "role": "read-write",
      "caps": ["inventory", "hosts"],
      "enrolledAt": "2026-12-01T10:00:00Z",
      "lastSeen": "2026-12-06T08:30:00Z",
      "online": true,
      "system": {
        "os": "linux",
        "arch": "amd64",
        "distroId": "ubuntu",
        "distroVersion": "24.04",
        "hostname": "laptop.local",
        "envmgrVersion": "1.0.0-beta.5"
      }
    }
  ]
}
```

Notes:
- `system` is null when no inventory has been collected yet.
- `online` is computed from the hub's connection state (same logic as `Hub.onlineLocked`).
- Caps, role, enrolledAt come from `AgentRecord`.
- Sorted by name.

### GET /api/v1/machines/{name}

Returns full agent record plus latest inventory.

Response (200):
```json
{
  "name": "laptop",
  "role": "read-write",
  "caps": ["inventory", "hosts"],
  "enrolledAt": "2026-12-01T10:00:00Z",
  "lastSeen": "2026-12-06T08:30:00Z",
  "online": true,
  "inventory": { "...full InventoryResult..." }
}
```

Error (404): `{"error": "machine not found"}` when agent name unknown.
Error (404): `{"error": "no inventory collected"}` when agent exists but no inventory stored.

### GET /api/v1/machines/{name}/inventory

Returns the raw `InventoryResult` for the named machine. Identical to the `inventory` field above but as a standalone endpoint for direct access.

Response (200): full `InventoryResult` JSON (see Phase A design note section 4 for the complete type definition).

Error (404): same as above.

### GET /api/v1/profiles

Returns all profiles across all machines, masked. Grouped by machine.

Response (200):
```json
{
  "profiles": [
    {
      "machine": "laptop",
      "name": "dev",
      "varNames": ["API_URL", "DB_HOST", "SECRET_KEY"],
      "hostsEntryCount": 3,
      "remoteWritten": true,
      "hasReferences": false,
      "locked": false
    },
    {
      "machine": "laptop",
      "name": "secrets-prod",
      "varNames": [],
      "hostsEntryCount": 0,
      "remoteWritten": false,
      "hasReferences": true,
      "locked": true
    }
  ]
}
```

Notes:
- `locked` is true when `hasReferences` is true. Locked profiles show no variable names (empty array) and cannot be revealed.
- Data sourced from the latest inventory for each machine. If no inventory exists for a machine, that machine contributes no profiles.
- Sorted by machine name, then profile name.

### GET /api/v1/profiles/{name}

Returns a single profile across all machines where it appears, masked.

Response (200):
```json
{
  "name": "dev",
  "instances": [
    {
      "machine": "laptop",
      "varNames": ["API_URL", "DB_HOST", "SECRET_KEY"],
      "hostsEntryCount": 3,
      "remoteWritten": true,
      "hasReferences": false,
      "locked": false
    },
    {
      "machine": "desktop",
      "varNames": ["API_URL", "DB_HOST"],
      "hostsEntryCount": 1,
      "remoteWritten": false,
      "hasReferences": false,
      "locked": false
    }
  ]
}
```

Error (404): `{"error": "profile not found"}` when no machine reports this profile name.

### POST /api/v1/profiles/{name}/reveal

Reveals a single variable's value after TOTP re-check. Never returns values for locked (reference) profiles.

Request body:
```json
{
  "machine": "laptop",
  "variable": "SECRET_KEY",
  "totpCode": "123456"
}
```

Response (200):
```json
{
  "value": "sk-abc123..."
}
```

Error (400): `{"error": "profile has secret references; values cannot be revealed"}` when `hasReferences` is true.
Error (400): `{"error": "variable not found"}` when the variable name is not in the profile's varNames.
Error (401): `{"error": "invalid TOTP code"}` when verification fails.
Error (404): `{"error": "machine not found"}` or `{"error": "profile not found"}`.

**Critical safety rules:**
- The server MUST re-fetch the profile from the child via relay (`Hub.Relay` with a new `reveal` operation) rather than trusting cached inventory. Inventory never contains values; the reveal must go to the source.
- Wait — Phase B is read-only and the child has no `reveal` operation yet. The reveal operation requires the child to look up a value and return it. This is a new operation that must be added to the child. However, the constraints say Phase B delivers "value reveal with TOTP re-check." The child needs a minimal `reveal` op that:
  1. Accepts profile name and variable name.
  2. Checks the profile has no secret references (returns error if it does).
  3. Returns the plain value.
  4. Is gated by the existing role check (read-write or read-only both allowed for reads).
  
  This is a small addition to `internal/remote/ops.go` and the child's `ExecuteJob`. It is scoped to Phase B because reveal is a Phase B feature.

- The value is returned exactly once, never cached server-side, never logged.
- The response carries `Cache-Control: no-store, no-cache` and `Pragma: no-cache` headers.

### Error Response Format

All errors:
```json
{
  "error": "human-readable message"
}
```

HTTP status codes used:
- 400: bad request (malformed body, missing fields, invalid TOTP format).
- 401: unauthenticated (no session, expired session, wrong credentials).
- 403: forbidden (CSRF failure, locked profile reveal attempt, rate limited).
- 404: resource not found.
- 429: too many requests (lockout active). Includes `Retry-After` header.
- 500: internal error (never includes details in production; logged to stderr).

## 6. UI Scaffold

### Directory Structure

New top-level directory `panel/` (sibling to `site/`), NOT inside `site/`. Rationale: the panel is a distinct application with different routing (SPA with client-side routing vs static landing page), different dependencies (react-router-dom needed), and a different build output target (embedded in Go binary vs published to GitHub Pages). Sharing `site/` would entangle two unrelated apps.

```
panel/
  package.json
  tsconfig.json
  tsconfig.app.json
  tsconfig.node.json
  vite.config.ts
  eslint.config.js
  index.html
  src/
    main.tsx
    App.tsx
    theme.ts              # extends site/src/theme.ts patterns, same accent
    api/
      client.ts           # fetch wrapper with CSRF, session handling
      types.ts            # TypeScript interfaces matching API contract
    pages/
      Login.tsx
      Machines.tsx
      MachineDetail.tsx
      Profiles.tsx
      ProfileDetail.tsx
    components/
      layout/
        Shell.tsx         # top bar + content area
        ProtectedRoute.tsx
      common/
        LoadingState.tsx
        ErrorState.tsx
        EmptyState.tsx
        RevealDialog.tsx
    hooks/
      useAuth.ts
      useMachines.ts
      useProfiles.ts
    content.ts            # all user-facing strings, separated from components
```

### New npm Dependencies

Beyond what `site/package.json` already uses, the panel needs:
- `react-router-dom` (client-side routing for the SPA).

**Owner approval required.** This is the only new dependency. Recommendation: approve it; it is the standard React router, well-maintained, and essential for any multi-screen SPA. Stop and ask if unsure.

### Vite Configuration

```typescript
// panel/vite.config.ts
export default defineConfig({
  base: '/',          // served at root of web listener
  plugins: [react()],
  build: {
    outDir: 'dist',
    assetsDir: 'assets',
  },
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.ts', 'src/**/*.test.tsx'],
  },
})
```

Build output goes to `panel/dist/`. The Go embed directive targets this directory.

### MUI Theme Integration

The panel reuses the same visual language as `site/` (per `design-philosophy` skill): JetBrains Mono, olive accent (#b4b96b / #7d8233), flat surfaces, uppercase bold headlines, pill buttons.

`panel/src/theme.ts` imports the same constants and creates a theme variant tuned for dashboard/app use:
- Dark-first (default color scheme is dark; light available via toggle).
- Content column max-width ~960px (wider than mobile app pattern since this is a desktop admin tool).
- Top bar with app title and logout button (no bottom nav; this is a desktop-first tool).
- Cards for machine and profile listings follow the card anatomy from the design philosophy.
- Status indicators: green dot for online, gray for offline, amber lock icon for reference profiles.

Accent color: olive (#b4b96b), consistent with the site. This is a dev-infrastructure tool; olive conveys utility and technical precision without the generic purple/indigo default.

### go:embed Embedding Strategy

New file `internal/web/embed.go`:
```go
package web

import "embed"

//go:embed all:dist
var panelFS embed.FS
```

The `panel/dist/` directory is copied or symlinked into `internal/web/dist/` before `go build`. The Makefile and CI handle this.

**Placeholder page when UI not built:**

A separate file `internal/web/placeholder.go` (build-tagged or conditional):
- When `panel/dist/` does not exist at build time, the embed directive would fail. Solution: commit a minimal `internal/web/dist/index.html` placeholder that says "Admin panel UI not built. Run `make panel` or see .claude/instructions/admin-panel-build.md." 
- The real build replaces this with the actual Vite output.
- Alternatively, use a build tag `//go:build !panelbuilt` for the placeholder and `//go:build panelbuilt` for the real embed. Recommendation: simpler to just commit the placeholder HTML and let CI overwrite it. The Makefile's `panel` target runs `cd panel && npm ci && npm run build` then copies `panel/dist/*` to `internal/web/dist/`.

### CI Integration

In `.github/workflows/ci.yml`, add a step before `go build`:
```yaml
- name: Build admin panel UI
  run: |
    cd panel
    npm ci
    npm run build
    cp -r dist/* ../internal/web/dist/
```

The existing CI skip-for-markdown-only logic remains unchanged (panel changes are not markdown-only).

## 7. UI Screens

### Login Screen

Layout: centered card on dark background.
- Title: "ENVMGR ADMIN" (uppercase, bold, accent color).
- Password field (type="password", autofocus).
- TOTP code field (type="text", inputMode="numeric", pattern="[0-9]{6}", maxlength=6).
- "Sign in" button (primary, accent fill, pill shape).
- Error message area below the button (red text, appears on 401/429).
- No "forgot password" link (recovery is via CLI re-init or recovery codes).
- On success, redirect to `/machines`.

### Machine List Screen

Layout: top bar + scrollable content column.
- Top bar: "MACHINES" title, online count chip.
- Grid of cards (responsive: 1 col mobile, 2 cols tablet, 3 cols desktop).
- Each card:
  - Machine name (bold, large).
  - OS/arch badge (chip).
  - Online status indicator (green/gray dot + "Online"/"Offline" label).
  - Last seen timestamp (muted text).
  - Caps as small chips.
  - Click navigates to `/machines/{name}`.
- Empty state: "No machines enrolled. Invite one with `envmgr parent invite`."

### Machine Detail Screen

Layout: top bar + tabbed content.
- Top bar: back arrow, machine name, online status badge.
- Tabs: System | Profiles | Hosts | Dotfiles | Packages.
- **System tab:** key-value grid showing all `InventorySystem` fields. Monospace values.
- **Profiles tab:** table of profiles from inventory. Columns: Name, Variables (count), Hosts Entries, Remote Written (checkmark), References (lock icon if true). Click navigates to `/profiles/{name}?machine={name}`.
- **Hosts tab:** managed block displayed in a code block (monospace, dark background). Applied profile name as a chip.
- **Dotfiles tab:** repo URL, branch, behind/ahead counts, link status summary. "Not configured" empty state if null.
- **Packages tab:** package file status, groups as chips, package list with present/missing indicators. "Not configured" empty state if null.
- "No inventory collected" banner if inventory is null, with suggestion to wait or check child connectivity.

### Profile List Screen

Layout: top bar + searchable table.
- Top bar: "PROFILES" title, search input.
- Table columns: Name, Machines (comma-separated list), Variables (count), Locked (lock icon).
- Filter: search filters by profile name.
- Click navigates to `/profiles/{name}`.
- Empty state: "No profiles found across enrolled machines."

### Profile Detail Screen

Layout: top bar + instances list.
- Top bar: back arrow, profile name, locked badge if applicable.
- For each machine where the profile exists:
  - Card with machine name as header.
  - Variable list: each variable shown as `NAME = ••••••••` (masked).
  - If NOT locked: "Reveal" button next to each variable. Click opens `RevealDialog`.
  - If locked: banner "This profile contains secret references. Values cannot be viewed from the panel." No reveal buttons.
  - Metadata: hosts entry count, remote written status.

### Reveal Dialog

Modal dialog triggered by clicking "Reveal" on a variable.
- Title: "Reveal VALUE_NAME".
- TOTP code input (6 digits, autofocus).
- "Reveal" button (primary) and "Cancel" button (outlined).
- On success: the masked value is replaced inline with the actual value in a monospace code span with a copy button. The dialog closes.
- On failure: error message in the dialog ("Invalid TOTP code").
- The revealed value is displayed only in the current view; navigating away clears it. No persistent storage.

### State Management Approach

React Context for auth state (session presence, CSRF token). React Query (or simple custom hooks with useState/useEffect) for data fetching. No Redux/Zustand/Jotai — the app is small enough that context + hooks suffice.

Recommendation: custom hooks only. The data model is simple (machines list, profiles list, single machine, single profile). React Query adds a dependency that needs owner approval. Custom hooks with AbortController support and loading/error states cover the needs.

### Routing

Using `react-router-dom` v7 (matches React 19 in site/package.json):
- `/login` → Login page (public).
- `/machines` → Machine list (protected).
- `/machines/:name` → Machine detail (protected).
- `/profiles` → Profile list (protected).
- `/profiles/:name` → Profile detail (protected).
- `*` → redirect to `/machines`.

`ProtectedRoute` component checks auth context; redirects to `/login` if no session.

## 8. Value Reveal Flow

### Server-Side

1. Receive `POST /api/v1/profiles/{name}/reveal` with `{machine, variable, totpCode}`.
2. Validate session (middleware). Return 401 if invalid/expired.
3. Validate CSRF token. Return 403 if invalid.
4. Verify `totpCode` against admin's TOTP secret. Allow current ± 1 step. Return 401 if invalid. Track the matched step to prevent replay within the same window.
5. Look up the machine's latest inventory. Confirm the profile exists and is not locked (`hasReferences == false`). Return 400 if locked.
6. Relay a `reveal` job to the child via `Hub.Relay`: `Job{Op: "reveal", Args: {Profile: name, Variable: variable}}`.
7. Child executes: looks up the profile in its local store, confirms no secret references, returns the value.
8. Hub receives the result. If OK, extract the value from `Result.Data` (new field, or use `Result.Profile.Vars[variable]` — but Result.Profile carries full profile which we want to avoid). Recommendation: add `Result.Value string` field for single-value responses.
9. Return `{"value": "..."}` with `Cache-Control: no-store, no-cache`.
10. Do NOT log the value. Do NOT cache it. Do NOT store it anywhere.

### Child-Side Reveal Operation

New operation `OpReveal = "reveal"` in `internal/remote/ops.go`:
- Validate: requires `Args.Profile` and `Args.Variable` (both non-empty strings).
- Execute: load the profile from the local store. If `profile.HasSecrets()` (has references), return error "profile has secret references; cannot reveal". Otherwise, look up the variable in `profile.Vars`. If not found, return error "variable not found". Return `Result{OK: true, Value: value}`.
- No capability grant needed (it is a read operation, like inventory).
- Older children return "unknown operation" → mapped to `CodeUnknownOperation` → panel shows "update envmgr on this machine to enable value reveal."

### Never Cached, Never Logged

- The HTTP response carries `Cache-Control: no-store, no-cache, must-revalidate` and `Pragma: no-cache`.
- The hub's logger (which writes to stderr) never includes the value. The log line for reveal is: `agent=%s op=reveal profile=%q variable=%q ok=%v` (same pattern as existing result logging in hub.go line 325-328).
- The value is not stored in any server-side state, session, or temporary file.

### Reference Profiles Refuse Entirely

Step 5 above checks `hasReferences` from the cached inventory BEFORE relaying to the child. This is a fast rejection that avoids unnecessary relay traffic. The child also checks independently (defense in depth). Both sides must agree.

## 9. Storage Additions

All files under `<ENVMGR_HOME>/parent/`.

### admin-creds.json (NEW)

Created by `envmgr parent admin init`. Mode 0600. Atomic writes.

```json
{
  "passwordHash": "$argon2id$v=19$m=65536,t=3,p=4$a1b2c3d4e5f6...$hash...",
  "totpSecret": "JBSWY3DPEHPK3PXP",
  "recoveryCodes": [
    "$2a$10$hash1...",
    "$2a$10$hash2...",
    "..."
  ],
  "createdAt": "2026-12-06T10:00:00Z"
}
```

Notes:
- `totpSecret` is stored in plaintext (base32). Rationale: the server needs it to verify TOTP codes on every login and reveal. Encrypting it at rest would require a key management scheme that adds complexity without meaningful security gain for a single-admin local tool. The file is mode 0600 and lives in ENVMGR_HOME which is already the trust boundary for all envmgr secrets. If the attacker can read this file, they can also read profiles, gopass config, etc.
- `recoveryCodes` are bcrypt hashes. The plaintext codes are shown once during init and never stored.
- `passwordHash` uses PHC string format for argon2id, which encodes algorithm, version, parameters, salt and hash in one portable string.

### sessions (In-Memory Only)

No file. Sessions live in a `map[string]*Session` in the web server process. Lost on restart. This is intentional: forces re-login after restart, which is appropriate for a security-sensitive admin panel.

### CSRF Tokens (In Session)

CSRF tokens are stored in the `Session` struct (in-memory). No separate file or cookie-only storage. The cookie is a copy of the session-bound token for the double-submit pattern.

### admin.json (MODIFIED)

Existing file gains one field:
```json
{
  "addr": "127.0.0.1:0",
  "token": "...",
  "fingerprint": "...",
  "publicAddr": "0.0.0.0:7777",
  "pid": 12345,
  "webAddr": "127.0.0.1:7780"
}
```

`webAddr` is empty string when `--web` is not given. Written by `StartHub` alongside existing fields.

## 10. Work Packages

### P1: Admin Init + Auth

**Owns exclusively:**
- `internal/admin/` (NEW package):
  - `creds.go`: `AdminCreds` struct, `InitCreds(dir, password) error`, `LoadCreds(dir) (*AdminCreds, error)`, `ConsumeRecoveryCode(dir, code) (bool, error)`, argon2id hashing, bcrypt for recovery codes.
  - `totp.go`: `GenerateSecret() (string, error)`, `VerifyCode(secret, code string) (bool, int, error)` (returns matched step for replay tracking), `GenerateQRURI(hostname, secret string) string`.
  - `qr.go`: `RenderTerminal(w io.Writer, data string) error`, minimal QR encoder.
  - `session.go`: `SessionManager` (create, validate, destroy, cleanup goroutine), idle and absolute timeout logic.
  - `csrf.go`: `GenerateToken() (string, error)`, `ValidateToken(session, headerToken, cookieToken string) bool`.
  - `lockout.go`: `LoginLimiter` wrapping the existing `authLimiter` pattern with per-IP and per-account maps.
  - `admin_test.go`, `totp_test.go`, `qr_test.go`, `session_test.go`, `csrf_test.go`, `lockout_test.go`.
- `commands/envmgr/parent/admin.go` (NEW): `parent admin init` command registration, interactive prompts, QR display, recovery code output.

**Dependencies:** `internal/prompt` (hidden input), `golang.org/x/crypto/argon2`, `golang.org/x/crypto/bcrypt` (already available via x/crypto).

**Does NOT touch:** any file in `internal/remote/`, any file in `internal/web/`, any file in `panel/`, any existing command file.

### P2: Web Listener + Read-Only API

**Owns exclusively:**
- `internal/web/` (NEW package):
  - `server.go`: `WebServer` struct, `Start(cfg WebConfig) error`, `Close() error`, TLS setup, listener lifecycle.
  - `handler.go`: `NewHandler(hub *remote.Hub, sessMgr *admin.SessionManager, credsLoader func() (*admin.AdminCreds, error)) http.Handler`, route registration, middleware chain.
  - `api_machines.go`: handlers for `GET /api/v1/machines`, `GET /api/v1/machines/{name}`, `GET /api/v1/machines/{name}/inventory`.
  - `api_profiles.go`: handlers for `GET /api/v1/profiles`, `GET /api/v1/profiles/{name}`, `POST /api/v1/profiles/{name}/reveal`.
  - `api_login.go`: handler for `POST /api/v1/login`.
  - `middleware.go`: session validation middleware, CSRF validation middleware, lockout middleware.
  - `embed.go`: `//go:embed all:dist` and SPA fallback handler.
  - `placeholder.go`: placeholder HTML when dist is empty.
  - `server_test.go`, `api_machines_test.go`, `api_profiles_test.go`, `api_login_test.go`, `middleware_test.go`.
- Modifications to `internal/remote/admin.go`: extend `RunningHub` with web listener fields, modify `StartHub` to accept `WebConfig`, add web listener startup/shutdown.
- Modifications to `internal/remote/hub.go`: add `OpReveal` handling in result processing (value extraction), add `WebHandler()` method or delegate to `internal/web`.
- Modifications to `internal/remote/ops.go`: add `OpReveal` constant, `Validate` case, result `Value` field.
- Modifications to `commands/envmgr/parent/serve.go`: add `--web`, `--web-addr`, `--web-cert`, `--web-key` flags, pass `WebConfig` to `StartHub`, add non-loopback refusal check.
- Modifications to child's `ExecuteJob` (in `internal/remote/agent.go` or wherever job execution lives): add `OpReveal` case.

**Dependencies:** P1's `internal/admin/` package (session manager, CSRF, lockout, creds loader). `internal/remote/` types (Hub, AgentStatus, InventoryResult).

**Does NOT touch:** any file in `internal/admin/`, any file in `panel/`.

### P3: UI Scaffold + Screens

**Owns exclusively:**
- `panel/` directory (entire tree as described in section 6).
- `panel/package.json`, `panel/vite.config.ts`, all source files, all tests.
- `internal/web/dist/index.html` (placeholder only; overwritten by build).

**Dependencies:** P2's API contract (TypeScript types in `panel/src/api/types.ts` must match the JSON shapes in section 5). Does NOT depend on P2's Go implementation — can be developed against a mock server or the contract alone.

**Does NOT touch:** any file in `internal/admin/`, any file in `internal/web/` (except the placeholder), any file in `internal/remote/`, any existing command file.

## 11. Acceptance Criteria Per Package

### P1: Admin Init + Auth

- [ ] `internal/admin/creds.go`: `InitCreds` writes `admin-creds.json` with correct argon2id hash, TOTP secret, 10 bcrypt-hashed recovery codes, and createdAt. File mode 0600.
- [ ] `internal/admin/creds.go`: `LoadCreds` reads and parses the file. Returns typed error when file missing.
- [ ] `internal/admin/creds.go`: `ConsumeRecoveryCode` finds matching hash, removes it, rewrites file atomically. Returns false for non-matching codes. Constant-time scan.
- [ ] `internal/admin/totp.go`: `GenerateSecret` produces 20-byte base32 secret. `VerifyCode` accepts current ± 1 step, rejects others. Returns matched step index.
- [ ] `internal/admin/qr.go`: `RenderTerminal` produces valid Unicode QR output. Fallback to text URI on non-terminal.
- [ ] `commands/envmgr/parent/admin.go`: `parent admin init` prompts for password (hidden), validates min length, generates TOTP, renders QR, prints recovery codes, writes creds file.
- [ ] `parent admin init` refuses when hub is running (PID alive).
- [ ] `parent admin init` refuses when creds file exists (without `--force`).
- [ ] All tests use temp ENVMGR_HOME. No real gopass/gnupg touched.
- [ ] `go vet ./internal/admin/...` and `go test ./internal/admin/...` pass.
- [ ] `go vet ./commands/envmgr/parent/...` and `go test ./commands/envmgr/parent/...` pass.

### P2: Web Listener + Read-Only API

- [ ] `--web` flag enables the web listener. Without it, no web server starts.
- [ ] `--web-addr` defaults to `127.0.0.1:7780`. Custom address accepted.
- [ ] `--web-cert`/`--web-key` load custom TLS cert. Without them, hub identity cert reused.
- [ ] Web listener never serves `/v1/agent/*` or `/admin/v1/*`. Verified by test hitting those paths and getting 404.
- [ ] Child listener never serves `/api/v1/*` or the SPA. Verified by test.
- [ ] Non-loopback `--web-addr` refused when `admin-creds.json` missing or has no TOTP secret. Error message clear.
- [ ] Loopback `--web-addr` prints warning to stderr.
- [ ] `POST /api/v1/login` accepts password + totpCode, returns session cookie + CSRF token. Rejects wrong credentials with 401 (no detail).
- [ ] Session cookie has `HttpOnly; Secure; SameSite=Strict` attributes. Verified by test inspecting Set-Cookie header.
- [ ] Idle timeout (30 min) destroys session. Verified by test with mocked time.
- [ ] Absolute timeout (12 h) destroys session. Verified by test with mocked time.
- [ ] CSRF validation rejects state-changing requests without valid token. Returns 403.
- [ ] Lockout per IP after 5 failures. Returns 429 with Retry-After.
- [ ] Lockout per account after 10 failures. Returns 429.
- [ ] `GET /api/v1/machines` returns correct JSON shape with online state.
- [ ] `GET /api/v1/machines/{name}` returns full detail with inventory.
- [ ] `GET /api/v1/machines/{name}/inventory` returns raw InventoryResult.
- [ ] `GET /api/v1/profiles` returns masked profiles grouped by machine. Locked profiles have empty varNames.
- [ ] `GET /api/v1/profiles/{name}` returns instances across machines.
- [ ] `POST /api/v1/profiles/{name}/reveal` with valid TOTP returns value. Response has no-cache headers.
- [ ] Reveal refuses locked profiles with 400.
- [ ] Reveal with invalid TOTP returns 401.
- [ ] Reveal relays to child; child returns value for non-reference profiles.
- [ ] Reveal returns error for reference profiles from child side (defense in depth).
- [ ] Older child "unknown operation" for reveal mapped to CodeUnknownOperation.
- [ ] No values appear in any log output. Verified by grep in tests.
- [ ] `admin.json` includes `webAddr` field.
- [ ] Tests use real hub on 127.0.0.1:0 with temp ENVMGR_HOME.
- [ ] `go vet ./internal/web/...` and `go test ./internal/web/...` pass.
- [ ] `go vet ./internal/remote/...` and `go test ./internal/remote/...` pass.

### P3: UI Scaffold + Screens

- [ ] `panel/` directory exists with valid package.json, vite.config.ts, tsconfig files.
- [ ] `npm ci && npm run build` produces `panel/dist/` with index.html and assets.
- [ ] `npm test` passes (vitest).
- [ ] Theme matches site's visual language: olive accent, JetBrains Mono, flat surfaces, dark-first.
- [ ] Placeholder page renders when `internal/web/dist/` contains only the placeholder HTML.
- [ ] Go build succeeds with placeholder (no UI build required for compilation).
- [ ] Login screen: password + TOTP inputs, sign-in button, error display, redirect on success.
- [ ] Machine list screen: cards with name, OS, online status, last seen. Empty state shown.
- [ ] Machine detail screen: tabs for system/profiles/hosts/dotfiles/packages. Correct data display.
- [ ] Profile list screen: table with name, machines, variable count, locked indicator. Search filter.
- [ ] Profile detail screen: instances with masked variables. Reveal button on non-locked profiles. Lock banner on locked profiles.
- [ ] Reveal dialog: TOTP input, success shows value inline, failure shows error.
- [ ] Protected routes redirect to /login when unauthenticated.
- [ ] API client sends CSRF token header on state-changing requests.
- [ ] API client handles 401 by redirecting to /login.
- [ ] No hardcoded strings in components; all copy in content.ts.
- [ ] `npm run typecheck` passes.
- [ ] `npm run lint` passes.

## 12. Security Considerations

### Cookie Flags
- `HttpOnly` prevents XSS-based session theft.
- `Secure` ensures cookies travel only over TLS (always true; web listener is TLS-only).
- `SameSite=Strict` prevents cross-site request inclusion, complementing CSRF tokens.

### CSRF
- Double-submit cookie pattern with server-side session binding.
- Every state-changing endpoint validates both the header and cookie values.
- `SameSite=Strict` provides defense-in-depth even if CSRF validation has a bug.

### Lockout
- Per-IP limiter prevents brute-force from a single source.
- Per-account limiter prevents distributed brute-force across IPs.
- Exponential backoff on IP; fixed 15-minute lock on account.
- Lockout state is in-memory (resets on restart; acceptable for single-admin tool).

### TOTP Replay Prevention
- Verification accepts current ± 1 step (30-second window each side).
- The matched step index should be tracked per-session to reject the same code twice within the window. Implementation: store `lastTOTPStep int64` in the session struct; reject if the new step <= lastTOTPStep.
- This prevents an attacker who intercepts a valid TOTP code from replaying it within the same 30-second window.

### Recovery Code One-Time Use
- Each code is bcrypt-hashed and stored in an array.
- On successful use, the matching hash is removed and the file rewritten.
- Constant-time scan prevents timing-based enumeration of valid codes.
- When all codes are consumed, the array is empty; no further recovery logins possible until re-init.

### Bind Refusal
- Non-loopback web listener refused without admin+TOTP. Prevents accidental exposure before authentication is configured.
- Mirrors the existing child listener warning pattern.

### Listener Isolation
- Three separate `http.ServeMux` instances. No shared routing.
- Web listener cannot reach agent endpoints; child listener cannot reach panel endpoints.
- Verified by integration tests that attempt cross-listener access.

### No Values Without Reveal
- Inventory payloads never contain values (enforced at child, verified by tests).
- Profile listing endpoints return only variable names.
- Values returned only through the explicit reveal endpoint with TOTP re-check.
- Reveal response carries no-cache headers.
- Values never logged, never cached server-side, never stored in sessions.

### Stdout Clean
- All warnings, errors, and informational messages from the web listener go to stderr (via the hub logger).
- stdout remains clean for activation shell code (existing invariant preserved).

## 13. Open Questions for the Owner

1. **New npm dependency: `react-router-dom`.** The panel needs client-side routing for multi-screen navigation. This is the only new dependency beyond what `site/` uses. Recommendation: approve. Alternative: implement routing with hash-based navigation and no dependency (more work, worse UX). **Default: approve react-router-dom.**

2. **TOTP secret storage: plaintext vs encrypted.** The design stores the TOTP secret in plaintext in `admin-creds.json` (mode 0600). Encrypting it would require a key derivation scheme (from what? the password? a separate key file?) that adds complexity. For a single-admin local tool where ENVMGR_HOME is already the trust boundary, plaintext is reasonable. Recommendation: keep plaintext. **Default: plaintext.**

3. **Re-init with `--force`.** When admin-creds.json exists, `admin init` refuses unless `--force` is passed. Should `--force` also require re-entering the old password as proof of ownership? Recommendation: no; physical access to the machine is the trust boundary, and the file is mode 0600. **Default: no old password required.**

4. **Session cleanup goroutine interval.** The design proposes every 5 minutes for expired session eviction. This is adequate for single-admin use. Recommendation: keep 5 minutes. **Default: 5 minutes.**

5. **Reveal operation on older children.** When a child does not support `OpReveal`, the panel shows "update envmgr on this machine." Should the panel also disable the reveal button preemptively based on the child's envmgr version from inventory? Recommendation: yes, disable the button and show a tooltip "requires envmgr X.Y.Z+" when the version is known to be too old. This avoids a round-trip that will fail. **Default: disable button based on version check.**
