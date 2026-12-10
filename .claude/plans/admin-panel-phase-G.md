# Admin Panel Phase G: Admin Username, Panel Layout, Config-Server Profiles

Status (2026-12-09): design note (GS1), written on branch `g/design` on top of `phase-f` (phases A to F built; F still under its final gate). Nothing is built. The owner decided three things on 2026-12-09 after using the panel in a browser; this note calls them **G1**, **G2** and **G3**, as the owner did. The progress steps of this phase use the ids **GS1** to **GS10** (`admin-panel-progress.md`) and the work packages are named `wp-...`, so neither clashes with the owner's ids. Where the owner left a choice, the note takes the more conservative option that still meets the request and says why (section 11); the few choices that change what the owner will see are open questions (section 12). Binding sources: `.claude/plans/admin-panel.md` (what stays as it is, the grants rule, the TOTP list), the phase D note (route table, tokens, idempotency, webhooks), the phase E note (child-local allowances, `agent allow`, `/v1/agent/caps`), the phase F note (`Target.Allowance(cap)`, the loopback refusal of panel-only ops, the minimum-version pattern), `.claude/docs/config-server.md` and `.claude/plans/config-server.md`. This note names functions and files, never line numbers.

The owner's three decisions:
- **G1 Admin username:** the login becomes username + password + 6-digit TOTP code (or a recovery code). `envmgr parent admin init` asks for a username; an existing `admin-creds.json` without one gets `admin`. Every wrong part answers the same fixed text and counts the same in the lockout; the audit log and `admin.login_failed` name the username where they named `admin`. One admin account stays.
- **G2 Panel layout** like the owner's other sites (arcade.nvim, repository `nvim-skill-arcade-challenges`, and this repository's `site/`): a wordmark `envmgr` plus `.admin` in the accent colour, top navigation as outlined pill buttons with the current page filled, the login card in the same style.
- **G3 Config-server profiles in the panel, with attach and detach:** the panel shows a profile's config-server source and separates local overrides from the names that come from the server; the child's inventory reports the source's state; two new relayed operations attach a source to a profile and detach it.

Precondition: phase G starts after phase F is merged (G3 reuses E's child-local allowances and F's `Target.Allowance(cap)`; G1 and G2 depend on nothing after D and could start earlier). G builds on these contracts:
- **D:** `apiRouteRules` with `routeRegistrar` and the coverage test, `scopeNever`, idempotency after authentication (`cache`, `marker`, `none`), `hdlSessionOnly`, `hdlValidMachine`, `hdlTOTPGate` (400 "totpCode is required", 401 `{"error":"invalid TOTP code"}`, 429 while locked), `hdlRelayErr`, `hdlChildRefusal`, `hdlAuditResult`, `relayAuditMessage`, `requestActor`, the 1 MiB body cap, webhook payload keys `event, ts, machine, profile, variable, op, error, user, ip` (plus F's `request, state`), `emitResultLocked`, `markDirtyAfter`, `cleanChildResult`.
- **E:** `LocalCaps`, `Binding.Allowed`, `envmgr agent allow|deny <cap>` with a per-cap disclosure, `POST /v1/agent/caps`, `HubState.SetLocalCap`, the narrowing reconcile, the hub dropping its mirror on a `not_granted` answer, `writeJSONErrorCode`, `ApiError.code`, `compareVersions`, the older-hub inventory fallback in `Agent.uploadInventory` and `Agent.once` (`omitDetail`, `withoutDetail`).
- **F:** `Target.Allowance(cap string)`, `grantRefusal(rec, job)`, the loopback admin relay refusing panel-only ops (`hub.go`, "... are only available from the panel"), `removableCaps` in `api_grants.go`, `MIN_PACKAGES_VERSION = '1.0.0-beta.7'` (provisional).
- **Config server (local feature):** `profile.Source` (`type`, `server`, `app`, `env`) with `Source.Validate`, `configsrc.NormalizeServer`, `configsrc.ValidSegment`, `configsrc.Account`, `FindKeyContext` (order: `$ENVMGR_CONFIG_API_KEY`, the app/env key, the server-wide key), `Client.Fetch` (no redirects, 5 s, 1 MiB, the key redacted from every message), `Cache` (`<home>/cache/config/<hash>.json`, 0600, last successful answer, served only when the server is unavailable), `resolve.Resolver.Remote`, `profileops.SetSource`, `putProfile` keeping the child's own source (D21).

## 1. Scope and Non-Goals

**Delivers (GS1-GS10, ids per `admin-panel-progress.md`):**
- GS1 this design note.
- GS2 (G1) the admin username: `admin init --username` and its question, the stored username with the `admin` default for older files, login with username, the same refusal and lockout for every wrong part, the username in audit entries and `admin.login_failed`, the username in the TOTP label, the panel's login form with a username field and a recovery-code switch.
- GS3 (G2) the panel layout: theme tokens copied from `site/src/theme.ts` (dark scheme), the wordmark, the pill navigation, the login card, no third-party font request.
- GS4 (G3) the child side of config-server profiles: the `config` allowance (`envmgr agent allow config`), the `config.attach` and `config.detach` operations, the parent mark on a source, the key lookup rule for parent-set sources, the fetch status file, the inventory's config block (from files only: no network, no credential store), the local commands `envmgr config check <profile>` and `envmgr config detach <profile>`.
- GS5 (G3) the hub and API side: the grant check, the inventory block's validation, `PUT` and `DELETE /api/v1/machines/{machine}/profiles/{profile}/source`, the `config` block in the profile routes, the reveal refusal for remote names, the audit ops, `profile.changed` with `op`, grant removal for `config`.
- GS6 (G3) the panel side: source badge and card, local overrides apart from remote names, attach and detach dialogs, grant and update banners.
- GS7 tests (section 9).
- GS8 docs (section 13).
- GS9 `code-review` and `security-review` passed, findings fixed.
- GS10 owner accepted phase G.

**Does NOT deliver:**
- several admin accounts, roles, or a username change without `admin init --force` (one account stays: master plan decision 8)
- a username or password reset from the web
- a light colour scheme or a theme switch in the panel (decision G2-4), any new npm package, a shared package between `site/` and `panel/`
- any API key travelling to, from or through the parent: no field carries one, no operation asks for one, and the child never stores one it did not get from its own person
- a remote value of a config-server profile leaving the child: not in the inventory, not in a relay answer, not through reveal
- a fetch from the config server started by the parent: attach fetches nothing, the inventory fetches nothing and reads no credential store, only an activation or a local `envmgr config check` on the machine fetches
- a parent replacing a source that the person at the machine set (`source_local`)
- `$ENVMGR_CONFIG_API_KEY` for a source a parent set (section 4.5)
- an `envmgr parent config` CLI, the loopback admin relay for `config.*`, fan-out of attach over tags, templates carrying a source
- write-back to the config server, server-side resolution for children, `config status` beyond `config check`

## 2. G1: Admin username

### 2.1 Rules

- **Username:** 1 to 32 bytes, `^[a-z][a-z0-9._-]{0,31}$` (lower-case ASCII letter first, then lower-case letters, digits, `.`, `_`, `-`). No `:`, so it can never look like an audit actor `token:<name>`; no upper case, so the login compares it exactly (decision G1-2). `admin.ValidateUsername(s string) error` holds the rule; the error text is fixed: "username must be 1-32 characters: a lower-case letter, then lower-case letters, digits, '.', '_' or '-'".
- **Default:** `admin.DefaultUsername = "admin"`.
- **One account:** the account the lockout and the TOTP step belong to is the one admin account, not the username typed. `admin.AccountKey = "account"` is the fixed key of that account in `LoginLimiter` (decision G1-3). When several accounts come, it becomes the account's stable id.

### 2.2 Stored credentials

```go
type AdminCreds struct {
    Username      string    `json:"username,omitempty"` // G1; "" in files older than G
    PasswordHash  string    `json:"passwordHash"`
    TOTPSecret    string    `json:"totpSecret"`
    RecoveryCodes []string  `json:"recoveryCodes"`
    CreatedAt     time.Time `json:"createdAt"`
}
```

- `LoadCreds` sets `Username = DefaultUsername` when the field is empty or missing (an older file: no break) and refuses a stored username that fails `ValidateUsername` with "admin-creds.json: invalid username (run `envmgr parent admin init --force`)". It never rewrites the file by itself; the next write (`ConsumeRecoveryCode`) stores the username it loaded, `admin` included. An older envmgr reading a file with `username` ignores the field (lenient decode), so a downgrade logs in without a username field and keeps working.
- `InitCreds(dir, username, password string) ([]string, error)` (signature change; the only caller is `admin init`) validates the username first.
- The TOTP label of the QR becomes `envmgr:<username>@<hostname>` (issuer `envmgr`): `GenerateQRURI(label, secret)` takes the whole label. Only new inits get it; an authenticator enrolled earlier keeps working (the label is cosmetic, the secret is unchanged).

### 2.3 `envmgr parent admin init`

- New flag `--username <name>`.
- Without the flag and with stdin a terminal: asks "Admin username [admin]:" (line input, `prompt.NewReader`), empty answer = `admin`; an invalid answer prints the fixed rule text and asks again, at most 3 times, then exits 1.
- Without the flag and stdin not a terminal: `admin` (scripts that pipe two password lines keep working unchanged).
- An invalid `--username` exits 1 before any password question.
- Prints, at the end, "Sign in to the panel as <username>." on stderr.
- `--force` may change the username (the hub must be stopped, as today; sessions die with the hub).

### 2.4 Login

**Request** (`POST /api/v1/login`, unchanged route, `scopeNever`, `idemNone`):
```json
{"username": "vini", "password": "...", "totpCode": "123456"}
{"username": "vini", "password": "...", "recoveryCode": "abcd-efgh-ijkl-mnop"}
```
**Response** 200: `{"csrfToken": "<token>", "username": "vini"}` (new field; the panel shows it in the header). Cookies unchanged.

**Order in `api_login.go`:**
1. `loginAllowed`: `CheckIP(ip)`, then `CheckAccount(admin.AccountKey)`; a lock answers 429 with `Retry-After`, as today.
2. Strict decode (`decodeJSON`); a malformed body is 400 and not counted (unchanged); both `totpCode` and `recoveryCode` is 400 "provide either totpCode or recoveryCode, not both" and not counted (unchanged).
3. Load creds (500 "internal error" on failure, unchanged).
4. `userOK := subtle.ConstantTimeCompare(sha256(req.Username), sha256(creds.Username)) == 1`. Digests make the comparison length-independent; the typed value is never logged, stored or echoed.
5. `pwOK := admin.VerifyPassword(creds.PasswordHash, req.Password)` runs **always**, also when the username is wrong or empty, so the argon2id cost does not tell a wrong username from a wrong password.
6. Missing username, missing password, missing second factor, `!userOK` or `!pwOK`: `failLogin` (401 `{"error":"invalid credentials"}`, `FailIP(ip)`, `FailAccount(admin.AccountKey)`, `admin.login_failed`). The second factor is checked only after both pass (as today for the password).
7. `checkSecondFactor` unchanged (TOTP step claim for the account, or `ConsumeRecoveryCode`); a failure is `failLogin`.
8. Session: `sessMgr.CreateWithTOTPStepFor(creds.Username, step)` or `CreateFor(creds.Username)`. `SuccessIP(ip)`, `SuccessAccount(admin.AccountKey)`.

- **Every wrong part is the same failure:** a wrong or missing username, a wrong password, a wrong or replayed TOTP code and a wrong recovery code all answer exactly 401 `{"error":"invalid credentials"}` and count once against the IP and once against the one account. A wrong username therefore counts against the account too (the owner's "counts the same way"): an attacker who does not know the username can still lock the account for 15 minutes after 10 failures, exactly as today, and the lock tells them nothing about the username (decision G1-3).
- **Recovery-code login** keeps working: username + password + recovery code; the panel gains a switch for it (section 3.6).
- **No `username` key** in the body (an older panel build in a browser cache): a counted failure, not a 400; the embedded panel ships with the hub, and API tokens never log in (decision G1-5).
- **Known timing limit (unchanged by G):** after a correct username and password, a recovery-code login scans ten bcrypt hashes (about half a second), a TOTP login does not; the timing therefore still tells "username and password right" from "wrong", as it told "password right" before G. The second factor still holds. Recorded in `.claude/docs/admin-panel.md`, "Limits".

### 2.5 Sessions, actor, audit, webhooks

- `admin.Session` gains `User string`. New `SessionManager.CreateFor(user string)` and `CreateWithTOTPStepFor(user string, step int64)`; the existing `Create()` and `CreateWithTOTPStep(step)` stay as wrappers passing `DefaultUsername`, so the existing tests compile unchanged.
- **One TOTP step per account:** `SessionManager.lastTOTPStep` stays the one account's (it never keys on the typed username); a code accepted by a login or a re-check in any session is refused everywhere, as today. The comment says "the one admin account".
- `requestActor(r)` returns `"token:<name>"` for a token, else `getSession(r).User`, else `admin.DefaultUsername` (a request with no session never reaches an audited handler; the fallback only keeps the type total). The hub log lines that name the actor follow.
- **Audit:** every entry made in a session names the session's username in `who` (it named `admin`). `apiHandlers.record` keeps `DefaultUsername` as the default for an entry without `who`; a test asserts that no handler path records without one. A file migrated with `admin` audits exactly as before.
- **Package requests:** `JobArgs.RequestedBy` stays `"admin"` for a session's request (`pkgrequest.RequestedByAdmin`): F children accept only `admin` or `token:<name>` there, and the username is the hub's account name, not the machine's business. The audit entry of the same request names the username (decision G1-6).
- **`admin.login_failed`:** fields `user` and `ip` as today. `user` is:
  - the stored username when the typed username matched it (the failure was the password or the second factor);
  - the fixed text `(unknown)` when the typed username was wrong, empty or missing. `(unknown)` breaks the username rule, so it can never be a real account. The typed name is never recorded, raw or cleaned: people type passwords into the username field, and a hostile client would otherwise write chosen text into the admin's webhook receivers (decision G1-4);
  - the stored username for a lock refusal (`loginAllowed`, before the body is read), as today's `admin` (it is a refused login to that account); `(unknown)` when the creds cannot be read there.
- `payloadFields` and `buildPayload` are unchanged: `user` is already allowed and cleaned.

### 2.6 Security notes for G1

- The username is not a secret, but it is a second thing to guess: it raises the cost of guessing slightly and gives the webhooks a useful signal (a failure that names the real username means the username is known).
- No new oracle: same status, same text, same counting, password hash always computed, constant-length comparison.
- No new input reaches a log, the audit log or a webhook.
- The account lock stays a denial-of-service lever for anyone who can reach the login (master plan; unchanged): LAN/VPN exposure first (master plan decision 6).

## 3. G2: Panel layout

### 3.1 What the panel copies, and what it does not

- **Copied, not shared:** the dark scheme of `site/src/theme.ts` (which is byte-for-byte the arcade theme) is copied into `panel/src/theme.ts` with a header comment "dark scheme copied from site/src/theme.ts; keep in step". No package, symlink or import crosses between `site/` and `panel/`: they build separately, and the panel is embedded in the Go binary. The only trivial sharing is a test: `panel/src/theme.test.ts` reads `../site/src/theme.ts` as text and checks that each copied dark token (listed in 3.2) appears there, so a change on one side fails the panel suite until the other follows (decision G2-1).
- **Dark only:** the panel keeps `palette.mode: 'dark'`, no colour-scheme switch (the site's switch needs `@mui/icons-material`, which the panel does not have, and no new npm package is allowed; the panel is a dark-first tool screen) (decision G2-4).
- **Kept:** every accessibility name and fixed text of the panel's pages and dialogs; the exports `theme`, `statusColors`, `layout` (values updated below); the routes.
- **Changed text, by the owner's decision:** the brand text `ENVMGR ADMIN` becomes the wordmark `envmgr.admin`; the nav labels `MACHINES` and `PROFILES` become `Machines` and `Profiles` (new `contentPhaseG.nav`), so all six pills read alike; page titles keep their texts.
- **Fonts:** the Google Fonts `<link>`s are removed from `panel/index.html` (decision G2-2): an admin panel on a LAN must not call a third-party host on every load (it tells Google when and from where the panel is used, and it fails offline). The font stack becomes `"JetBrains Mono", Consolas, ui-monospace, monospace`: JetBrains Mono when installed on the admin's machine, else the system monospace. No font files are committed or downloaded in G. A test checks that `panel/index.html` holds no `http:` or `https:` URL.

### 3.2 Theme tokens (`panel/src/theme.ts`)

| Token | Value | Was |
|---|---|---|
| `palette.mode` | `dark` | same |
| `primary.main` / `.dark` / `.contrastText` | `#b4b96b` / `#8f9548` / `#121212` | `#b4b96b` / `#7d8233` / `#1a1a1a` |
| `secondary.main` / `.contrastText` | `#f5f5f5` / `#121212` | none |
| `background.default` / `.paper` | `#121212` / `#222222` | `#121212` / `#1e1e1e` |
| `text.primary` / `.secondary` | `#f5f5f5` / `#a7a9a3` | `#e0e0e0` / `#a0a0a0` |
| `divider` | `rgba(245,245,245,0.12)` | MUI default |
| `success` / `warning` / `error` / `info` | `#b3bb4b` / `#e5a530` / `#ff4d4d` / `#4b9bb3` | `#4caf50` / `#ff9800` / default / default |
| `typography.fontFamily` | `"JetBrains Mono", Consolas, ui-monospace, monospace` | `"JetBrains Mono", monospace` |
| `typography.h1`-`h4` | weight 800/800/700/700, uppercase, as the site | weight 700, uppercase |
| `typography.h5`, `h6` | weight 700, no transform (as the site) | uppercase |
| `typography.button` | `textTransform: 'none'`, weight 600 | uppercase, 700 |
| `shape.borderRadius` | 10 | 4 |
| `MuiPaper` | `elevation: 0`, `backgroundImage: 'none'`, `border: 1px solid divider` | no border on Paper |
| `MuiCard` | `elevation: 0` | border by override |
| `MuiButton` | `disableElevation`, `borderRadius: 999`, `paddingInline: 18` | radius 999 |
| `MuiChip` | `borderRadius: 999`, weight 600 | radius 999 |
| `MuiOutlinedInput` | `borderRadius: 15` | default |
| `MuiAlert` | `borderRadius: 10` | default |
| `MuiDialog` paper | `borderRadius: 10`, border as Paper | default |

- `statusColors`: `online: '#4caf50'` (kept green: the olive success is too close to the accent of the active pill to tell apart in a status chip), `offline: '#9e9e9e'`, `locked: '#e5a530'`.
- `layout.maxWidth`: 1100 (was 960), the site's width, so the six pills, the wordmark and the account area fit on one line at desktop widths; main content uses the same width.

### 3.3 Header (`components/layout/Shell.tsx`)

- `<Box component="header">`: `position: sticky`, `top: 0`, `zIndex: 20`, `bgcolor: background.default`, `borderBottom: 1px solid divider`. No AppBar, no shadow.
- Inner `<Stack>`: `maxWidth: layout.maxWidth`, `mx: auto`, `px: { xs: 2, sm: 3 }`, `py: 1`; `direction: { xs: 'column', md: 'row' }`, `alignItems: { xs: 'stretch', md: 'center' }`, `gap: { xs: 0.5, md: 3 }` (the arcade TopBar's layout).
- Row 1 (on a phone; inline on desktop): the wordmark on the left; on `xs` only, the account area on the right (`justifyContent: space-between`).
- **Wordmark:** `<Typography component={RouterLink} to="/machines">` with text `envmgr` and `<Typography component="span" color="primary">.admin</Typography>`; `fontWeight: 800`, `letterSpacing: '-0.01em'`, `fontSize: '1.125rem'`, `color: text.primary`, `textDecoration: none`, `whiteSpace: nowrap`. Its accessible name is its text, "envmgr.admin" (`contentPhaseG.wordmark = { base: 'envmgr', accent: '.admin' }`). Focus ring as the pills.
- **Nav:** `<Stack component="nav" aria-label="Main">`, `direction: row`, `gap: 0.75`, `flex: 1`, `overflowX: auto`, `py: 0.5` (room for the focus ring), `scrollbarWidth: thin`. Six pills in this order: Machines `/machines`, Profiles `/profiles`, Audit `/audit`, Templates `/templates`, Tokens `/tokens`, Webhooks `/webhooks` (labels from `contentPhaseG.nav`, `contentPhaseC.nav`, `contentPhaseD.nav`).
- **Account area** (desktop: right end; phone: row 1): `Typography variant="body2" color="text.secondary"` with `contentPhaseG.signedInAs(username)` ("signed in as vini"; hidden when the username is unknown, e.g. after a page reload that kept the session), then the Logout button (3.4).
- `<title>` of the document stays `envmgr admin`.

### 3.4 Pills and buttons

- **Nav pill, inactive:** `<Button component={RouterLink} to=... variant="outlined" color="inherit" size="small">`, `sx`: `borderRadius: 999`, `paddingInline: '14px'`, `minHeight: 32`, `whiteSpace: nowrap`, `fontWeight: 600`, `borderColor: 'divider'`, `color: 'text.secondary'`; hover: `borderColor: 'primary.main'`, `color: 'text.primary'`, `bgcolor: 'transparent'`.
- **Nav pill, active** (the current page): `variant="contained" color="primary"` (fill `#b4b96b`, text `#121212`), same size and padding, `aria-current="page"`; hover: `bgcolor: 'primary.dark'`. Active when `pathname === to` or starts with `to + '/'` (so `/machines/laptop` lights Machines and `/profiles/dev` lights Profiles).
- **Focus (all pills, wordmark, Logout):** `&:focus-visible { outline: 2px solid primary.main; outlineOffset: 2px }`; never removed.
- **Logout:** `<Button variant="text" color="inherit" size="small">` with `content.common.logout`, `opacity: 0.8`, pill radius (it is an action, not a page, so it is not a nav pill).
- **Primary action (forms, dialogs):** `variant="contained" color="primary"`, pill, `disableElevation`. **Secondary:** `variant="outlined" color="inherit"` with `borderColor: divider`. **Danger** (delete, detach, remove grant): `variant="outlined" color="error"`; inside a confirm dialog the confirming button is `contained color="error"`. The theme gives every Button the pill radius and `paddingInline: 18` (14 for `size="small"` through the pill `sx` above only).
- Labels keep their content texts; `textTransform: none` means mixed-case texts show as written.

### 3.5 Main area

- `<Container component="main">` keeps `flex: 1`, `py: 4`, `maxWidth: layout.maxWidth`. Page titles (`h4`, uppercase) keep their texts. Cards and tables take the Paper border from the theme; no shadows anywhere.

### 3.6 Login card (`pages/Login.tsx`)

- Page: `minHeight: 100vh`, centred, `bgcolor: background.default`, `p: 2`.
- Above the card (centred, `mb: 3`): the wordmark as `<Typography component="h1">`, `fontSize: '1.75rem'`, `fontWeight: 800`, `letterSpacing: '-0.01em'` (`envmgr` + `.admin` in primary). Under it `body2`, `color: text.secondary`: `contentPhaseG.login.subtitle` "Sign in to the parent hub".
- `<Card>`: `width: 100%`, `maxWidth: 400`, border from the theme (1 px divider), radius 10, `bgcolor: background.paper` (`#222222`), no shadow; `CardContent` `p: 4`, `'&:last-child': { pb: 4 }`.
- Fields, all `fullWidth`, `margin="normal"`, outlined (radius 15), in this order:
  1. **Username:** label `contentPhaseG.login.usernameLabel` "Username", `autoComplete="username"`, `autoCapitalize="none"`, `autoCorrect="off"`, `spellCheck={false}`, `autoFocus`, `required`, `maxLength` 32 on the input (the server rule decides; no client error text, so nothing hints at the rule beyond the length).
  2. **Password:** label `content.login.passwordLabel` "Password" (kept), `type="password"`, `autoComplete="current-password"`, `required`.
  3. **TOTP code** (default): label `content.login.totpLabel` "TOTP Code" (kept), `inputMode="numeric"`, `autoComplete="one-time-code"`, digits only, 6 characters (unchanged behaviour). **Or recovery code** (after the switch): label `contentPhaseG.login.recoveryLabel` "Recovery code", `autoComplete="off"`, `spellCheck={false}`, up to 19 characters (`abcd-efgh-ijkl-mnop` as `admin init` prints it). `ConsumeRecoveryCode` compares the 16 letters without dashes and the server strips nothing, so the panel removes dashes and spaces before sending; the API is unchanged (an API client sends the 16 letters).
- **Switch:** under field 3, `<Button variant="text" size="small" color="inherit">` with `contentPhaseG.login.useRecovery` "Use a recovery code" / `contentPhaseG.login.useTotp` "Use a TOTP code"; switching clears the other field.
- **Submit:** `content.login.submitButton` "Sign in" (kept), `variant="contained" color="primary" size="large" fullWidth`, pill, `mt: 3`; disabled while submitting, while username or password is empty, or while the code is not 6 digits (TOTP) or not 16 letters after removing dashes (recovery).
- **Errors:** an `Alert severity="error"` (radius 10) above the submit button with the kept texts `content.login.errorGeneric` ("Invalid credentials", for every 401) and `content.login.errorLocked` (429). Nothing names which part was wrong.
- The request body carries `username` (`LoginRequest` in `api/types.ts` gains `username: string`); `AuthContext` keeps the answered `username` in memory with the CSRF token.

### 3.7 Accessibility and behaviour checks (panel tests)

- The nav is a landmark named "Main"; exactly one pill has `aria-current="page"` on each route; pills are links (`role="link"`) reachable with Tab in visual order; the wordmark is a link named "envmgr.admin".
- Every existing `getByRole`/`getByLabelText` query of the suite passes unchanged.
- Colour contrast: active pill text `#121212` on `#b4b96b` (about 9:1); inactive pill text `#a7a9a3` on `#121212` (about 8:1); the accent `.admin` on `#121212` (about 9:1).

## 4. G3: Config-server profiles in the panel

### 4.1 What travels, in one picture

```text
person at the child                   child (agent)                      hub / panel
-------------------                   -------------                      -----------
envmgr config login  --key-->  OS credential store                       (never a key)
envmgr use dev  --fetch-->  config server  --values--> shell only        (never a value)
                            cache/config/<hash>.json (values, 0600)
                            cache/config/<hash>.status.json (codes, times)
                                       |
                            inventory: source, key state, codes, times,
                            remote NAMES from the cache  ------------->  panel: badge, card, names
                                       ^
            config.attach {profile, server, app, env} / config.detach {profile}  <---  panel (TOTP for attach)
```

### 4.2 Child data

**Profile mark** (`internal/profile/store.go`):
```go
// SourceFromParent marks a Source a parent set (config.attach). Such a source
// never uses $ENVMGR_CONFIG_API_KEY (internal/resolve), and a parent may replace
// it; a source the person set (profile add --from-config, the wizard) a parent
// cannot replace. A local SetSource clears it. Omitted when false.
SourceFromParent bool `json:"sourceFromParent,omitempty"`
```
- `Profile.Validate`: `SourceFromParent` without `Source` is invalid.
- `profileops.SetSource` (every local path) sets `SourceFromParent = false`: running `envmgr profile add <name> --from-config <app>/<env> --server <url> --force` on the machine makes a parent-set source the person's own.
- New `profileops.ClearSource(store, name) (changed bool, err error)`: removes `Source` and the mark under the store lock; local `vars` stay.
- `putProfile` (D21) keeps `SourceFromParent` with the source; `executeGet` clears it in its answer as it clears `RemoteWritten` (an older hub decodes strictly), so neither mark ever reaches a hub through `get`.

**Fetch status** (new `internal/configsrc/status.go`): one file per credential-store account (`configsrc.Account`), `<home>/cache/config/<hash>.status.json`, 0600, atomic write (the cache's temp-and-rename), where `<hash>` is the first 16 hex characters of SHA-256 over the account string with a `status\n` prefix (never the same name as a cache file).
```go
type Status struct {
    Version     int        `json:"version"`               // 1
    Account     string     `json:"account"`               // configsrc.Account(server, app, env); "" app/env for a server-wide entry
    KeyState    string     `json:"keyState"`              // KeyStored | KeyEnv | KeyMissing (never the key)
    KeyScope    string     `json:"keyScope,omitempty"`    // "app" or "server" with KeyStored
    KeyAt       time.Time  `json:"keyAt"`                 // when a local command last saw the key state
    LastOkAt    *time.Time `json:"lastOkAt,omitempty"`    // last successful fetch
    LastError   string     `json:"lastError,omitempty"`   // one of ErrorCodes, "" after a success
    LastErrorAt *time.Time `json:"lastErrorAt,omitempty"`
}
const (KeyStored = "stored"; KeyEnv = "env"; KeyMissing = "missing"; KeyUnknown = "unknown") // unknown: never written, only reported
var ErrorCodes = []string{"no_key", "key_store_error", "unauthorized", "not_found", "bad_request",
    "redirect_refused", "server_error", "unreachable", "timeout", "invalid_response"}
func ErrorCode(err error) string // maps Fetch and key lookup errors to ErrorCodes; "" for nil; context.Canceled maps to "" (an interrupted command records nothing)
func RecordStatus(dir string, s Status) error
func ReadStatus(dir, server, app, env string) (Status, bool) // the app/env entry
func ReadServerStatus(dir, server string) (Status, bool)    // the server-wide entry
```
- Code mapping: `ErrNoKey` `no_key`; a credential-store error or a lookup that timed out `key_store_error`; `ErrAuth` (401, 403) `unauthorized`; `ErrNotFound` (404) `not_found`; another 4xx `bad_request`; a 3xx `redirect_refused`; `Unavailable` with HTTP 5xx `server_error`; a refused connection, DNS or other transport failure `unreachable`; a deadline `timeout`; an answer over 1 MiB or one that does not parse `invalid_response`.
- **Writers (all in the person's own processes):** `resolve.Resolver.Remote` after every key lookup and fetch (best effort, errors ignored: bookkeeping must never fail an activation; a cache fallback records the fetch's error and keeps `LastOkAt`); `envmgr config login` (`stored`, scope by `--server-wide`, for that account); `envmgr config logout` (`missing` for that account); `envmgr config check`. The agent never writes it.
- The status holds no value, no key, no URL beyond the account string (server URL, app, env: names the profile already holds) and no server text.

### 4.3 Inventory block

`InventoryProfile` gains `Config *InventoryConfig \`json:"config,omitempty"\`` (only for a profile with a `Source`):
```go
type InventoryConfig struct {
    Type           string     `json:"type"`                     // "config-server"
    Server         string     `json:"server"`                   // normalized URL, as stored
    App            string     `json:"app"`
    Env            string     `json:"env"`
    SetBy          string     `json:"setBy"`                    // "local" | "parent"
    KeyState       string     `json:"keyState"`                 // stored | env | missing | unknown
    KeyScope       string     `json:"keyScope,omitempty"`       // app | server (with stored)
    LastOkAt       *time.Time `json:"lastOkAt,omitempty"`
    CachedAt       *time.Time `json:"cachedAt,omitempty"`       // the cache entry's fetchedAt
    LastError      string     `json:"lastError,omitempty"`      // configsrc.ErrorCodes
    LastErrorAt    *time.Time `json:"lastErrorAt,omitempty"`
    RemoteCount    int        `json:"remoteCount"`              // names in the cache entry
    RemoteNames    []string   `json:"remoteNames"`              // sorted, at most MaxRemoteNames
    RemoteNamesCut bool       `json:"remoteNamesCut,omitempty"` // more than fit
    NoCache        bool       `json:"noCache,omitempty"`        // no cache entry for this server/app/env
    Invalid        bool       `json:"invalid,omitempty"`        // set by the HUB only (4.8)
}
```
- **Sources of each field, files only** (new `internal/remote/inventory_config.go`): `Type/Server/App/Env/SetBy` from the profile; `KeyState/KeyScope` from the newer of `ReadStatus(app/env)` and `ReadServerStatus(server)` by `KeyAt` (a server-wide `stored` counts for every app/env of that server; a server-wide `missing` only when the app/env entry is not newer), `unknown` when neither exists; `LastOkAt/LastError/LastErrorAt` from the app/env entry; `CachedAt`, `RemoteCount`, `RemoteNames` and `NoCache` from `Cache.Get(server, app, env)`: the names are the keys of its `Vars`, filtered again by `profile.ValidVar`, the `ENVMGR_` rule and 128 bytes, sorted. The values are read into memory by `Cache.Get` and dropped; nothing of them is copied.
- **No network, no credential store at inventory time:** the block reads three files. The agent process never calls `FindKey`, `FindKeyContext`, `keyring` or `Client.Fetch` (a source scan pins it, section 9 group 5). Reason: a credential-store read from a background agent can show an unlock dialog (a locked Linux Secret Service), and a fetch would contact a server the person did not ask for at that moment (decision G3-5).
- **No cache yet:** `NoCache: true`, `RemoteCount: 0`, `RemoteNames: []`; the panel says why (4.10).
- **Limits:** `MaxRemoteNames = 500` per profile and 2000 in one inventory (the profiles in name order take names until the total is reached; the rest get `RemoteNamesCut: true` and their count only), so an inventory stays well under the 1 MiB body cap.
- **Hash:** `computeInventoryHash` hashes a copy whose config times are cut to the hour (`LastOkAt`, `CachedAt`, `LastErrorAt`), on the child and on the hub alike, so a profile activated every minute uploads at most once an hour for its times; a changed key state, error code, names or count uploads at once. The stored inventory always carries the full times of its last upload.
- **Reference profiles:** the child sends the block like the variable names; the hub hides `remoteNames` (empty list) for a locked profile as it hides `varNames` (4.7).
- **Older hub:** a hub before G decodes inventory strictly and answers 400 for the unknown `config` key. The agent's fallback, in `uploadInventory` and in `once` for an inventory job, becomes two steps: on a 400 with a config block, send again without any config block and set `omitConfig` (until the agent restarts); on a 400 again with E's dotfiles detail, drop it as today (`omitDetail`). `withoutConfig(inv)` mirrors `withoutDetail`.

### 4.4 Grant: the `config` allowance

- `CapConfig = "config"` in `internal/remote/ops.go`, appended to `LocalCaps` (`{CapDotfiles, CapPackages, CapConfig}`); never in `ValidCaps`, so no invite, join or binding from the hub can carry it.
- **`envmgr agent allow config`:** E's command, with a disclosure for `config` (stderr, labels through `prompt.Printable`, Confirm default No, no `--yes`):
  - what the parent can then do: point a profile on this machine at a config server (an https URL, or http on this machine only), choose its app and env, replace a source it set, and remove any profile's source (local overrides stay);
  - what follows: when someone activates such a profile here, this machine sends the API key it has stored for exactly that server; a source set by the parent never uses `$ENVMGR_CONFIG_API_KEY`; nothing is fetched when the parent sets a source;
  - what it can never do: receive, send or store an API key, see a value from the config server (it sees variable names), or replace a source set on this machine;
  - how to undo it: `envmgr agent deny config`, or removal in the panel; sources already set stay until removed with `envmgr config detach <profile>` or the panel.
- **Both sides check:** `grantRefusal` gains `if job.IsConfig() && !HasCap(rec.Caps, CapConfig) { return ErrAgentNoConfig }` (new error, "config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)"); the child calls `Target.Allowance(CapConfig)` for both ops. Both ops need it: the owner put both behind a grant, and a detach of a source the parent did not set is a change the person allowed only with the grant (decision G3-2).
- **Role:** both ops `Mutates()`: a read-only binding refuses them on the hub (`ErrAgentReadOnly`, 403 `read_only`) and on the child (`CodeReadOnly`).
- **Privileged agents:** not refused. The ops write only the profile store, like `put`; nothing runs.
- **Older hub, newer child:** an F-only hub answers 400 to `POST /v1/agent/caps {"cap":"config"}`; `allow` says "the parent runs an older envmgr; update it first" and writes nothing (E's text).
- **Removal:** `removableCaps` gains `CapConfig`; the refusal text becomes "(only hosts, inventory, dotfiles, packages and config)". `envmgr agent deny config` and removal leave existing sources in place (they are profile content; removing them is a write the parent may no longer make).
- **Reconcile and mirror drop:** E's reconcile covers every `LocalCaps` entry already; the hub's mirror drop on a validated `not_granted` answer covers `config.*` jobs.

### 4.5 Activation rule for parent-set sources

The one rule that keeps a parent-chosen URL from receiving a key the person did not mean for it:

- **No key, no request** (unchanged): `Resolver.Remote` looks up the key first and fetches nothing without one.
- **Keys are found by the exact stored server string** (unchanged): `configsrc.Account(server, app, env)` and `Account(server, "", "")`. A URL that differs in any byte (scheme, host case, port, path, trailing part) finds nothing.
- **New: a source with `SourceFromParent` never uses `$ENVMGR_CONFIG_API_KEY`.** That variable is not keyed by server: it would be sent to whatever server the profile names. For such a source the resolver calls only the credential-store lookup (`configsrc.FindStoredKeyContext`, new: `FindKeyContext` without the environment step), and `Resolver.Key`/`KeyContext` (the wizard's and the tests' hooks) are not consulted; a new hook `Resolver.StoredKeyContext` serves tests. Without a stored key the error is: `profile "dev": its config-server source was set by your parent, and such a source never uses $ENVMGR_CONFIG_API_KEY; check that you trust <server>, then run "envmgr config login <app>/<env> --server <server>", or make the source your own with "envmgr profile add dev --from-config <app>/<env> --server <server> --force"`; the status records `no_key`.
- Redirects are never followed (unchanged), so a stored key only ever reaches the stored host.
- **`envmgr config login` notice:** after storing a key, when the only profiles using that server are parent-set, it prints on stderr "note: only profiles whose source your parent set use <server>; make sure you trust it" (no question; the person typed the key on purpose).

### 4.6 Local commands

- `envmgr config check <profile>`: for a profile with a source, one key lookup (bounded by `$ENVMGR_CONFIG_TIMEOUT`) and one fetch through `profileops.VerifySource` (the same as `profile add`'s verify, so it primes the cache); prints the key state, the number of remote variables and the merged count; records the status. Exit 0 on success, 1 otherwise; nothing on stdout but the summary. It is the person's way to fill the panel's view without activating.
- `envmgr config detach <profile>`: `profileops.ClearSource`; prints "removed the config-server source of <profile>; its local variables stay" or "<profile> has no config-server source"; exit 0 both ways, 1 for a missing profile.
- `envmgr profile show <name>` prints `source: config-server <app>/<env> on <server> (set by your parent)` for a parent-set source (the parent label from the binding, through `prompt.Printable`; "set by a parent" when there is no binding any more), and the key state from the status file.

### 4.7 Operations

**New `JobArgs` field** (the only one G adds):
```go
// Config is the target of config.attach: a config-server URL in normalized form
// (configsrc.NormalizeServer), an app and an env. It is the only place a URL
// travels to a child; every other op refuses it, and nothing is fetched when it
// arrives (the child contacts that server only when a person activates the
// profile and only with a key stored for exactly that server).
Config *ConfigTarget `json:"config,omitempty"`

type ConfigTarget struct {
    Server string `json:"server"`
    App    string `json:"app"`
    Env    string `json:"env"`
}
```
- `argNames` names it `config`. The E and F guard tests (`TestJobArgsHasNoPathField`, `TestJobArgsHasNoPackagesCommandField`) scan top-level field names and stay unchanged and green: they guard that no dotfiles or packages op takes a path, URL or command, and E's and F's allow-list tests make every dotfiles and packages op refuse `config` automatically (they set each field in turn). G adds `TestOnlyConfigAttachCarriesAServer`: every op but `config.attach` refuses a job with `config`, and `ConfigTarget` has exactly the fields `server`, `app`, `env` (no key, token, header or credential field, by reflection).
- **Ops:** `OpConfigAttach = "config.attach"` (maps to `envmgr profile add <profile> --from-config <app>/<env> --server <url> --force --no-verify`, limited by 4.4 and below), `OpConfigDetach = "config.detach"` (maps to `envmgr config detach <profile>`). `IsConfig()` is the `config.` prefix. `Mutates()` true for both.
- **`Job.Validate`:**
  - `config.attach`: `onlyArgs("profile", "config")`; a valid profile name; `config` present; `Server` at most 256 bytes, every byte printable ASCII `0x21`-`0x7e` (no space, no control, no non-ASCII: an IDN host travels as punycode), `configsrc.NormalizeServer(Server) == Server` (https, or http for `localhost`, `*.localhost`, `127.0.0.1`, `::1`; no user info, query or fragment; no trailing slash), `configsrc.ValidSegment(App)` and `ValidSegment(Env)` (`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`, so no `/`, no leading `.`); exactly `profile.Source{Type: SourceConfigServer, ...}.Validate()`.
  - `config.detach`: `onlyArgs("profile")`; a valid profile name.
  - Every other op refuses `config` (the onlyArgs ops by their lists; `put`, `set`, `unset`, `get`, `delete`, `list`, `reveal`, `inventory` and the hosts ops by a new check `if a.Config != nil` with "<op> takes no config").
- **Child, `config.attach`** (new `internal/remote/config_exec.go`, called from `ExecuteJobContext` for `IsConfig()`), in order:
  1. `Validate` (above; the child trusts nothing the hub checked).
  2. `Target.Allowance(CapConfig)` (re-reads `agent/parent.json`, same credential, `config` in `Allowed`), else `CodeNotGranted`.
  3. Role `rw`, else `CodeReadOnly`.
  4. Under the store lock, the secret guard (a profile with references, or one that exists but cannot be read: `CodeSecretProfile`).
  5. Missing profile: create it with no variables, the source, `SourceFromParent: true`, `RemoteWritten: true`.
  6. Existing profile with no source, or with a parent-set source: set the source, `SourceFromParent: true`, `RemoteWritten: true`; `changed` is false when the parent-set source was already the same.
  7. Existing profile with a source the person set (`SourceFromParent` false): equal to the requested one, answer OK with `changed: false` and leave the mark; different, refuse `CodeSourceLocal` ("this profile's config-server source was set on this machine; the parent cannot replace it").
  8. Answer `Result{OK: true, Config: &ConfigResult{Changed: ..., KeyState: ...}}`; `KeyState` from the status files as in 4.3 (no credential-store read). Nothing is fetched. The local log line: `parent op=config.attach profile=<name> ok=<bool> changed=<bool> code=<code>` (no URL, app or env in the agent log: the profile file holds them).
- **Child, `config.detach`:** steps 1-4 as above, then: a missing profile answers not found (`NotFound: true`); a profile without source answers OK `changed: false`; otherwise `Source` and the mark are removed, `RemoteWritten: true` set, local `vars`, secrets (none, by the guard) and hosts kept; OK `changed: true`. A detach removes a source the person set too: a parent with the grant may delete the whole profile anyway, so a detach gives it no new power (decision G3-3).
- **New `Result` field:** `Config *ConfigResult \`json:"config,omitempty"\`` with `ConfigResult{Changed bool \`json:"changed"\`; KeyState string \`json:"keyState,omitempty"\`}`. The hub validates it (`KeyState` in the closed list) and drops it from the answer to any other job.
- **New code:** `CodeSourceLocal = "source_local"`.
- **Hub:** `grantRefusal` (4.4); `changesChild` is true for both (they are `Mutates()` with no dry run), so `markDirtyAfter` refreshes the inventory after an answer; `emitResultLocked` fires `operation.failed` for a refusal (generic path, the hub's fixed text for the code) and `profile.changed` with `op` only when `res.OK && res.Config != nil && res.Config.Changed` (4.9). Relay timing: the ordinary relay timer (the ops are as quick as `put`). The loopback admin relay refuses `config.*` with 400 "config-server sources are only available from the panel" (decision G3-8).

### 4.8 Hub validation of the inventory block

New `remote.sanitizeInventoryConfig(inv *InventoryResult, now time.Time)` runs on every stored inventory (`uploadInventory` and a relayed `inventory` answer) before the hash and the save. For each profile with a block it clears `Invalid`, then checks: `Type == "config-server"`; `Server` by the rules of 4.7; `App`, `Env` by `ValidSegment`; `SetBy`, `KeyState`, `KeyScope` (empty unless `stored`), `LastError` (empty or in `configsrc.ErrorCodes`) in their lists; times not before 2000-01-01 and not more than 24 hours after `now`; `RemoteNames` sorted, unique, each `profile.ValidVar`, not `ENVMGR_`, at most 128 bytes, at most 500, `RemoteCount >= len(RemoteNames)` and at most 100000, `RemoteNamesCut` only when `RemoteCount > len(RemoteNames)`; the inventory's total of names at most 2000. A block that fails any check is replaced by `{"invalid": true}` with nothing else, and the hub logs `agent=<name> inventory: invalid config block for profile <name>` (no child text). The upload is never refused for a bad block: a 400 would make a G agent drop the block as if the hub were older (4.3).

### 4.9 Events and audit

- **Webhook:** no new event. `profile.changed` gains the `op` field for these two ops only: `{"event":"profile.changed","machine":"laptop","profile":"dev","op":"config.attach"}` (or `config.detach`), emitted when the child changed the profile. `op` is an allowed payload key already; `put`, `delete`, `set` and `unset` payloads stay byte-identical (golden files). No server, app, env or name in a payload (decision G3-7). A refusal fires `operation.failed {machine, op, profile, error}` with the hub's fixed text.
- **Audit:** ops `profiles.source-attach` and `profiles.source-detach`; `who` = `requestActor(r)` (the username or `token:<name>`); machine; profile; `target`: `server=<url> app=<app> env=<env>` for attach (bounded to 256 bytes like every field; the URL is a name of a place, not a value, and the audit log is where the admin later finds out where a machine was pointed), empty for detach; result `ok` or `error` with `relayAuditMessage` or the fixed text. A failed TOTP re-check on attach is audited as `error`. The panel's audit op list gains both (`TestPanelAuditOpsMatchTheHub`).

### 4.10 API

| Method and path | Scope | Idem | Who and TOTP |
|---|---|---|---|
| `PUT /api/v1/machines/{machine}/profiles/{profile}/source` | `scopeNever` | `cache` | session only, TOTP |
| `DELETE /api/v1/machines/{machine}/profiles/{profile}/source` | `profiles:write` | `cache` | session or token; no TOTP |

Registered by one `registerConfigRest(routes, h)` call in `NewHandler` through the `routeRegistrar`, with entries in `apiRouteRules`; new file `internal/web/api_source.go`.

- **Attach body:** `{"server": "https://config.example.com", "app": "billing-service", "env": "dev", "totpCode": "123456"}` (strict, unknown keys 400). The hub trims spaces from `server`, then `configsrc.NormalizeServer` (a trailing slash is removed, the scheme checked) and checks the 4.7 rules on the result; the normalized URL is what travels and what the answer shows.
- **Attach order** (hub refusals before the TOTP code is spent, the C10 rule):
  1. `hdlSessionOnly` (a token: 403 "not available to API tokens", also refused earlier by `scopeNever`), `hdlValidMachine`, profile name (400 "invalid profile name").
  2. Body: missing `server`, `app` or `env`: 400 "server, app and env are required"; server rules: 400 "server must be an https URL without user info, query or fragment (http only for localhost)"; over 256 bytes or not printable ASCII: 400 "server must be at most 256 printable ASCII characters"; app or env: 400 "app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit".
  3. Machine known (404 "machine not found"), mirror grant (403 `not_granted` with the `ErrAgentNoConfig` text), role (403 `read_only`), online (409 `offline`).
  4. From the stored inventory, when it lists the profile: references (409 `secret_profile`, the existing text); a source with `setBy: "local"` that differs from the requested one (409 `source_local`, "this profile's config-server source was set on the machine; the parent cannot replace it"). The child checks both again.
  5. `hdlTOTPGate(w, r, code, "totpCode")` (400 "totpCode is required", 401 `invalid TOTP code`, 429 while locked).
  6. Relay `config.attach`; answer 200 `{"changed": true, "keyState": "unknown", "source": {"type": "config-server", "server": "...", "app": "...", "env": "...", "setBy": "parent"}}`.
- **Detach:** `{}` or no body; `hdlValidMachine`, profile name, machine, grant, role, online, references (409 `secret_profile`), then relay; 200 `{"changed": true|false}`; 404 "profile not found" when the child answers not found.
- **Errors** (`{"error": "<fixed text>", "code": "<code>"}` through `writeJSONErrorCode`): 400 as above; 401 session or TOTP; 403 CSRF, token scope, "not available to API tokens", `not_granted`, `read_only`; 404 machine or profile; 409 `offline`, `secret_profile`, `source_local`, `unknown_operation` (an older child: "update envmgr on this machine"); 413 over 1 MiB; 429 TOTP lockout; 502 `invalid_answer` (a `Config` result that fails validation); 504 `timeout` ("the machine did not answer in time; the change may have been applied there", the C10 text). `hdlRelayErr` maps `ErrAgentNoConfig` to 403 `not_granted`; `relayAuditMessage` gains "config-server sources were not granted".
- **Profile reads:** `profileSummary` (`GET /api/v1/profiles`) and `profileInstance` (`GET /api/v1/profiles/{name}`) gain `config` (the validated `InventoryConfig`, omitted when the profile has no source). For a locked profile `remoteNames` is `[]` (the count stays), like `varNames`. `GET /api/v1/machines/{name}/inventory` returns the stored inventory with the hub's blocks unchanged.
- **Reveal:** `POST /api/v1/profiles/{name}/reveal` refuses, before the TOTP step, a variable that the stored inventory lists in `config.remoteNames` and not in `varNames`: 400 `{"error": "this variable comes from the config server; its value stays on the machine", "code": "remote_variable"}`, audited as `error`. A name in both is a local override and is revealed as today (its local value). The child is unchanged and is the real guard: `executeReveal` reads `p.Vars` only (local overrides), so a remote-only name answers not found and no remote value can come back. Confirmed rules of phases B and C, kept by G: `get` answers the stored profile (local part and source, never remote values), reveal reads local values only, the inventory sends names only, and nothing on the child fetches for the parent.
- **Tokens:** a `profiles:write` token can detach (it can delete the profile anyway); no token can attach (TOTP-gated, `scopeNever`: the D rule that tokens never reach a TOTP-gated action); a `read` token sees the `config` blocks.
- **Not served:** no `envmgr parent config` CLI; the loopback admin relay refuses `config.*`; templates and fan-out never carry a source (`put` keeps the child's, D21).

### 4.11 Panel UI

New files: `panel/src/api/phaseG.ts` (types, `attachSource`, `detachSource`, `MIN_CONFIG_VERSION`), `hooks/useConfigSource.ts`, `contentConfig.ts` (every text below), `components/config/SourceBadge.tsx`, `SourceCard.tsx`, `RemoteNamesTable.tsx`, `AttachSourceDialog.tsx`, `DetachSourceDialog.tsx`. Changed: `pages/Profiles.tsx`, `pages/ProfileDetail.tsx`, `pages/MachineDetail.tsx` (Profiles tab badge, Grants tab `config`), `contentPhaseC.ts` (audit ops only), `api/types.ts` (C0).

- **Badge** (profile list rows, machine Profiles tab, detail header per instance): an outlined pill chip `config-server` in primary colour, then `app/env` in `text.secondary`; tooltip and `aria-label` "config-server source: <app>/<env> on <server>". A parent-set source adds a small outlined chip "set by parent".
- **Source card** (each instance on the profile detail), above the variables:
  - rows: Server (monospace, wraps, not a link), App / Env, Set by ("this machine" or "the parent"), API key (the key-state text), Last fetch (`lastOkAt` "as reported by the machine", or "never"), Cached copy (`cachedAt` or "none"), Last error (the fixed text for `lastError` with `lastErrorAt`, only when set);
  - key-state texts: `stored` "API key stored on the machine" (+ " (server-wide key)" for scope `server`); `env` "uses $ENVMGR_CONFIG_API_KEY on the machine"; `missing` "no API key on the machine: run `envmgr config login <app>/<env> --server <server>` there" (with a parent-set source: "... there, after checking that you trust this server"); `unknown` "not checked on the machine yet: run `envmgr config check <profile>` there";
  - error-code texts, one per `configsrc.ErrorCodes` entry (for example `unauthorized` "the config server refused the API key", `not_found` "the app or env does not exist on the config server", `unreachable` "the config server could not be reached", `server_error` "the config server failed (HTTP 5xx); the machine used its cached copy if it had one");
  - `invalid` block: "the machine sent a config-server summary the parent could not accept" and nothing else;
  - buttons (when the machine holds `config`, is `rw` and online): Attach / Change source (opens the dialog prefilled), Detach (danger, outlined).
- **Variables, split in two tables** in each instance:
  - "Local overrides" (`varNames`): exactly today's rows, masked, Reveal and Set/Unset as today.
  - "From the config server" (`remoteNames`): one row per name, no value cell content but "stays on the machine", no Reveal and no Set button; a name also in `varNames` shows "overridden locally" (the local row is the one that applies). Footer: "<remoteCount> names" and, when `remoteNamesCut`, "only the first 500 are listed". With `noCache`: "No names from the config server yet: the machine has not fetched this source. It fetches when the profile is activated there, or with `envmgr config check <profile>`." A locked profile shows neither table (as today).
- **Attach dialog:** fields Server (placeholder `https://config.example.com`, `spellCheck={false}`, `autoCapitalize="none"`), App, Env (client-side checks with the same rules and the same fixed texts; the server decides), TOTP code (6 digits). A sentence above the button: "Nothing is fetched now. When someone activates this profile on the machine, it sends the API key it stores for exactly this server." Submit "Attach". A 401 keeps the dialog and the session, 429 shows the lockout, every 409 code shows its fixed text.
- **Detach dialog:** "Remove the config-server source of <profile> on <machine>? Its local overrides stay." Danger button "Detach".
- **Banners on the source card, first match wins:** offline; not allowed ("On that machine, run `envmgr agent allow config`"); update (machine version below `MIN_CONFIG_VERSION` by `compareVersions`, or an `unknown_operation` answer: "update envmgr on this machine"); read-only binding; references (locked).
- **`MIN_CONFIG_VERSION`:** `'1.0.0-beta.8'` (provisional, the tag after F's provisional `1.0.0-beta.7`); the release that ships G corrects it (`.claude/instructions/cut-a-release.md` gains the step, as E's and F's did).
- Attach is offered also for a profile without a source (the card then shows only "No config-server source" and the Attach button), and the machine's Profiles tab has "Attach a config-server source" for a new profile name (the attach creates it).

### 4.12 Compatibility

- **Older child** (no `config.*` ops): "unknown operation", normalized by `cleanChildResult` to `CodeUnknownOperation`; the API answers 409 with the update text; nothing changed there.
- **Older child inventory:** no `config` block; the panel shows the profile without a badge (it cannot know the source). Profiles with a source on an older child look like plain profiles until the child updates.
- **Older hub, newer child:** the hub never sends `config.*`; inventory fallback in 4.3; `allow config` refused with the update text.
- **Wire:** `JobArgs.Config` and `Result.Config` are `omitempty`; an older lenient child ignores `config` and refuses the op as unknown.
- **Profile files:** `sourceFromParent` is new and `omitempty`; an older envmgr ignores it, and then (known limit) would use `$ENVMGR_CONFIG_API_KEY` for a parent-set source after a downgrade.
- **Status files** are new; an older envmgr ignores them; a `version` above 1 is ignored by the reader (the block then reports `unknown`).

## 5. Security analysis

### 5.1 Threats and the rule that answers each

| # | Threat | Answer |
|---|---|---|
| 1 | A hostile or stolen hub attaches `https://evil.example` to a profile, hoping the child sends its API key there. | No key, no request; keys are found by the exact server string, and the person never stored one for `https://evil.example`. The only key not keyed by server, `$ENVMGR_CONFIG_API_KEY`, is never used for a parent-set source (4.5). So activation fails with "no API key ... check that you trust ..." and nothing leaves the machine. Residual: the person reads the hint and runs `config login` for that server with a real key. The hint, `profile show` and `config login`'s notice all say that a parent set it and ask the person to check the server. |
| 2 | The hub repoints an existing profile at another server. | Refused on hub and child when the person set the source (`source_local`). A parent-set source can be repointed, but again only to servers with a stored key (threat 1). |
| 3 | The hub points a profile at another app/env on a server for which a server-wide key exists. | The key goes only to its own server, which checks the key's scope per app x env (config-server contract). If the key covers that app/env, the person's activation then gets that app's variables: the same power a `rw` parent already has by writing literal values with `put`/`set` (the C10 note on parent-written variables such as `PROMPT_COMMAND`), and local overrides still win. The parent learns the names of that app/env's variables after the next activation (inventory). It never learns a value. Recorded as a limit; the panel's key-scope "server-wide key" text and the audit target make it visible. |
| 4 | SSRF: the child fetches an internal URL (`http://127.0.0.1:...`, `https://10.0.0.5`) at activation. | Same as 1: a fetch needs a key stored for exactly that URL, which only the person can store; the answer goes into the person's shell, never to the hub (names only, from the cache, after a successful fetch with the person's key). Nothing is fetched at attach or inventory time (4.3, 4.7). The http-only-for-loopback rule is the CLI's. |
| 5 | DNS rebinding of the configured host. | The hub cannot change the DNS of a name the person stored a key for, and for a name the hub controls there is no key (1). https verifies the certificate against the host name, so a rebind to another address fails TLS; plain http is allowed only for loopback names, as in the CLI (a `*.localhost` name that a system resolver sends to DNS is a pre-G CLI limit, unchanged, and needs a key the person stored for it). Redirects are never followed. |
| 6 | Very long or hostile fields (URL, app, env, names, codes). | Server: at most 256 printable ASCII bytes, in normalized form, on hub and child; app/env: 128 by the segment rule; names: 128 bytes, 500 per profile, 2000 per inventory; codes and enums from closed lists; every hub check repeated on the child; an inventory block that fails is replaced by `invalid` (4.8); body caps unchanged (1 MiB API, inventory upload cap). No child text reaches the API, audit, webhooks or the hub log. |
| 7 | A value leaks through reveal, get, inventory or a log. | Reveal reads local values only (child) and the hub refuses remote-only names before TOTP; `get` carries the stored profile only; the inventory carries names, codes and times; the status file has no value; the agent log has no URL or name; tests plant marker values in the cache and the fake server and search every output (section 9). |
| 8 | The parent receives, sends or plants an API key. | No field anywhere carries one (`ConfigTarget` is exactly server/app/env, checked by reflection); `config login` is local only and reads the key from the person; the agent never reads the credential store. |
| 9 | A stolen panel session attaches a source. | TOTP re-check on attach (session only); the audit line names the server; `profile.changed` fires. A stolen token can only detach (narrowing, like delete). |
| 10 | Username enumeration or a lockout oracle (G1). | Same 401 text and counting for every wrong part, password hash always computed, constant-length comparison, one account lock whatever the typed name (2.4). |
| 11 | Typed usernames (or passwords typed into the username field) reaching logs, audit or webhooks. | Never recorded; a wrong username is `(unknown)` (2.5). |
| 12 | The panel loading third-party code or fonts. | The Google Fonts links go (3.1); the embedded panel loads only from the hub. |

### 5.2 What stays as it is (master plan)

- The child dials the hub and opens no port; pairing unchanged.
- Secret references never reach the parent; a profile with references refuses attach and detach (secret guard) and shows locked.
- No remote command execution. G3 is the first operation that carries a URL; the master plan's rule "no arbitrary paths or URLs in any operation" is kept in its intent because the URL is inert: it is stored as profile content and contacted only by the person's own activation with the person's own key for exactly that URL (decision G3-1). The master plan's line gains this exception explicitly (section 14).
- The child enforces every rule again; the hub is not trusted.

## 6. Storage

- **Hub:** `admin-creds.json` gains `username`; `inventory.json` holds the config blocks (validated); no new hub file.
- **Child:** profile files gain `sourceFromParent`; new status files beside the cache (`<home>/cache/config/<hash>.status.json`, 0600); the cache is unchanged.
- **Panel:** nothing stored in the browser beyond today (the username lives in memory with the CSRF token).

## 7. Errors and fixed texts (summary)

All new fixed texts live in one place per side: Go in `internal/remote/config_texts.go` (`ConfigErrorText(code)`) and `internal/web/api_source.go`; the panel copies them in `contentConfig.ts` and `contentPhaseG.ts`; a Go test and a panel test pin each list.

| Code | Status | Text |
|---|---|---|
| `not_granted` | 403 | config-server sources were not allowed on this machine (run `envmgr agent allow config` on it) |
| `read_only` | 403 | this machine is read-only for the parent |
| `source_local` | 409 | this profile's config-server source was set on the machine; the parent cannot replace it |
| `secret_profile` | 409 | (existing text) |
| `unknown_operation` | 409 | this machine runs an older envmgr; update envmgr on this machine |
| `remote_variable` | 400 | this variable comes from the config server; its value stays on the machine |
| (body) | 400 | server, app and env are required / server must be an https URL without user info, query or fragment (http only for localhost) / server must be at most 256 printable ASCII characters / app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit |
| login | 401 | invalid credentials (unchanged; every wrong part) |

## 8. Machine safety (every test and every work package)

- Never run a package manager, sudo, gopass, gpg or the built `envmgr` binary outside a test's own process; no downloads (no font files, no npm install beyond the existing lockfile).
- `t.TempDir()` as `ENVMGR_HOME`, `HOME`, `USERPROFILE`, and the XDG and `APPDATA`/`LOCALAPPDATA` folders; `ENVMGR_CONFIG_API_KEY` unset with `t.Setenv` in every resolve test that does not set it on purpose.
- The OS credential store is never touched: `configsrc`'s `keyringGet` is replaced in tests (as today), and the new `FindStoredKeyContext` goes through the same seam; a test that would reach the real `keyring.Get` fails.
- Config servers are `httptest` servers on `127.0.0.1:0` (http loopback is allowed by the URL rule); no other network.
- Panel tests run in jsdom; the theme test reads `../site/src/theme.ts` as a file and starts nothing.

## 9. Test groups

1. **G1 login.**
   - Wrong username, empty username, missing `username` key, wrong password, wrong TOTP, replayed TOTP, wrong recovery code: each 401 `{"error":"invalid credentials"}` byte-identical, each one `FailIP` and one `FailAccount(admin.AccountKey)` (a recording limiter), the 10th any-mix failure locks the account for every username.
   - The argon2id verify runs for a wrong username (a counting hook in a test seam).
   - Right username + password + TOTP: 200 with `username`; the session's `User`; audit `who` is the username for a write; `token:<name>` for a token.
   - Recovery login with the username works and consumes one code; with a wrong username it consumes none.
   - `admin.login_failed` payload: `user` = the stored username for a wrong password or code, `(unknown)` for a wrong or missing username (the typed text appears nowhere: payload, delivery log, hub log, audit); lock refusals name the stored username; golden payload for the `admin` case unchanged.
   - One TOTP step per account: a code accepted by one login is refused for a second login and for a re-check in another session.
   - Migration: a creds file without `username` logs in as `admin`; an invalid stored username refuses with the fixed text; `ConsumeRecoveryCode` writes `username: "admin"` back; a pre-G decoder (a struct without the field) still reads the written file.
   - `admin init`: `--username` valid and invalid; the question with default, invalid answers retried 3 times; no terminal and no flag gives `admin`; the QR label `envmgr:<username>@<host>`.
   - Packages: a session's request still sends `requestedBy: "admin"` while its audit entry names the username.
2. **G2 panel layout (vitest).**
   - The wordmark renders `envmgr` and `.admin` with the primary colour on the span, is a link named "envmgr.admin" to `/machines`.
   - On `/machines/x`, `/profiles/y`, `/audit`, `/templates`, `/tokens`, `/webhooks`: exactly one nav link has `aria-current="page"`, it is the contained one, the other five are outlined; the nav landmark is named "Main".
   - The login form: Username, Password, TOTP Code fields with their `autocomplete` values; the recovery switch swaps the third field and clears it; submit disabled rules; the body sent carries `username`; 401 shows "Invalid credentials", 429 the locked text.
   - `theme.test.ts`: each copied dark token appears in `../site/src/theme.ts`; `panel/index.html` contains no `http:` or `https:` URL.
   - The whole existing suite passes unchanged (accessibility names and fixed texts kept).
3. **G3 grant.**
   - `CapConfig` in `LocalCaps`, not in `ValidCaps`; `CreateInvite(..., "config")` fails; `Join`/`LoadBinding` refuse it in invite caps.
   - Hub without the mirror cap: attach and detach 403 `not_granted`, the fake child receives no job, no TOTP step spent.
   - Child without the allowance answers `not_granted` although the hub's `agents.json` holds the cap (hostile hub); a credential mismatch is refused.
   - `Allowance(CapConfig)` independent of dotfiles and packages.
   - Disclosure text printed, labels escaped; `deny config` leaves sources in place; panel removal needs TOTP and names five caps.
4. **G3 operations, hostile hub.**
   - `Job.Validate` for attach: every rejected server form (http to a non-loopback host, user info, query, fragment, trailing slash, uppercase scheme variant not normalized, space, control byte, non-ASCII, 257 bytes), app/env (empty, leading `.`, `/`, 129 characters), missing `config`; every other op refuses `config`; `TestOnlyConfigAttachCarriesAServer`.
   - A raw job built by a test (bypassing the hub) with each bad field is refused by the child.
   - Attach creates a missing profile marked `SourceFromParent` and `RemoteWritten`; over no source; over a parent-set source (changed, and unchanged when equal); over a person-set different source `source_local` with the profile byte-identical; over a person-set equal source OK unchanged; a profile with references `secret_profile`; read-only `read_only`.
   - Detach keeps vars and hosts, clears the mark; no source answers unchanged; missing profile not found.
   - No fetch and no credential-store read during attach, detach and inventory: the fake server counts zero requests, the keyring seam fails the test if called.
   - `put` keeps `SourceFromParent`; `get` never carries it.
5. **G3 activation and keys.**
   - Parent-set source with `$ENVMGR_CONFIG_API_KEY` set and no stored key: activation fails with the 4.5 text, the fake server counts zero requests, status `no_key`.
   - Parent-set source with a stored app/env key: fetched, cache and status written; with a server-wide key: fetched.
   - A stored key for `https://a.test` is not found for `https://a.test:443`, `https://A.test`, `https://a.test/x` (exact string).
   - Person-set source keeps today's order (env var first).
   - `profile add --force` locally clears the mark; then the env var is used again.
   - Status mapping for every code (401, 403, 404, 400, 302, 500 with and without cache, refused connection, deadline, oversized body, no key, key store error); a cache fallback keeps `lastOkAt` and records `server_error`; an interrupted command records nothing.
   - `config login` notice when only parent-set sources use the server; `config check` and `config detach` outputs and exit codes; `profile show` lines.
   - Source scan: `internal/remote` (non-test files) names no `FindKey`, `FindStoredKey`, `keyring`, `.Fetch(` or `configsrc.Client`.
6. **G3 inventory and no values.**
   - The block from files: key state from the newer of app/env and server-wide status, `unknown` without status, `noCache` without cache, names sorted and filtered, 500 and 2000 caps with `remoteNamesCut`.
   - Marker values (`VALUE-CANARY-...`) in the cache, the fake server's answer and a local override: absent from the inventory JSON, the hub's `inventory.json`, every API answer (profiles, machine inventory, attach, detach), audit, webhook payloads and the hub and agent logs; reveal of a remote-only name 400 `remote_variable` before the TOTP step (the step is still unused after), and the child answers not found for it.
   - Hash: times within one hour do not change the hash; a new error code, key state or name does.
   - Hub sanitizer: each invalid field gives `{"invalid": true}` and a 204 upload (never 400); valid blocks pass byte-identical.
   - Older-hub fallback: a hub stub that refuses `config` with 400 makes the agent send without it and keep it off; a stub that also refuses the dotfiles detail makes it drop both (two retries at most).
   - Locked profiles: `remoteNames` empty in both profile routes, count kept.
7. **G3 API, events, audit.**
   - Coverage recorder: the two routes, `PUT` `scopeNever` `cache`, `DELETE` `profiles:write` `cache`.
   - Attach order: each refusal of steps 1-4 leaves the TOTP step unused and is audited (`error`) where the C10 rule says so; TOTP missing 400, wrong 401 with the session kept, replayed 401, lockout 429; CSRF 403; token 403 "not available to API tokens".
   - Detach with a `profiles:write` token 200; with `read`, `hosts:write`, `dotfiles:write`, `packages:request` and `webhooks:admin` tokens 403.
   - Every child code maps to its status and fixed text (never the child's text); `ErrAgentNoConfig` through `hdlRelayErr` 403; an older child 409 `unknown_operation`; 504 `timeout` audited as possibly applied.
   - `Idempotency-Key`: a replayed attach returns the stored answer with no second relay and no second TOTP check.
   - Events: `profile.changed` with `op` only when changed; none for an unchanged answer; `operation.failed` for a refusal; payloads of `put`/`delete`/`set`/`unset` byte-identical to golden files.
   - Audit: ops, `who`, `target` bounded at 256 bytes with server/app/env for attach.
   - Loopback admin relay refuses `config.*`.
8. **G3 panel (vitest).**
   - Badge and "set by parent" chip; source card rows and every key-state and error-code text; `invalid` block text.
   - Two variable tables; "overridden locally"; no Reveal or Set on remote rows; `noCache` text; cut footer; locked profile shows neither.
   - Attach dialog: client checks with the fixed texts, the no-fetch sentence, TOTP field, 401 stays, 429, each 409 code; detach dialog.
   - Banners in order: offline, not allowed with the command, update below `MIN_CONFIG_VERSION` or on `unknown_operation`, read-only, locked.
   - The audit page lists both new ops; the grant removal list includes `config`.

## 10. Work split

**Contracts first (commit C0, by the integrator, before any work package starts):**
- `internal/admin`: `DefaultUsername`, `AccountKey`, `ValidateUsername` (complete: it is the rule), `AdminCreds.Username`, `Session.User`, `CreateFor`, `CreateWithTOTPStepFor` (complete, with the old methods as wrappers), the signature `InitCreds(dir, username, password)` with its one caller adapted to pass `DefaultUsername`, `GenerateQRURI(label, secret)` with its caller passing today's label.
- `internal/profile/store.go`: `SourceFromParent` and its `Validate` rule.
- `internal/configsrc/status.go`: the `Status` type, the key-state constants, `ErrorCodes`, signatures of `ErrorCode`, `RecordStatus`, `ReadStatus`, `ReadServerStatus`, `FindStoredKeyContext` (bodies `panic("C0")` are not allowed: stubs return zero values and `ErrNoKey`).
- `internal/remote/ops.go`: `CapConfig` in `LocalCaps`; `OpConfigAttach`, `OpConfigDetach`; `ConfigTarget`; `JobArgs.Config` and `argNames`; the complete `Validate` rules of 4.7 (they are the contract); `Result.Config`, `ConfigResult`; `CodeSourceLocal`; `IsConfig`; `Mutates`; `putProfile` keeping the mark and `executeGet` clearing it; the `ExecuteJobContext` branch to `executeConfig` (stub answering "unknown operation").
- `internal/remote/inventory.go`: `InventoryConfig`, `InventoryProfile.Config`, `MaxRemoteNames`, the hash rule of 4.3 (times cut to the hour).
- `internal/remote/hub.go`: `ErrAgentNoConfig`, the `grantRefusal` line, the loopback refusal of `config.*`.
- `internal/remote/hub_events.go`: the `profile.changed` case with `op` for changed config answers.
- `internal/web/handler.go`: the two `apiRouteRules` entries and one `registerConfigRest(routes, h)` call; `internal/web/api_source.go`: stub handlers answering 501 through the `routeRegistrar`; `internal/web/audit.go`: the `relayAuditMessage` line for `ErrAgentNoConfig`; `internal/web/api_writes.go`: the `hdlRelayErr` case.
- `panel/src/api/types.ts` (`LoginRequest.username`, `LoginResponse.username`, `InventoryConfig`, `ProfileSummary.config`, `ProfileInstance.config`) and `panel/src/api/phaseG.ts` (types, `MIN_CONFIG_VERSION = '1.0.0-beta.8'`).

**Exclusive ownership after C0:**

| WP | Owns (only this WP edits) | Depends on |
|---|---|---|
| Integrator | C0; the C0 files above for their C0 parts only; `CHANGELOG.md`; merge order; the final run; the GS9 reviews | none for C0; all for the final run |
| `wp-auth` (G1, Go) | `internal/admin/creds.go`, `totp.go` (label), `session.go`, `lockout.go` (comments only), their tests; `internal/web/api_login.go`, `actor.go`, `audit.go` (the `record` default and its test, not the C0 line), the login and actor tests; `commands/envmgr/parent/admin.go` and its test | C0 |
| `wp-layout` (G2, panel) | `panel/index.html`, `panel/src/theme.ts`, `theme.test.ts`, `components/layout/Shell.tsx`, `pages/Login.tsx`, `hooks/AuthContext.tsx` (username in memory), `contentPhaseG.ts`, their tests | C0 |
| `wp-cfglocal` (G3, child-local) | `internal/configsrc/status.go`, `errcode.go`, `keys.go` (`FindStoredKeyContext`), their tests; `internal/resolve/resolve.go` (the parent-set key rule, status recording) and tests; `internal/profileops/source.go` (`SetSource` clearing the mark, `ClearSource`) and tests; `commands/envmgr/config/*` (`check`, `detach`, the login and logout status, the notice); `commands/envmgr/profile/show/*` (the source line) | C0 |
| `wp-child` (G3, agent) | `internal/remote/config_exec.go`, `config_texts.go`, `inventory_config.go`, `inventory.go` (calling the block, not the C0 types), `agent.go` (`omitConfig`, `withoutConfig`, the two-step fallback, the log line), their tests; `commands/envmgr/agent/allow.go` (the `config` disclosure only) | C0; `wp-cfglocal` for the status reader bodies |
| `wp-hub` (G3, hub and API) | `internal/remote/hub_inventory_config.go` (`sanitizeInventoryConfig` and its two call sites in `hub.go`'s upload and result paths, edited only there), its tests; `internal/web/api_source.go`, `api_profiles.go` (config block, locked names, reveal refusal), `api_grants.go` (`removableCaps`, text), their tests; `commands/envmgr/parent/inventory.go` and `display.go` (a config line per profile in the human output) | C0; `wp-child` for end-to-end tests |
| `wp-panel` (G3, panel) | `panel/src/api/phaseG.ts` (calls), `hooks/useConfigSource.ts`, `contentConfig.ts`, `components/config/*`, `pages/Profiles.tsx`, `pages/ProfileDetail.tsx`, `pages/MachineDetail.tsx`, `contentPhaseC.ts` (audit op list only), their tests | C0; `wp-layout` merged first (shared look) |
| `wp-docs` (GS8) | the files of section 13, `.claude/plans/admin-panel-progress.md` | all |

**Parallelism and merge:** `wp-auth`, `wp-layout`, `wp-cfglocal` start at C0 in parallel; `wp-child` starts at C0 and finishes after `wp-cfglocal`; `wp-hub` after `wp-child` for its end-to-end tests; `wp-panel` starts at C0 against fixtures and rebases on `wp-layout`. `wp-docs` drafts in parallel and closes last. Merge order: `wp-auth`, `wp-layout`, `wp-cfglocal`, `wp-child`, `wp-hub`, `wp-panel`, `wp-docs`, then the GS9 reviews (`/code-review`, `/security-review`), then GS10.

**Acceptance commands.** On Windows (Windows PowerShell 5.1), prefix each Go command with the gopass PATH strip of agent-prompt section 12 and `$env:GOTOOLCHAIN='local'; $env:GOFLAGS='-buildvcs=false'; $env:GOPROXY='off'`:
- `go vet ./...`
- `go test -buildvcs=false -count=1 ./internal/admin/ ./internal/web/ ./internal/webhooks/ ./internal/remote/ ./internal/configsrc/ ./internal/resolve/ ./internal/profile/ ./internal/profileops/ ./commands/envmgr/config/ ./commands/envmgr/profile/... ./commands/envmgr/parent/ ./commands/envmgr/agent/`
- `go test -buildvcs=false ./...`
- Panel: `Set-Location panel; npm run typecheck; if ($?) { npm run lint }; if ($?) { npm test }; if ($?) { npm run build }` (no install step beyond the lockfile; `panel/dist/` never committed; `internal/web/dist` keeps its placeholder).
- Race runs in WSL (archlinux, the Windows module cache, no downloads): `go test -race -count=1 ./internal/admin/ ./internal/web/ ./internal/remote/ ./internal/configsrc/`.

## 11. Decisions taken for the owner to confirm

**G1**
- **G1-1. Username rule `^[a-z][a-z0-9._-]{0,31}$`.** Why: no `:` keeps it apart from `token:<name>` in audit lines; ASCII lower case avoids look-alike and case surprises; 32 is enough for a person's name. Rejected: free text (log and webhook hygiene), e-mail addresses (`@` in labels and logs).
- **G1-2. The username is compared exactly (no case folding, no trimming); the panel's field turns off auto-capitalisation.** Why: one comparison, nothing to normalise wrong. Rejected: folding case (then the rule would have to forbid nothing and still compare loosely).
- **G1-3. Every failure counts against the one account (`admin.AccountKey`), whatever username was typed; the TOTP step stays the account's.** Why: the owner's "counts the same way", and a lock that did not move for wrong usernames would tell an attacker when the username is right. Rejected: counting wrong usernames per IP only (an oracle through the account lock).
- **G1-4. `admin.login_failed` names the stored username only when the typed one matched; otherwise `(unknown)`; the typed text is never recorded.** Why: people type passwords into username fields, and a hostile client must not write chosen text into the admin's receivers; `(unknown)` breaks the username rule, so it cannot be mistaken for an account. Rejected: the typed name cleaned and bounded (still a password leak); omitting `user` (changes the payload shape for one case).
- **G1-5. A login without `username` is a counted failure, not a 400.** Why: the same treatment as a missing password today, and no compatibility need (the panel ships with the hub; tokens never log in). Rejected: defaulting a missing username to `admin` (would keep the old one-secret login for every default install).
- **G1-6. `requestedBy` of a package request stays `admin`; the audit names the username.** Why: F children accept only `admin` or `token:<name>`, and the username is the hub's account, not the machine's concern. Rejected: sending the username (breaks F children).
- **G1-7. `admin init` asks for the username only on a terminal; scripts get `admin` unless they pass `--username`.** Why: existing scripted inits keep working. Rejected: a required flag.

**G2**
- **G2-1. The panel copies the site's dark tokens; a panel test reads `site/src/theme.ts` and fails on drift.** Why: no shared package (separate builds, the panel is embedded in Go), yet one source of truth stays checked. Rejected: a shared workspace package; importing across folders.
- **G2-2. No Google Fonts request; JetBrains Mono only when installed locally, else the system monospace.** Why: an admin panel on a LAN must not tell a third party when and where it is used, must work offline, and can later get a strict CSP. Rejected: committing font files in G (needs a download now and a licence file; a later step can add them); `@fontsource` (a new npm package).
- **G2-3. Active nav pill = contained primary, inactive = outlined with the divider colour; Logout is a text button outside the nav; nav labels title case.** Why: the owner's description; Logout is an action, not a page. Rejected: arcade's text/outlined pair (the owner asked for outlined pills with the current one filled).
- **G2-4. Dark only, no scheme switch.** Why: no icon package in the panel and none may be added; the panel is a dark-first tool screen. Rejected: a text-only switch (a light scheme would need its own contrast review of every status colour).
- **G2-5. Content width 1100.** Why: six pills, the wordmark and the account area fit on one line at desktop widths, as on the site. Rejected: keeping 960 (wraps the nav).

**G3**
- **G3-1. The URL a parent sends is inert until the person acts: no fetch at attach or inventory, a fetch only on activation with a key stored for exactly that server, `$ENVMGR_CONFIG_API_KEY` never used for a parent-set source.** Why: this is what makes the first URL-carrying operation safe (section 5). Rejected: restricting attach to servers that already have a key (the owner wants attach to work before the key exists); allowing the environment key (it is not keyed by server).
- **G3-2. A new child-local allowance `config` guards attach and detach; the `rw` role is needed too.** Why: a URL from the network is a new kind of power, the master plan says a panel can never widen what a machine accepts, and existing `rw` children agreed to D21's "the parent can never set a source". Rejected: the existing profiles write role alone (would widen every existing binding silently).
- **G3-3. A parent cannot replace a source the person set (`source_local`), but can detach any source.** Why: the person's choice of server and key stays the person's; a detach gives no power beyond `delete`. Rejected: replacing any source; detaching only parent-set ones.
- **G3-4. Attach re-asks TOTP and is session only; detach needs no TOTP and takes `profiles:write`.** Why: attach introduces a URL (the conservative D/E/F pattern for actions that widen), detach only narrows. Rejected: tokens attaching (no token reaches a TOTP-gated action); TOTP on detach.
- **G3-5. The agent never reads the OS credential store and never fetches; key state and fetch results come from status files the person's own commands write.** Why: a background credential-store read can show an unlock dialog, and the owner asked for no network at inventory time. Consequence: right after an attach the key state is `unknown` ("not checked on the machine yet"), not `missing`, until the person runs `config check`, `config login` or activates (open question 1).
- **G3-6. Remote names come from the offline cache, under the inventory grant; values never.** Why: names are what the inventory already shares for local variables; the cache is the only local record of them. Rejected: names only while the `config` allowance is held (the panel would show a source without its names on machines that never allow attach).
- **G3-7. No new webhook event: `profile.changed` with `op: config.attach|config.detach`; no server, app or env in payloads.** Why: it is a profile change; existing payloads stay byte-identical. Rejected: a `profile.source_changed` event.
- **G3-8. No `envmgr parent config` CLI and no loopback relay for `config.*`.** Why: the TOTP gate on attach has no side door (F decision 27's reasoning). Rejected: CLI parity.
- **G3-9. The hub replaces an invalid inventory block by `{"invalid": true}` instead of refusing the upload.** Why: a 400 would make a G agent drop the block as if the hub were older. Rejected: refusing the upload.
- **G3-10. Two small local commands, `config check` and `config detach`, and the parent mark in `profile show`.** Why: the person must be able to fill the panel's view and undo a parent's attach without editing JSON. Rejected: leaving `profile add --force` and file edits as the only ways.
- **G3-11. The audit target of an attach names server, app and env.** Why: where a machine was pointed is what the admin will want to find later; the URL is not a value (no user info, query or fragment is allowed in it). Rejected: names-only target without the URL.

## 12. Open questions for the owner

1. **Key state right after an attach:** the note shows "not checked on the machine yet" (`unknown`) until the person runs `envmgr config check <profile>`, `config login` or activates the profile, because the agent never reads the credential store (G3-5). Accept that, or let the agent read the credential store once at attach (silent on Windows and macOS; on a Linux desktop a locked keyring may show an unlock dialog)? Recommendation: accept.
2. **Attach for automation:** attach is session plus TOTP only (G3-4). Should an API token be able to attach (for example under `profiles:write`, or a new `config:write` scope) without TOTP? Recommendation: no, as for hosts apply and dotfiles link.
3. **Fonts:** the panel stops loading JetBrains Mono from Google (G2-2) and uses it only when installed on the admin's machine. Should a later step commit the font files (OFL licence) into `panel/` so every browser shows it? Recommendation: yes, in a later small change, not in G.

## 13. Docs to update (GS8)

`.claude/docs/admin-panel.md` (login with username, layout, config-server profiles, routes, codes, audit ops, limits: the recovery-code timing, the server-wide-key repoint, the downgrade limit, names after activation), `.claude/docs/config-server.md` (parent-set sources, the key rule, status files, `config check`, `config detach`, the panel), `.claude/docs/remote.md` (the `config` allowance, the two ops, the inventory block, the threat model rows), `.claude/docs/profiles.md` (`sourceFromParent`), `.claude/instructions/connect-a-child.md` (`agent allow config`), `.claude/instructions/config-server.md` (the new commands), `.claude/instructions/admin-tokens-webhooks.md` (`profile.changed` with `op`, `admin.login_failed` user values, the two routes and their scopes), the admin init instruction (username), `.claude/instructions/cut-a-release.md` (`MIN_CONFIG_VERSION`), `.claude/docs/site.md` (the panel copies the site's dark tokens; the drift test), `README.md`, `CHANGELOG.md` (by the integrator), both indexes when files are added, the status line and phase G section of `.claude/plans/admin-panel.md`, and the "Current state" of `.claude/CLAUDE.md`.

## 14. Change to the master plan

The master plan's "What stays as it is" line "No remote command execution, no shell, no arbitrary paths or URLs in any operation" gains: "Phase G's `config.attach` is the one exception for URLs: the URL is stored as profile content and contacted only by an activation the person starts, with a key the person stored for exactly that URL (phase G note, section 5)." The phases table gains row G, and the decisions list gains the three owner decisions of 2026-12-09.
