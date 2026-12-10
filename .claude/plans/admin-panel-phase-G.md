# Admin Panel Phase G: Admin Username, Panel Layout, Config-Server Profiles

Status (2026-12-09): design note (GS1), written on branch `g/design` on top of `phase-f` (phases A to F built; F still under its final gate). Nothing is built. Revision round 1 (same day) answers two independent reviews: a parent-set source now uses only a key stored for exactly its server, app and env (never the server-wide key, never `$ENVMGR_CONFIG_API_KEY`), and only after the person's own `config login` for exactly that account (the exact-account gate, 4.5); `source_local` is described as the accident guard it is; the hub's config answer check, event branch and refusal mapper got owners and contracts; the recovery-code timing oracle is closed; fixed texts, banners and master plan lines are aligned. The owner decided three things on 2026-12-09 after using the panel in a browser; this note calls them **G1**, **G2** and **G3**, as the owner did. The progress steps of this phase use the ids **GS1** to **GS10** (`admin-panel-progress.md`) and the work packages are named `wp-...`, so neither clashes with the owner's ids. Where the owner left a choice, the note takes the more conservative option that still meets the request and says why (section 11); the few choices that change what the owner will see are open questions (section 12). Binding sources: `.claude/plans/admin-panel.md` (what stays as it is, the grants rule, the TOTP list), the phase D note (route table, tokens, idempotency, webhooks), the phase E note (child-local allowances, `agent allow`, `/v1/agent/caps`), the phase F note (`Target.Allowance(cap)`, the loopback refusal of panel-only ops, the minimum-version pattern), `.claude/docs/config-server.md` and `.claude/plans/config-server.md`. This note names functions and files, never line numbers.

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
- GS4 (G3) the child side of config-server profiles: the `config` allowance (`envmgr agent allow config`), the `config.attach` and `config.detach` operations, the parent mark on a source, the key rule for parent-set sources (only the app/env key of exactly that account, behind the exact-account gate of the person's `config login` record), the fetch status file with key scopes, the inventory's config block (from files only: no network, no credential store), the local commands `envmgr config check <profile>` and `envmgr config detach <profile>`.
- GS5 (G3) the hub and API side: the grant check, the inventory block's validation, `PUT` and `DELETE /api/v1/machines/{machine}/profiles/{profile}/source`, the `config` block in the profile routes, the reveal refusal for remote names, the config answer check (`checkConfigAnswer`), the refusal mapper, the audit ops, `profile.changed` with `op`, grant removal for `config`.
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
- a fetch from the config server at the moment the parent acts: attach fetches nothing, the inventory fetches nothing and reads no credential store; a fetch happens only on an activation on the machine (`use`, `run`, the TUI, and also the prompt hook, `follow`, `sync` and the tray when the profile is the machine-wide selection) or a local `envmgr config check`, and for a parent-set source only with a key the person stored for exactly that server, app and env (4.5)
- a parent replacing, in one step, a source that the person at the machine set (`source_local`; an accident guard, not a security boundary: detach or delete followed by attach reaches the same end, and what protects the person's keys is the rule of 4.5)
- `$ENVMGR_CONFIG_API_KEY` or a server-wide key for a source a parent set (section 4.5)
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
6. Missing username, missing password, missing second factor, `!userOK` or `!pwOK`: `failLogin` (401 `{"error":"invalid credentials"}`, `FailIP(ip)`, `FailAccount(admin.AccountKey)`, `admin.login_failed`). The second factor is checked only after both pass (as today for the password). **Before** `failLogin`, when the body carried a `recoveryCode`, the handler runs `admin.ScanRecoveryCodes(creds, req.RecoveryCode)`: a compare-only pass over every stored hash (no early exit, no consume, no write), so a recovery login with a wrong username or password costs the same bcrypt work as one with both right and a wrong code (decision G1-8).
7. `checkSecondFactor` unchanged (TOTP step claim for the account, or `ConsumeRecoveryCode`); a failure is `failLogin`.
8. Session: `sessMgr.CreateWithTOTPStepFor(creds.Username, step)` or `CreateFor(creds.Username)`. `SuccessIP(ip)`, `SuccessAccount(admin.AccountKey)`.

- **Every wrong part is the same failure:** a wrong or missing username, a wrong password, a wrong or replayed TOTP code and a wrong recovery code all answer exactly 401 `{"error":"invalid credentials"}` and count once against the IP and once against the one account. A wrong username therefore counts against the account too (the owner's "counts the same way"): an attacker who does not know the username can still lock the account for 15 minutes after 10 failures, exactly as today, and the lock tells them nothing about the username (decision G1-3).
- **Recovery-code login** keeps working: username + password + recovery code; the panel gains a switch for it (section 3.6).
- **No `username` key** in the body (an older panel build in a browser cache): a counted failure, not a 400; the embedded panel ships with the hub, and API tokens never log in (decision G1-5).
- **Recovery-code timing (closed in G):** before G a recovery-code login scanned the stored bcrypt hashes only after a correct password, so its time told "password right" from "wrong"; with a username it would also tell "username right". G closes it: `ScanRecoveryCodes(creds *AdminCreds, code string) bool` compares the code against every stored hash of the creds already loaded in step 3 and always visits all of them (the loop of `ConsumeRecoveryCode`, which already has no early exit, without the removal and the write), and runs for every request that carries a `recoveryCode` and fails before the second factor, whichever part was wrong. Both paths therefore cost one bcrypt comparison per stored hash; only a success, which ends the attempt anyway, also writes the file. A TOTP login checks a cheap HMAC in both cases. Test seam: a counter of bcrypt comparisons (section 9 group 1). Left as a limit: the number of stored hashes shrinks as codes are used, which an attacker cannot tell apart from a username or password result (every request with a code costs the same for the same file).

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

- **Copied, not shared:** the dark scheme of `site/src/theme.ts` (which is byte-for-byte the arcade theme) is copied into `panel/src/theme.ts` with a header comment "dark scheme copied from site/src/theme.ts; keep in step". No package, symlink or import crosses between `site/` and `panel/`: they build separately, and the panel is embedded in the Go binary. The only trivial sharing is a test: `panel/src/theme.test.ts` reads `../site/src/theme.ts` as text and checks that each **checked token** appears there, so a change on one side fails the panel suite until the other follows (decision G2-1). The checked tokens are exactly: the dark palette values `#b4b96b`, `#8f9548`, `#121212`, `#222222`, `#f5f5f5`, `#a7a9a3`, `rgba(245,245,245,0.12)` (compared with spaces removed), `#b3bb4b`, `#e5a530`, `#ff4d4d`, `#4b9bb3`; `borderRadius: 10` (shape); the radii `999` (button, chip) and `15` (input). Everything else in 3.2 is **panel-only** and not checked against the site: the `ui-monospace` entry of the font stack, the weights and text transforms, the Paper, Card, Alert and Dialog overrides, `paddingInline`, `statusColors` and `layout`.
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
  3. **TOTP code** (default): label `content.login.totpLabel` "TOTP Code" (kept), `inputMode="numeric"`, `autoComplete="one-time-code"`, digits only, 6 characters (unchanged behaviour). **Or recovery code** (after the switch): label `contentPhaseG.login.recoveryLabel` "Recovery code", `autoComplete="off"`, `spellCheck={false}`, up to 19 characters (`abcd-efgh-ijkl-mnop` as `admin init` prints it). A recovery code is 16 characters from the recovery alphabet of `generateRecoveryCodes` (`abcdefghjkmnpqrstuvwxyz23456789`: lower-case letters without `i`, `l`, `o`, and the digits 2 to 9; almost every code holds a digit). `ConsumeRecoveryCode` compares the 16 characters exactly and the server strips and folds nothing, so the panel removes dashes and spaces and lower-cases the input before sending; the API is unchanged (an API client sends the 16 characters).
- **Switch:** under field 3, `<Button variant="text" size="small" color="inherit">` with `contentPhaseG.login.useRecovery` "Use a recovery code" / `contentPhaseG.login.useTotp` "Use a TOTP code"; switching clears the other field.
- **Submit:** `content.login.submitButton` "Sign in" (kept), `variant="contained" color="primary" size="large" fullWidth`, pill, `mt: 3`; disabled while submitting, while username or password is empty, or while the code is not 6 digits (TOTP) or does not match `^[a-hjkmnp-z2-9]{16}$` after removing dashes and spaces and lower-casing (recovery).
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
// uses only a key stored for exactly its server, app and env, and only after
// the person's own `config login` for that account (internal/resolve; never
// $ENVMGR_CONFIG_API_KEY, never a server-wide key), and a parent may replace
// it in one step; a source the person set (profile add --from-config, the
// wizard) a parent cannot replace in one step (an accident guard). A local
// SetSource that writes clears it. Omitted when false.
SourceFromParent bool `json:"sourceFromParent,omitempty"`
```
- `Profile.Validate`: `SourceFromParent` without `Source` is invalid.
- **Pure helpers on `Profile`** (new `internal/profile/source_mark.go`, complete in C0; the one place the mark rule lives): `func (p *Profile) AttachSource(src Source, fromParent bool) (changed bool)` sets `Source` and `SourceFromParent = fromParent` and reports whether either changed; `func (p *Profile) DetachSource() (changed bool)` clears both. Neither touches `Vars`, secrets or hosts. `profileops` (local commands) and `internal/remote/config_exec.go` (the agent) both call them; `internal/remote` does not import `profileops` (4.7).
- `profileops.SetSource`, on every path that **writes**, calls `AttachSource(src, false)`: running `envmgr profile add <name> --from-config <app>/<env> --server <url> --force` on the machine makes a parent-set source the person's own.
- **`KeepSame` on a parent-set source (the wizard re-run):** writes nothing and keeps the mark (decision G3-12). The wizard's config step then prints on stderr "the source of <profile> was set by your parent; it uses only a key stored for exactly <app>/<env> on <server>; make it your own with `envmgr profile add <profile> --from-config <app>/<env> --server <server> --force`". Adoption is always an explicit command naming the source, never a side effect of a re-run (`--yes` included).
- New `profileops.ClearSource(store, name) (changed bool, err error)`: `DetachSource` under the store lock; local `vars` stay.
- `putProfile` (D21) keeps `SourceFromParent` with the source; `executeGet` clears it in its answer as it clears `RemoteWritten` (an older hub decodes strictly), so neither mark ever reaches a hub through `get`.
- **Pull on the parent:** `childProfile` (`commands/envmgr/parent/ops.go`) resets `SourceFromParent = false` next to `RemoteWritten = false`, before `CheckChildProfile`: a hostile child that sends the mark would otherwise leave a mark without a source after pull drops `Source`, and the next save would fail `Validate`. Owned by `wp-hub`.

**Fetch status** (new `internal/configsrc/status.go`): one file per credential-store account (`configsrc.Account`), `<home>/cache/config/<hash>.status.json`, 0600, atomic write (the cache's temp-and-rename), where `<hash>` is the first 16 hex characters of SHA-256 over the account string with a `status\n` prefix (never the same name as a cache file).
```go
type Status struct {
    Version     int        `json:"version"`               // 1
    Account     string     `json:"account"`               // configsrc.Account(server, app, env), byte for byte; the server alone for a server-wide entry
    KeyState    string     `json:"keyState"`              // KeyStored | KeyEnv | KeyMissing (never the key)
    KeyScope    string     `json:"keyScope,omitempty"`    // ScopeApp or ScopeServer, only with KeyStored
    KeySource   string     `json:"keySource,omitempty"`   // KeySourceLogin when `envmgr config login` stored the key for exactly Account
    KeyAt       time.Time  `json:"keyAt"`                 // when a local command last saw the key state
    LastOkAt    *time.Time `json:"lastOkAt,omitempty"`    // last successful fetch
    LastError   string     `json:"lastError,omitempty"`   // one of ErrorCodes, "" after a success
    LastErrorAt *time.Time `json:"lastErrorAt,omitempty"`
}
const (KeyStored = "stored"; KeyEnv = "env"; KeyMissing = "missing"; KeyUnknown = "unknown") // unknown: never written, only reported
const (ScopeEnv = "env"; ScopeApp = "app"; ScopeServer = "server")                         // which lookup answered
const KeySourceLogin = "login"
var ErrorCodes = []string{"no_key", "key_store_error", "unauthorized", "not_found", "bad_request",
    "redirect_refused", "server_error", "unreachable", "timeout", "invalid_response"}
func ErrorCode(err error) string // maps Fetch and key lookup errors to ErrorCodes; "" for nil; context.Canceled maps to "" (an interrupted command records nothing)
// RecordKey updates only the key fields of one entry (read, change, atomic write, under the entry's lock).
// state KeyEnv stores no scope; keySource "" keeps the entry's KeySource unless state is KeyMissing,
// which always clears it (the key is gone, so the exact-account gate closes).
func RecordKey(dir, server, app, env, state, scope, keySource string, at time.Time) error
// RecordFetch updates only the fetch fields: code "" sets LastOkAt = at and clears LastError;
// any other code sets LastError and LastErrorAt and keeps LastOkAt.
func RecordFetch(dir, server, app, env string, at time.Time, code string) error
func ReadStatus(dir, server, app, env string) (Status, bool) // the app/env entry; false for a missing, unreadable or version > 1 file
func ReadServerStatus(dir, server string) (Status, bool)    // the server-wide entry
// LoginRecorded is the exact-account gate of a parent-set source (4.5): the app/env entry exists,
// its Account equals Account(server, app, env) byte for byte, KeyState is KeyStored,
// KeyScope is ScopeApp and KeySource is KeySourceLogin. It reads one file and nothing else.
func LoginRecorded(dir, server, app, env string) bool
```
**Key lookup contracts** (`internal/configsrc/keys.go`; the scope is what the inventory's `keyScope` and the panel's "(server-wide key)" need, and today's `from` text is the same for both credential-store accounts):
```go
// FindKeyScopedContext is FindKeyContext that also reports which lookup answered:
// ScopeEnv ($ENVMGR_CONFIG_API_KEY), ScopeApp (Account(server, app, env)) or
// ScopeServer (Account(server, "", "")). from keeps today's texts.
func FindKeyScopedContext(ctx context.Context, server, app, env string) (key, from, scope string, err error)
// FindKeyContext keeps its signature and order and wraps FindKeyScopedContext (scope dropped).
// FindAppKeyContext reads only Account(server, app, env) from the credential store: no
// environment variable, no server-wide entry. It is the only lookup of a parent-set source.
func FindAppKeyContext(ctx context.Context, server, app, env string) (key, from string, err error)
```
`storedKey` returns the scope of the account that answered; `FindKey` (no context) keeps its signature.

**Resolver hooks** (`internal/resolve`): new `KeyScopedContext func(ctx, server, app, env string) (key, from, scope string, err error)`, which wins over `KeyContext` and `Key`; new `AppKeyContext func(ctx, server, app, env string) (key, from string, err error)`, which replaces `configsrc.FindAppKeyContext` in tests and is the only hook consulted for a parent-set source (`KeyScopedContext`, `KeyContext` and `Key` never are). What `Remote` records:
- person-set source, default lookup or `KeyScopedContext`: `RecordKey` with `stored` and the scope (`ScopeApp`/`ScopeServer`), or `env` for `ScopeEnv`, or `missing` on `ErrNoKey`; then `RecordFetch`;
- person-set source with only `Key` or `KeyContext` set (the wizard's and the TUI's hooks, which give no scope): no `RecordKey` at all (the key fields keep what the person's own commands last wrote, so nothing is guessed); `RecordFetch` as usual;
- parent-set source: see 4.5.
- Code mapping: `ErrNoKey` `no_key`; a credential-store error or a lookup that timed out `key_store_error`; `ErrAuth` (401, 403) `unauthorized`; `ErrNotFound` (404) `not_found`; another 4xx `bad_request`; a 3xx `redirect_refused`; `Unavailable` with HTTP 5xx `server_error`; a refused connection, DNS or other transport failure `unreachable`; a deadline `timeout`; an answer over 1 MiB or one that does not parse `invalid_response`.
- **Writers (all in the person's own processes):** `resolve.Resolver.Remote` after every key lookup and fetch (best effort, errors ignored: bookkeeping must never fail an activation; it waits at most 200 ms for the entry's lock (`filelock.TryLockFor`) and skips the record otherwise; a cache fallback records the fetch's error and keeps `LastOkAt`); `envmgr config login` (`RecordKey(stored, ScopeApp or ScopeServer by --server-wide, KeySourceLogin)` for exactly that account; it waits up to 2 s for the lock and fails loudly, after storing the key, with "the key is stored, but envmgr could not record it; run `envmgr config login` again" when it cannot record, since the gate of 4.5 depends on that record); `envmgr config logout` (`missing` for that account, which clears `KeySource`); `envmgr config check`. The agent never writes it. The per-entry lock (`<hash>.status.lock` beside the file) keeps an activation's read-change-write from dropping a concurrent login's `KeySource`.
- The status holds no value, no key, no URL beyond the account string (server URL, app, env: names the profile already holds) and no server text.
- **`Account` is injective** (needed by the status file names and the gate): a server-wide account is the server alone and holds no `|`; an app/env account is `server|app/env`. `NormalizeServer` gains one refusal, "config server URL must not contain '|'" (no real server URL holds one; `url.String` already escapes it in paths), so the first `|` splits the server off; `app` holds no `/` or `|` and `env` no `|` (the segment rule `^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`), so the rest splits uniquely. Hence no valid (server, app, env) maps onto another's account string. A property test in group 5 pins it.

### 4.3 Inventory block

`InventoryProfile` gains `Config *InventoryConfig \`json:"config,omitempty"\`` (only for a profile with a `Source`):
```go
type InventoryConfig struct {
    Type           string     `json:"type"`                     // "config-server"
    Server         string     `json:"server"`                   // normalized URL, as stored; "" with ServerHidden
    ServerHidden   bool       `json:"serverHidden,omitempty"`   // a person-set server too long or not ASCII to show (child-side bound)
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
- **Sources of each field, files only** (new `internal/remote/inventory_config.go`): `Type/App/Env/SetBy` from the profile; `Server` from the profile, bounded (below); `KeyState/KeyScope`:
  - person-set source (`setBy: "local"`): from the newer of `ReadStatus(app/env)` and `ReadServerStatus(server)` by `KeyAt` (a server-wide `stored` counts for every app/env of that server; a server-wide `missing` only when the app/env entry is not newer), `unknown` when neither exists;
  - parent-set source (`setBy: "parent"`): `stored` with scope `app` when `LoginRecorded(server, app, env)` holds, else `missing`; a server-wide entry is never read for it (such a key is never used for it, 4.5). Both answers come from one file, so the key state of a parent-set source is known right after an attach.
  
  `LastOkAt/LastError/LastErrorAt` from the app/env entry; `CachedAt`, `RemoteCount`, `RemoteNames` and `NoCache` from `Cache.Get(server, app, env)`: the names are the keys of its `Vars`, filtered by `profile.ValidVar` and the `ENVMGR_` rule, sorted. The values are read into memory by `Cache.Get` and dropped; nothing of them is copied.
- **Child-side bounds** (so that the hub's `invalid` only ever means a hostile or broken child, 4.8): a person-set server that is longer than 256 bytes or holds a byte outside printable ASCII `0x21`-`0x7e` (the CLI allows both: long paths, an IDN host kept in Unicode) is sent as `server: ""` with `serverHidden: true`; a name longer than 128 bytes is left out of `remoteNames` but counted in `remoteCount`, and then `remoteNamesCut` is set. A parent-set server always passed the attach rule and is sent as stored.
- **No network, no credential store at inventory time:** the block reads three files. The agent process never calls `FindKey`, `FindKeyContext`, `keyring` or `Client.Fetch` (a source scan pins it, section 9 group 5). Reason: a credential-store read from a background agent can show an unlock dialog (a locked Linux Secret Service), and a fetch would contact a server the person did not ask for at that moment (decision G3-5).
- **No cache yet:** `NoCache: true`, `RemoteCount: 0`, `RemoteNames: []`; the panel says why (4.10).
- **Limits:** `MaxRemoteNames = 500` per profile and 2000 in one inventory (the profiles in name order take names until the total is reached; the rest get `RemoteNamesCut: true` and their count only), so an inventory stays well under the 1 MiB body cap.
- **Hash:** `computeInventoryHash` hashes a copy whose config times are cut to the hour (`LastOkAt`, `CachedAt`, `LastErrorAt`), on the child and on the hub alike, so a profile activated every minute uploads at most once an hour for its times; a changed key state, error code, names or count uploads at once. The stored inventory always carries the full times of its last upload.
- **Reference profiles:** the child sends the block like the variable names; the hub hides `remoteNames` (empty list, count kept) for a locked profile in every route that serves the block: `GET /api/v1/profiles`, `GET /api/v1/profiles/{name}` and `GET /api/v1/machines/{name}/inventory` (that route served the stored inventory raw until G; from G it passes through `redactLockedConfig(inv)`, which empties `config.remoteNames` of every profile with `hasReferences`). The `varNames` the machine inventory route serves are unchanged by G (they are what the child chose to send before G; changing that route's `varNames` is out of scope and recorded as a pre-G behaviour in `admin-panel.md`).
- **Older hub:** a hub before G decodes inventory strictly and answers 400 for the unknown `config` key. The agent's fallback, in `uploadInventory` and in `once` for an inventory job, becomes two steps: on a 400 with a config block, send again without any config block and set `omitConfig` (until the agent restarts); on a 400 again with E's dotfiles detail, drop it as today (`omitDetail`). `withoutConfig(inv)` mirrors `withoutDetail`.

### 4.4 Grant: the `config` allowance

- `CapConfig = "config"` in `internal/remote/ops.go`, appended to `LocalCaps` (`{CapDotfiles, CapPackages, CapConfig}`); never in `ValidCaps`, so no invite, join or binding from the hub can carry it.
- **`envmgr agent allow config`:** E's command, with a disclosure for `config` (stderr, labels through `prompt.Printable`, Confirm default No, no `--yes`):
  - what the parent can then do: point any profile on this machine at a config server (an https URL, or plain http to this machine only), choose its app and env, create a profile for it, replace a source it set, and remove any profile's source (local overrides stay); with remove or delete it can also put its own source where yours was;
  - what follows: a source the parent set is used only with an API key you stored on this machine for exactly that server, app and env with `envmgr config login <app>/<env> --server <url>`; never with `$ENVMGR_CONFIG_API_KEY`, never with a server-wide key; without such a key nothing is fetched and activation fails with a message; nothing is fetched when the parent sets a source; when such a key exists, every activation of the profile here fetches, including the prompt hook, `follow` and the tray when the profile is the machine-wide selection;
  - what it can never do: receive, send or store an API key; receive a value from the config server through envmgr (it sees variable names, key state and error codes);
  - what it already could, and still can: a parent that may write profiles can set a variable that your shell runs (such as `PROMPT_COMMAND`), and such a variable sees whatever that shell holds, values fetched from the config server included; allow this only for a parent you trust with your shell;
  - how to undo it: `envmgr agent deny config`, or removal in the panel; sources already set stay until removed with `envmgr config detach <profile>` or the panel.
- **Both sides check:** `grantRefusal` gains `if job.IsConfig() && !HasCap(rec.Caps, CapConfig) { return ErrAgentNoConfig }` (new error, following E's and F's wording: "config-server sources were not allowed on this agent (run `envmgr agent allow config` on it)"; this exact text is the API's 403 body for the hub refusal, section 7); the child calls `Target.Allowance(CapConfig)` for both ops. Both ops need it: the owner put both behind a grant, and a detach of a source the parent did not set is a change the person allowed only with the grant (decision G3-2).
- **Caps route text:** `POST /v1/agent/caps`'s refusal in `hub.go` ("only a capability the child allows itself (dotfiles or packages) can be set here") becomes "only a capability the child allows itself (dotfiles, packages or config) can be set here"; owned by C0.
- **Role:** both ops `Mutates()`: a read-only binding refuses them on the hub (`ErrAgentReadOnly`, 403 `read_only`) and on the child (`CodeReadOnly`).
- **Privileged agents:** not refused. The ops write only the profile store, like `put`; nothing runs.
- **Older hub, newer child:** an F-only hub answers 400 to `POST /v1/agent/caps {"cap":"config"}`; `allow` says "the parent runs an older envmgr; update it first" and writes nothing (E's text).
- **Removal:** `removableCaps` gains `CapConfig`; the refusal text becomes "(only hosts, inventory, dotfiles, packages and config)". `envmgr agent deny config` and removal leave existing sources in place (they are profile content; removing them is a write the parent may no longer make).
- **Reconcile and mirror drop:** E's reconcile covers every `LocalCaps` entry already; the hub's mirror drop on a validated `not_granted` answer covers `config.*` jobs.

### 4.5 Activation rule for parent-set sources

The rule that keeps a parent-chosen server, app and env from receiving or using a key the person did not mean for exactly that target (decision G3-1, conservative rule taken in revision round 1):

- **No key, no request** (unchanged): `Resolver.Remote` looks up the key first and fetches nothing without one.
- **A parent-set source uses one key only: the app/env key the person stored for exactly that account, and only after the person's own `config login` recorded it.** For a source with `SourceFromParent`, `Remote` does, in order:
  1. **The exact-account gate:** `configsrc.LoginRecorded(dir, server, app, env)` (one status file, compared byte for byte in Go). False: no credential-store read and no request; `RecordFetch(..., "no_key")`; the error below.
  2. `configsrc.FindAppKeyContext` (or the `AppKeyContext` hook): only `Account(server, app, env)`. Never `$ENVMGR_CONFIG_API_KEY` (not keyed by server: it would go to whatever server the profile names), never the server-wide `Account(server, "", "")` (a server-wide key is the person saying "any app on this server for my own profiles", not for apps a parent picks), never `Key`, `KeyContext` or `KeyScopedContext`. Not found: `RecordKey(missing)` (which closes the gate until the next login), `RecordFetch(no_key)`, the error below. Found: `RecordKey(stored, ScopeApp, "")`, then the fetch and `RecordFetch` as for any source.
  
  The error without a usable key: `profile "dev": its config-server source was set by your parent; such a source uses only a key stored for exactly <app>/<env> on <server> (never a server-wide key or $ENVMGR_CONFIG_API_KEY); check that you trust <server>, then run "envmgr config login <app>/<env> --server <server>", or make the source your own with "envmgr profile add dev --from-config <app>/<env> --server <server> --force"`.
- **Why the gate on top of the lookup:** the credential store does not compare accounts byte for byte everywhere. go-keyring stores a Windows Credential Manager target as `envmgr-config:<account>`, and target names there compare case-insensitively, so on Windows a lookup of `https://a.test|Billing/dev` finds a key stored for `https://a.test|billing/dev`. The gate is a Go string comparison on the status entry that `config login` wrote for the exact account, so a parent cannot reach a key through a case variant of an app, env or path. Keys stored before G have no such record: a parent-set source finds nothing until the person runs `config login` for it (the error says so; person-set sources are unaffected).
- **What "the same server" means for person-set sources (unchanged):** the account string is the normalized URL, so a different scheme, port or path is a different account everywhere; host case and, on Windows, path, app and env case do not matter to the credential store. That is harmless for person-set sources: the key still goes to the same host (DNS and TLS compare host names case-insensitively), and the person chose the target. Parent-set sources have the gate.
- **Activations that fetch:** every activation of the profile on the machine, not only `use`: `run`, the TUI, `envmgr config check`, and the machine-wide selection followed by the prompt hook, `follow`, `sync` and the tray (`selected.SyncContext`: `NeedsResolve` is true for any source and `ENVMGR_HOOK_RESOLVE` is on by default). So when a parent attaches a source to the selected profile and the gate is open, the next new terminal fetches. That is acceptable under this rule: the key, the server, the app and the env are exactly what the person logged in to, so the parent can make the person's shell load only an app/env the person already holds a key for, and learns only its variable names (which the person's own use of that app/env puts in the same cache) and its error codes for that one account. `ENVMGR_HOOK_RESOLVE=off` still switches the hook's resolving off for every source.
- Redirects are never followed (unchanged), so a key only ever reaches the stored host.
- **`envmgr config login` notice:** after storing a key, when a parent-set source uses exactly that account, it prints on stderr "note: the source of profile <name> was set by your parent and will now use this key; make sure you trust <server>" (no question; the person typed the key on purpose).
- **Within the `rw` trust (recorded limit):** a parent that may write profiles can also write a variable that the shell runs (`PROMPT_COMMAND`, `BASH_ENV`, `NODE_OPTIONS`: the C10 note), and `put`/`set` keep the source (D21). Such a variable sees whatever the activated shell holds, fetched values included. G does not change that trust; the `allow config` disclosure states it (4.4).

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
// arrives (the child contacts that server only on an activation of the profile
// and only with a key the person stored for exactly that server, app and env:
// the exact-account gate). It is the master plan's one URL exception.
Config *ConfigTarget `json:"config,omitempty"`

type ConfigTarget struct {
    Server string `json:"server"`
    App    string `json:"app"`
    Env    string `json:"env"`
}
```
- `argNames` names it `config`. **Guard tests:** C0 changes E's `TestJobArgsHasNoPathField` to walk nested struct and pointer fields too (so a URL can no longer pass by being nested) and to allow-list exactly one path, `config.server`, with a comment pointing to the master plan's URL exception and this section; F's `TestJobArgsHasNoPackagesCommandField` gets the same walk (no allow-list entry). E's and F's allow-list tests make every dotfiles and packages op refuse `config` automatically (they set each field in turn). G adds `TestOnlyConfigAttachCarriesAServer`: every op but `config.attach` refuses a job with `config`, and `ConfigTarget` has exactly the fields `server`, `app`, `env` (no key, token, header or credential field, by reflection).
- **Ops:** `OpConfigAttach = "config.attach"` (maps to `envmgr profile add <profile> --from-config <app>/<env> --server <url> --force --no-verify`, limited by 4.4 and below), `OpConfigDetach = "config.detach"` (maps to `envmgr config detach <profile>`). `IsConfig()` is the `config.` prefix. `Mutates()` true for both.
- **`Job.Validate`:**
  - `config.attach`: `onlyArgs("profile", "config")`; a valid profile name; `config` present; `Server` at most 256 bytes, every byte printable ASCII `0x21`-`0x7e` (no space, no control, no non-ASCII: an IDN host travels as punycode), no `|`, `configsrc.NormalizeServer(Server) == Server` (https, or plain http only for a loopback host as `isLoopbackHost` decides: `localhost`, a name ending in `.localhost`, or a loopback IP, that is any address in `127.0.0.0/8` or `::1`; no user info, query or fragment; no trailing slash), `configsrc.ValidSegment(App)` and `ValidSegment(Env)` (`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`, so no `/`, no leading `.`); exactly `profile.Source{Type: SourceConfigServer, ...}.Validate()`. These limits are the attach input's only; a person-set source keeps the CLI's rules (4.3, 4.8).
  - `config.detach`: `onlyArgs("profile")`; a valid profile name.
  - Every other op refuses `config` (the onlyArgs ops by their lists; `put`, `set`, `unset`, `get`, `delete`, `list`, `reveal`, `inventory` and the hosts ops by a new check `if a.Config != nil` with "<op> takes no config").
- **Child, `config.attach`** (new `internal/remote/config_exec.go`, `executeConfig`, called from `ExecuteJobContext` for `IsConfig()` right after its `Validate`), in order:
  1. `Validate` (above; the child trusts nothing the hub checked). For a config job a failure answers `CodeInvalidRequest` (new, `"invalid_request"`; `ExecuteJobContext`'s generic `Validate` failure keeps answering without a code for every other op).
  2. `Target.Allowance(CapConfig)` (re-reads `agent/parent.json`, same credential, `config` in `Allowed`), else `CodeNotGranted`.
  3. Role `rw`, else `CodeReadOnly`.
  4. Everything below runs inside one `underSecretGuard(store, name, fn)` (`ops.go`): the store lock is taken once, the secret guard (a profile with references, or one that exists but cannot be read: `CodeSecretProfile`) runs, and `fn` reads and writes through that `profile.Locked` (`l.Get`, `l.Save`) with the pure helpers `AttachSource`/`DetachSource` (4.2). `config_exec` never calls `profileops.SetSource` or `ClearSource` (each takes the lock itself) and `internal/remote` does not import `profileops`. A store read or write failure answers `CodeConfigFailed` (new, `"config_failed"`; its error text stays in the agent log).
  5. Missing profile: create it with no variables, then `AttachSource(src, true)`, `RemoteWritten: true`.
  6. Existing profile with no source, or with a parent-set source: `AttachSource(src, true)`, `RemoteWritten: true`; `changed` is false (and nothing is written) when the parent-set source was already the same.
  7. Existing profile with a source the person set (`SourceFromParent` false): equal to the requested one, answer OK with `changed: false` and leave the mark (the source stays the person's); different, refuse `CodeSourceLocal` ("this profile's config-server source was set on the machine; the parent cannot replace it").
  8. Answer `Result{OK: true, Config: &ConfigResult{Changed: ..., KeyState: ...}}`; `KeyState` from the status files as in 4.3 (no credential-store read): for the parent-set source just written, `stored` when the exact-account gate is open, else `missing`. Nothing is fetched. The local log line: `parent op=config.attach profile=<name> ok=<bool> changed=<bool> code=<code>` (no URL, app or env in the agent log: the profile file holds them).
- **Child, `config.detach`:** steps 1-4 as above, then: a missing profile answers not found (`NotFound: true`); a profile without source answers OK `Config{Changed: false}`; otherwise `DetachSource()`, `RemoteWritten: true`, local `vars`, secrets (none, by the guard) and hosts kept; OK `Config{Changed: true}` (`KeyState` empty).
- **What `source_local` is, and is not (decision G3-3):** it refuses a *one-step* repoint of a source the person set, so a panel admin cannot overwrite it by accident (a mistyped machine, a stale form). It is not a security boundary: the same parent can `config.detach` that source (no TOTP, a `profiles:write` token suffices) or `delete` the profile and then `config.attach` its own; the profile the person uses by name then points at the parent's target. What protects the person after such a sequence is the mark and the key rule of 4.5: the new source is parent-set, so it uses neither `$ENVMGR_CONFIG_API_KEY` nor a server-wide key, only a key the person stored for exactly the new server, app and env with `config login`; the change is audited (who, server, app, env), fires `profile.changed` with `op`, and `profile show` and the panel say "set by your parent". A tombstone (refusing a parent attach to a profile name whose person-set source the parent removed) was considered and not taken: it adds child state, and the key rule already makes the sequence reach nothing the person did not log in to.
- **New `Result` field:** `Config *ConfigResult \`json:"config,omitempty"\`` with `ConfigResult{Changed bool \`json:"changed"\`; KeyState string \`json:"keyState,omitempty"\`}`.
- **New codes:** `CodeSourceLocal = "source_local"`, `CodeInvalidRequest = "invalid_request"`, `CodeConfigFailed = "config_failed"` (child codes of config jobs only).
- **Hub answer check** (new `internal/remote/config_validate.go`, complete in C0 because it is the contract): `checkConfigAnswer(job Job, res Result) (Result, error)`, called from `Hub.result` in a new `case job.IsConfig():` next to the dotfiles and packages cases; on the answer to every other job `res.Config = nil` (the `default` branch drops it with `res.Dotfiles`). Rules:
  - `OK` with `Config == nil`: invalid. `OK` on `config.attach` with `KeyState` not in `{stored, missing}` (the two values 4.3 gives a parent-set source): invalid. `OK` on `config.detach` with a non-empty `KeyState`: invalid. `NotFound` on `config.attach` (attach creates): invalid.
  - A refusal (`!OK`) whose code is one of `not_granted`, `read_only`, `secret_profile`, `source_local`, `invalid_request`, `config_failed`, `unknown_operation` (set by `cleanChildResult` for an older child), or a `config.detach` with `NotFound`: kept, with `Error` replaced by `ConfigErrorText(code)` (`NotFound` uses the "profile not found" text) and `Config` dropped.
  - Anything else (a refusal without a code or with another code, a `CodeInvalidAnswer` from the child): invalid.
  - Invalid becomes `Result{Code: CodeInvalidAnswer, Error: ConfigErrorText(CodeInvalidAnswer)}` and the hub logs `agent=<name> invalid answer to <op>: <field>` (field names only, no child text), as `checkDotfilesAnswer` does.
- **Fixed texts** (`internal/remote/config_texts.go`, C0): `ConfigErrorText(code string) string` with one text per code of section 7 plus the relay outcomes `offline`, `timeout` and `not_found`, and the generic `"the config-server source change failed on the machine; see the agent log there"` for `""` and any other code.
- **Events** (`hub_events.go`, C0): `emitResultLocked` gains a branch before the generic one, `if job.IsConfig() { if !res.OK { h.emitFailedLocked(machine, job, cleanText(ConfigErrorText(res.Code), maxEventErrorBytes)) } else if res.Config != nil && res.Config.Changed { fields := jobFields(machine, job); fields["op"] = job.Op; h.emit("profile.changed", fields) }; return }`, so the child's own text never reaches `operation.failed`.
- **Hub:** `grantRefusal` (4.4); `changesChild` is true for both (they are `Mutates()` with no dry run), so `markDirtyAfter` refreshes the inventory after an answer. Relay timing: the ordinary relay timer (the ops are as quick as `put`). The loopback admin relay refuses `config.*` with 400 "config-server sources are only available from the panel" (decision G3-8).

### 4.8 Hub validation of the inventory block

New `remote.sanitizeInventoryConfig(inv *InventoryResult, now time.Time)` runs on every stored inventory (`uploadInventory` and a relayed `inventory` answer) before the hash and the save. For each profile with a block it clears `Invalid`, then checks: `Type == "config-server"`; `Server` by `SetBy`: for `parent`, exactly the attach rules of 4.7 and `ServerHidden` false; for `local`, either `server: ""` with `serverHidden: true`, or a display string of at most 256 printable ASCII bytes without `|` that parses as an `https` URL or an `http` URL with a loopback host (the `isLoopbackHost` rule) and equals its own `NormalizeServer` form, with `serverHidden` false (the child sends a person-set server that breaks the display rule as hidden, 4.3, so a legitimate local source never fails here); `App`, `Env` by `ValidSegment`; `SetBy`, `KeyState`, `KeyScope` (empty unless `stored`; for `setBy: "parent"`, `KeyState` only `stored` or `missing` and `KeyScope` only `app`), `LastError` (empty or in `configsrc.ErrorCodes`) in their lists; times not before 2000-01-01 and not more than 24 hours after `now`; `RemoteNames` sorted, unique, each `profile.ValidVar`, not `ENVMGR_`, at most 128 bytes, at most 500, `RemoteCount >= len(RemoteNames)` and at most 100000, `RemoteNamesCut` only when `RemoteCount > len(RemoteNames)`; the inventory's total of names at most 2000. A block that fails any check is replaced by `{"invalid": true}` with nothing else, and the hub logs `agent=<name> inventory: invalid config block for profile <name>` (no child text). The upload is never refused for a bad block: a 400 would make a G agent drop the block as if the hub were older (4.3).

### 4.9 Events and audit

- **Webhook:** no new event. `profile.changed` gains the `op` field for these two ops only: `{"event":"profile.changed","machine":"laptop","profile":"dev","op":"config.attach"}` (or `config.detach`), emitted when the child changed the profile. `op` is an allowed payload key already; `put`, `delete`, `set` and `unset` payloads stay byte-identical (golden files). No server, app, env or name in a payload (decision G3-7). A refusal fires `operation.failed {machine, op, profile, error}` with the hub's fixed text.
- **Audit:** ops `profiles.source-attach` and `profiles.source-detach`; `who` = `requestActor(r)` (the username or `token:<name>`); machine; profile; for attach, two new `auditEntry` fields `app` and `env` (`json:"app,omitempty"`, `json:"env,omitempty"`; at most 128 bytes each by the segment rule) and `target` = the normalized server URL (at most 256 bytes by the attach rule, so `hdlAuditTextMax` never cuts it, and app and env never compete with it for space); all three empty for detach; result `ok` or `error` with `relayAuditMessage` or the fixed text. The URL is a name of a place, not a value, and the audit log is where the admin later finds out where a machine was pointed. The panel's audit Details column shows `app/env on <server>` for the attach op. A failed TOTP re-check on attach is audited as `error`. The panel's audit op list gains both (`TestPanelAuditOpsMatchTheHub`).

### 4.10 API

| Method and path | Scope | Idem | Who and TOTP |
|---|---|---|---|
| `PUT /api/v1/machines/{machine}/profiles/{profile}/source` | `scopeNever` | `cache` | session only, TOTP |
| `DELETE /api/v1/machines/{machine}/profiles/{profile}/source` | `profiles:write` | `cache` | session or token; no TOTP |

Registered by one `registerConfigRest(routes, h)` call in `NewHandler` through the `routeRegistrar`, with entries in `apiRouteRules`; new file `internal/web/api_source.go`.

- **Attach body:** `{"server": "https://config.example.com", "app": "billing-service", "env": "dev", "totpCode": "123456"}` (strict, unknown keys 400). The hub trims spaces from `server`, then `configsrc.NormalizeServer` (a trailing slash is removed, the scheme checked) and checks the 4.7 rules on the result; the normalized URL is what travels and what the answer shows.
- **Attach order** (hub refusals before the TOTP code is spent, the C10 rule):
  1. `hdlSessionOnly` (a token: 403 "not available to API tokens", also refused earlier by `scopeNever`), `hdlValidMachine`, profile name (400 "invalid profile name").
  2. Body, checked in this order, the first failure answers: (a) missing or empty `server`, `app` or `env`: 400 "server, app and env are required"; (b) `server` (after trimming spaces) longer than 256 bytes: 400 "server must be at most 256 characters"; (c) `server` holding a byte outside printable ASCII or a `|`: 400 "server must use only printable ASCII characters (write an international host name in punycode) and no '|'"; (d) `NormalizeServer` fails: 400 "server must be an https URL without user info, query or fragment (plain http only for localhost, *.localhost or a loopback IP)"; (e) app or env breaks the segment rule: 400 "app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit". (b) and (c) run before (d) so that a non-ASCII URL always gets the ASCII text, whatever `url.Parse` makes of it.
  3. Machine known (404 "machine not found"), mirror grant (403 `not_granted` with the `ErrAgentNoConfig` text), role (403 `read_only`), online (409 `offline`).
  4. From the stored inventory, when it lists the profile: references (409 `secret_profile`, the existing text); a source with `setBy: "local"` that differs from the requested one (409 `source_local`, "this profile's config-server source was set on the machine; the parent cannot replace it"). The child checks both again.
  5. `hdlTOTPGate(w, r, code, "totpCode")` (400 "totpCode is required", 401 `invalid TOTP code`, 429 while locked).
  6. Relay `config.attach`; answer 200 `{"changed": true, "keyState": "missing", "source": {"type": "config-server", "server": "...", "app": "...", "env": "...", "setBy": "parent"}}` (`keyState` is `stored` or `missing`, from the child's answer).
- **Detach:** `{}` or no body; `hdlValidMachine`, profile name, machine, grant, role, online, references (409 `secret_profile`), then relay; 200 `{"changed": true|false}`; 404 "profile not found" when the child answers not found.
- **Child refusals** (`configChildRefusal(res remote.Result) relayOutcome` in `api_source.go`, the config counterpart of the hosts-only `hdlChildRefusal`/`hdlRefusalReason`, which G leaves unchanged). The answer has already passed `checkConfigAnswer`, so its code is one of these; the API text and the audit reason are both `ConfigErrorText(code)` (never the child's text):

  | Child answer | Status | `code` |
  |---|---|---|
  | `not_granted` | 403 | `not_granted` (the hub also drops its mirror, E's rule) |
  | `read_only` | 403 | `read_only` |
  | `secret_profile` | 409 | `secret_profile` |
  | `source_local` | 409 | `source_local` |
  | `unknown_operation` | 409 | `unknown_operation` |
  | `invalid_request` | 409 | `invalid_request` (the child's rules refused what the hub accepted: versions disagree) |
  | `config_failed` | 502 | `config_failed` |
  | `NotFound` (detach) | 404 | `not_found` ("profile not found") |
  | `invalid_answer` (hub-made) | 502 | `invalid_answer` |
  | anything else (cannot pass `checkConfigAnswer`; kept as a fallback) | 502 | `invalid_answer` |
- **Errors** (`{"error": "<fixed text>", "code": "<code>"}` through `writeJSONErrorCode`): 400 as above; 401 session or TOTP; 403 CSRF, token scope, "not available to API tokens", `not_granted`, `read_only`; 404 machine or profile; 409 `offline`, `secret_profile`, `source_local`, `unknown_operation`, `invalid_request`; 413 over 1 MiB; 429 TOTP lockout; 502 `invalid_answer`, `config_failed`; 504 `timeout` ("the machine did not answer in time; the change may have been applied there", the C10 text). `hdlRelayErr` maps `ErrAgentNoConfig` to 403 `not_granted` with the `ErrAgentNoConfig` text; `relayAuditMessage` gains "config-server sources were not granted" (the audit reason, worded like its hosts, dotfiles and packages lines).
- **Profile reads:** `profileSummary` (`GET /api/v1/profiles`) and `profileInstance` (`GET /api/v1/profiles/{name}`) gain `config` (the validated `InventoryConfig`, omitted when the profile has no source). For a locked profile `remoteNames` is `[]` (the count stays), like `varNames`. `GET /api/v1/machines/{name}/inventory` serves the stored inventory through `redactLockedConfig` (4.3): `remoteNames` of a locked profile empty there too.
- **Reveal:** `POST /api/v1/profiles/{name}/reveal` refuses, before the TOTP step, a variable that the stored inventory lists in `config.remoteNames` and not in `varNames`: 400 `{"error": "this variable comes from the config server; its value stays on the machine", "code": "remote_variable"}`, audited as `error`. A name in both is a local override and is revealed as today (its local value). The child is unchanged and is the real guard: `executeReveal` reads `p.Vars` only (local overrides), so a remote-only name answers not found and no remote value can come back. Confirmed rules of phases B and C, kept by G: `get` answers the stored profile (local part and source, never remote values), reveal reads local values only, the inventory sends names only, and nothing on the child fetches for the parent.
- **Tokens:** a `profiles:write` token can detach (it can delete the profile anyway); no token can attach (TOTP-gated, `scopeNever`: the D rule that tokens never reach a TOTP-gated action); a `read` token sees the `config` blocks.
- **Not served:** no `envmgr parent config` CLI; the loopback admin relay refuses `config.*`; templates and fan-out never carry a source (`put` keeps the child's, D21).

### 4.11 Panel UI

New files: `panel/src/api/phaseG.ts` (types, `attachSource`, `detachSource`, `MIN_CONFIG_VERSION`), `hooks/useConfigSource.ts`, `contentConfig.ts` (every text below), `components/config/SourceBadge.tsx`, `SourceCard.tsx`, `RemoteNamesTable.tsx`, `AttachSourceDialog.tsx`, `DetachSourceDialog.tsx`. Changed: `pages/Profiles.tsx`, `pages/ProfileDetail.tsx`, `pages/MachineDetail.tsx` (Profiles tab badge, Grants tab `config`), `contentPhaseC.ts` (audit ops only), `api/types.ts` (C0).

- **Badge** (profile list rows, machine Profiles tab, detail header per instance): an outlined pill chip `config-server` in primary colour, then `app/env` in `text.secondary`; tooltip and `aria-label` "config-server source: <app>/<env> on <server>". A parent-set source adds a small outlined chip "set by parent".
- **Source card** (each instance on the profile detail), above the variables:
  - rows: Server (monospace, wraps, not a link), App / Env, Set by ("this machine" or "the parent"), API key (the key-state text), Last fetch (`lastOkAt` "as reported by the machine", or "never"), Cached copy (`cachedAt` or "none"), Last error (the fixed text for `lastError` with `lastErrorAt`, only when set);
  - key-state texts: `stored` "API key stored on the machine" (+ " (server-wide key)" for scope `server`; a parent-set source is always scope `app`); `env` "uses $ENVMGR_CONFIG_API_KEY on the machine"; `missing` for a person-set source "no API key on the machine: run `envmgr config login <app>/<env> --server <server>` there"; `missing` for a parent-set source "no key this source may use: a source set by the parent uses only a key stored for exactly this app/env with `envmgr config login <app>/<env> --server <server>` on the machine (never a server-wide key or $ENVMGR_CONFIG_API_KEY); run it there after checking that you trust this server"; `unknown` (person-set sources only) "not checked on the machine yet: run `envmgr config check <profile>` there";
  - server row with `serverHidden`: "the machine's server URL is too long or not plain ASCII to show here; see `envmgr profile show <profile>` there";
  - error-code texts, one per `configsrc.ErrorCodes` entry (for example `unauthorized` "the config server refused the API key", `not_found` "the app or env does not exist on the config server", `unreachable` "the config server could not be reached", `server_error` "the config server failed (HTTP 5xx); the machine used its cached copy if it had one");
  - `invalid` block: "the machine sent a config-server summary the parent could not accept" and nothing else;
  - buttons (when the machine holds `config`, is `rw` and online): Attach / Change source (opens the dialog prefilled), Detach (danger, outlined).
- **Variables, split in two tables** in each instance:
  - "Local overrides" (`varNames`): exactly today's rows, masked, Reveal and Set/Unset as today.
  - "From the config server" (`remoteNames`): one row per name, no value cell content but "stays on the machine", no Reveal and no Set button; a name also in `varNames` shows "overridden locally" (the local row is the one that applies). Footer: "<remoteCount> names" and, when `remoteNamesCut`, "only the first 500 are listed". With `noCache`: "No names from the config server yet: the machine has not fetched this source. It fetches when the profile is activated there, or with `envmgr config check <profile>`." A locked profile shows neither table (as today).
- **Attach dialog:** fields Server (placeholder `https://config.example.com`, `spellCheck={false}`, `autoCapitalize="none"`), App, Env (client-side checks with the same rules and the same fixed texts; the server decides), TOTP code (6 digits). A sentence above the button: "Nothing is fetched now. The machine uses this source only with an API key stored there for exactly this server, app and env (`envmgr config login`), on every activation of the profile there, including the prompt hook when it is the selected profile." Submit "Attach". A 401 keeps the dialog and the session, 429 shows the lockout, every 403, 409 and 502 code shows its fixed text.
- **Detach dialog:** "Remove the config-server source of <profile> on <machine>? Its local overrides stay." Danger button "Detach".
- **Banners on the source card, first match wins** (E's rule: below the minimum version the update text replaces the not-allowed text, because an older child cannot hold the allowance and its `agent allow` does not know `config`): offline; update (machine version below `MIN_CONFIG_VERSION` by `compareVersions`, an unknown version, or an `unknown_operation` answer: "This machine runs an older envmgr; update envmgr on this machine to attach config-server sources"); not allowed ("On that machine, run `envmgr agent allow config`"); read-only binding; references (locked). An attach or detach answered 403 `not_granted` for a machine below `MIN_CONFIG_VERSION` shows the update text too, not the hub's not-allowed text.
- **`MIN_CONFIG_VERSION`:** `'1.0.0-beta.8'` (provisional, the tag after F's provisional `1.0.0-beta.7`); the release that ships G corrects it (`.claude/instructions/cut-a-release.md` gains the step, as E's and F's did).
- Attach is offered also for a profile without a source (the card then shows only "No config-server source" and the Attach button), and the machine's Profiles tab has "Attach a config-server source" for a new profile name (the attach creates it).

### 4.12 Compatibility

- **Older child** (no `config.*` ops): it can never hold the `config` allowance (its `agent allow` refuses the unknown cap, and the hub's mirror is set only through `POST /v1/agent/caps` by a G child), so the hub refuses every attach and detach to it at the grant check with 403 `not_granted` before anything is relayed; the panel turns that into the update text by the machine's version (4.11). The `unknown_operation` path (an "unknown operation" answer normalized by `cleanChildResult`, 409 with the update text) is kept as a defensive mapping and is normally unreachable: it needs a mirror that says `config` for a child that cannot run the op (for example a child downgraded after it allowed `config`, before the reconcile narrows the mirror).
- **Older child inventory:** no `config` block; the panel shows the profile without a badge (it cannot know the source). Profiles with a source on an older child look like plain profiles until the child updates.
- **Older hub, newer child:** the hub never sends `config.*`; inventory fallback in 4.3; `allow config` refused with the update text.
- **Wire:** `JobArgs.Config` and `Result.Config` are `omitempty`; an older lenient child ignores `config` and refuses the op as unknown.
- **Profile files:** `sourceFromParent` is new and `omitempty`; an older envmgr ignores it, and then (known limit) would use `$ENVMGR_CONFIG_API_KEY` and a server-wide key for a parent-set source after a downgrade.
- **Status files** are new; an older envmgr ignores them; a `version` above 1 is ignored by the reader (the block then reports `unknown` for a person-set source and `missing` for a parent-set one, whose gate is then closed).
- **Keys stored before G:** they keep working for person-set sources; a parent-set source uses one only after the person runs `config login` for exactly its account (the gate needs the login record).

## 5. Security analysis

### 5.1 Threats and the rule that answers each

| # | Threat | Answer |
|---|---|---|
| 1 | A hostile or stolen hub attaches `https://evil.example` to a profile, hoping the child sends its API key there. | No key, no request. A parent-set source uses only the app/env key of exactly its account, and only when the person's own `config login` recorded that account (the exact-account gate, 4.5); the person never logged in to `https://evil.example`, so nothing is read from the credential store and nothing leaves the machine; activation fails with the 4.5 message. `$ENVMGR_CONFIG_API_KEY` and server-wide keys are never used for a parent-set source. Residual: the person reads the hint and runs `config login` for that server with a real key. The hint, `profile show`, the panel and `config login`'s notice all say that a parent set it and ask the person to check the server. |
| 2 | The hub repoints a profile at another server, app or env. | A person-set source cannot be replaced in one step (`source_local`, hub and child), but that is an accident guard, not a boundary: detach (or delete) then attach reaches the same end (4.7). The boundary is the mark: after any such sequence the source is parent-set and reaches only an account the person logged in to (threat 1, 3); the change is audited with server, app and env and fires `profile.changed` with `op`. |
| 3 | The hub uses a key the person stored server-wide (or for one app/env) to reach an app/env the person never chose, through a source attached to a profile the hook activates. | Closed in revision round 1: a parent-set source never uses a server-wide key (4.5), and the gate compares the account byte for byte, so a case variant of an app, env or path cannot reach a key through the case-insensitive Windows Credential Manager. The parent can only point a profile at an account the person logged in to themselves, whose names and error codes the person's own use already produces. |
| 3a | Enumeration oracle: the parent attaches many app/env pairs and reads `lastError` (`not_found` versus `unauthorized`), `remoteCount` and `remoteNames` back from the inventory after the hook fetched. | With the gate, an account without the person's login gives `no_key` and no request, so the codes say nothing about the server. For an account the person logged in to, the parent learns that account's names and codes: what the person's own key reaches, nothing more. |
| 3b | Hook and tray activations: a parent attaches a source to the machine-wide selected profile, so the next new terminal fetches without the person running `use`. | Accepted under the gate: the fetch uses only the key of exactly that account the person logged in to, and goes to that server only. The fetched values land in the person's shell, as they would for the person's own profile of that account; a parent that writes shell-run variables into the same profile could read them there, which is the existing `rw` trust (C10 note; stated in the `allow config` disclosure). `ENVMGR_HOOK_RESOLVE=off` turns hook fetching off for every source. |
| 4 | SSRF: the child fetches an internal URL (`http://127.0.0.1:...`, `https://10.0.0.5`) at activation. | Same as 1: a fetch needs the person's login record and key for exactly that account; the answer goes into the person's shell, never to the hub (names only, from the cache, after a successful fetch with the person's key). Nothing is fetched at attach or inventory time (4.3, 4.7). The http-only-for-loopback rule is the CLI's (`isLoopbackHost`: `localhost`, `*.localhost`, `127.0.0.0/8`, `::1`). |
| 5 | DNS rebinding of the configured host. | The hub cannot change the DNS of a name the person stored a key for, and for a name the hub controls there is no key (1). https verifies the certificate against the host name, so a rebind to another address fails TLS; plain http is allowed only for loopback names, as in the CLI (a `*.localhost` name that a system resolver sends to DNS is a pre-G CLI limit, unchanged, and needs a key the person stored for it). Redirects are never followed. |
| 6 | Very long or hostile fields (URL, app, env, names, codes). | Attach input: server at most 256 printable ASCII bytes without `|`, in normalized form, on hub and child; person-set servers that the CLI allowed beyond that are sent as `serverHidden` by the child, never as an invalid block; app/env: 128 by the segment rule; names: 128 bytes, 500 per profile, 2000 per inventory; codes and enums from closed lists; every hub check repeated on the child; an inventory block that fails is replaced by `invalid` (4.8); body caps unchanged (1 MiB API, inventory upload cap). No child text reaches the API, audit, webhooks or the hub log. |
| 7 | A value leaks through reveal, get, inventory or a log. | Reveal reads local values only (child) and the hub refuses remote-only names before TOTP; `get` carries the stored profile only; the inventory carries names, codes and times; the status file has no value; the agent log has no URL or name; tests plant marker values in the cache and the fake server and search every output (section 9). |
| 8 | The parent receives, sends or plants an API key. | No field anywhere carries one (`ConfigTarget` is exactly server/app/env, checked by reflection); `config login` is local only and reads the key from the person; the agent never reads the credential store. |
| 9 | A stolen panel session attaches a source. | TOTP re-check on attach (session only); the audit line names the server; `profile.changed` fires. A stolen token can only detach (narrowing, like delete). |
| 10 | Username enumeration or a lockout oracle (G1). | Same 401 text and counting for every wrong part, password hash always computed, constant-length comparison, one account lock whatever the typed name, the recovery-code hashes scanned for every request that carries a code (2.4). |
| 11 | Typed usernames (or passwords typed into the username field) reaching logs, audit or webhooks. | Never recorded; a wrong username is `(unknown)` (2.5). |
| 12 | The panel loading third-party code or fonts. | The Google Fonts links go (3.1); the embedded panel loads only from the hub. |

### 5.2 What stays as it is (master plan)

- The child dials the hub and opens no port; pairing unchanged.
- Secret references never reach the parent; a profile with references refuses attach and detach (secret guard) and shows locked.
- No remote command execution. G3 is the first operation that carries a URL; the master plan's rule "no arbitrary paths or URLs in any operation" is kept in its intent because the URL is inert until the person acts: it is stored as profile content, nothing is fetched when it arrives, and it is contacted only by an activation on the machine (the person's own commands, or the hook, `follow` and the tray for the selected profile) and only with the key the person stored for exactly that server, app and env with `config login` (decision G3-1). The master plan's line gains this exception explicitly (section 14).
- The child enforces every rule again; the hub is not trusted.

## 6. Storage

- **Hub:** `admin-creds.json` gains `username`; `inventory.json` holds the config blocks (validated); no new hub file.
- **Child:** profile files gain `sourceFromParent`; new status files beside the cache (`<home>/cache/config/<hash>.status.json`, 0600); the cache is unchanged.
- **Panel:** nothing stored in the browser beyond today (the username lives in memory with the CSRF token).

## 7. Errors and fixed texts (summary)

All new fixed texts live in one place per side: Go in `internal/remote/config_texts.go` (`ConfigErrorText(code)`; the child's own texts for these codes are the same strings, though only the hub's reach the API) and `internal/web/api_source.go` (the body texts); the panel copies them in `contentConfig.ts` and `contentPhaseG.ts`; a Go test and a panel test pin this exact list. Sections 4.4, 4.7 and 4.10 quote these texts and nothing else.

| Code | Status | Text |
|---|---|---|
| `not_granted` (hub mirror, `ErrAgentNoConfig`) | 403 | config-server sources were not allowed on this agent (run `envmgr agent allow config` on it) |
| `not_granted` (child answer) | 403 | the same text |
| (audit reason of `not_granted`) | - | config-server sources were not granted |
| `read_only` | 403 | agent was enrolled read-only; mutations are refused (the existing `ErrAgentReadOnly` text) |
| `source_local` | 409 | this profile's config-server source was set on the machine; the parent cannot replace it |
| `secret_profile` | 409 | (existing text) |
| `unknown_operation` | 409 | this machine runs an older envmgr; update envmgr on this machine |
| `invalid_request` | 409 | the machine refused the source as invalid; update envmgr on the machine or the parent so both check the same rules |
| `config_failed` | 502 | the machine could not change the profile; see the agent log there |
| `invalid_answer` | 502 | the machine sent an invalid answer |
| `not_found` | 404 | profile not found |
| `offline` | 409 | the machine is offline; nothing was sent |
| `timeout` | 504 | the machine did not answer in time; the change may have been applied there |
| (any other code) | 502 | the config-server source change failed on the machine; see the agent log there |
| `remote_variable` | 400 | this variable comes from the config server; its value stays on the machine |
| (body, in check order) | 400 | server, app and env are required / server must be at most 256 characters / server must use only printable ASCII characters (write an international host name in punycode) and no '\|' / server must be an https URL without user info, query or fragment (plain http only for localhost, *.localhost or a loopback IP) / app and env must be 1-128 letters, digits, '.', '_' or '-', starting with a letter or digit |
| login | 401 | invalid credentials (unchanged; every wrong part) |

## 8. Machine safety (every test and every work package)

- Never run a package manager, sudo, gopass, gpg or the built `envmgr` binary outside a test's own process; no downloads (no font files, no npm install beyond the existing lockfile).
- `t.TempDir()` as `ENVMGR_HOME`, `HOME`, `USERPROFILE`, and the XDG and `APPDATA`/`LOCALAPPDATA` folders; `ENVMGR_CONFIG_API_KEY` unset with `t.Setenv` in every resolve test that does not set it on purpose.
- The OS credential store is never touched: `configsrc`'s `keyringGet` is replaced in tests (as today), and the new `FindKeyScopedContext` and `FindAppKeyContext` go through the same seam; a test that would reach the real `keyring.Get` fails. The Windows case-folding of Credential Manager is simulated by a fake `keyringGet` that folds case; no test claims more than that fake proves.
- Config servers are `httptest` servers on `127.0.0.1:0` (http loopback is allowed by the URL rule); no other network.
- Panel tests run in jsdom; the theme test reads `../site/src/theme.ts` as a file and starts nothing.

## 9. Test groups

1. **G1 login.**
   - Wrong username, empty username, missing `username` key, wrong password, wrong TOTP, replayed TOTP, wrong recovery code: each 401 `{"error":"invalid credentials"}` byte-identical, each one `FailIP` and one `FailAccount(admin.AccountKey)` (a recording limiter), the 10th any-mix failure locks the account for every username.
   - The argon2id verify runs for a wrong username (a counting hook in a test seam).
   - Right username + password + TOTP: 200 with `username`; the session's `User`; audit `who` is the username for a write; `token:<name>` for a token.
   - Recovery login with the username works and consumes one code; with a wrong username it consumes none.
   - Recovery timing: with a counter on bcrypt comparisons, a request with a recovery code makes exactly `len(RecoveryCodes)` comparisons for a wrong username, a wrong password, both right with a wrong code, and both right with the right code; a TOTP request makes none.
   - `admin.login_failed` payload: `user` = the stored username for a wrong password or code, `(unknown)` for a wrong or missing username (the typed text appears nowhere: payload, delivery log, hub log, audit); lock refusals name the stored username; golden payload for the `admin` case unchanged.
   - One TOTP step per account: a code accepted by one login is refused for a second login and for a re-check in another session.
   - Migration: a creds file without `username` logs in as `admin`; an invalid stored username refuses with the fixed text; `ConsumeRecoveryCode` writes `username: "admin"` back; a pre-G decoder (a struct without the field) still reads the written file.
   - `admin init`: `--username` valid and invalid; the question with default, invalid answers retried 3 times; no terminal and no flag gives `admin`; the QR label `envmgr:<username>@<host>`.
   - Packages: a session's request still sends `requestedBy: "admin"` while its audit entry names the username.
2. **G2 panel layout (vitest).**
   - The wordmark renders `envmgr` and `.admin` with the primary colour on the span, is a link named "envmgr.admin" to `/machines`.
   - On `/machines/x`, `/profiles/y`, `/audit`, `/templates`, `/tokens`, `/webhooks`: exactly one nav link has `aria-current="page"`, it is the contained one, the other five are outlined; the nav landmark is named "Main".
   - The login form: Username, Password, TOTP Code fields with their `autocomplete` values; the recovery switch swaps the third field and clears it; submit disabled rules; the body sent carries `username`; 401 shows "Invalid credentials", 429 the locked text.
   - Recovery codes: `ab3d-ef9h-jk2m-np7q` typed as shown, `AB3D EF9H JK2M NP7Q` and `ab3def9hjk2mnp7q` all enable submit and send `ab3def9hjk2mnp7q`; a code with `i`, `l`, `o`, `0` or `1`, or of 15 characters, keeps submit disabled.
   - `theme.test.ts`: each checked token of 3.1 (and only those) appears in `../site/src/theme.ts`; `panel/index.html` contains no `http:` or `https:` URL.
   - The whole existing suite passes unchanged (accessibility names and fixed texts kept).
3. **G3 grant.**
   - `CapConfig` in `LocalCaps`, not in `ValidCaps`; `CreateInvite(..., "config")` fails; `Join`/`LoadBinding` refuse it in invite caps.
   - Hub without the mirror cap: attach and detach 403 `not_granted`, the fake child receives no job, no TOTP step spent.
   - Child without the allowance answers `not_granted` although the hub's `agents.json` holds the cap (hostile hub); a credential mismatch is refused.
   - `Allowance(CapConfig)` independent of dotfiles and packages.
   - Disclosure text printed, labels escaped; `deny config` leaves sources in place; panel removal needs TOTP and names five caps.
4. **G3 operations, hostile hub.**
   - `Job.Validate` for attach: every rejected server form (http to a non-loopback host, user info, query, fragment, trailing slash, uppercase scheme variant not normalized, space, control byte, non-ASCII, `|`, 257 bytes), the accepted loopback forms (`http://localhost:8080`, `http://cfg.localhost`, `http://127.0.0.2:9000`, `http://[::1]:9000`), app/env (empty, leading `.`, `/`, 129 characters), missing `config`; every other op refuses `config`; `TestOnlyConfigAttachCarriesAServer`; the nested-walk `TestJobArgsHasNoPathField` with its one allow-listed `config.server`.
   - A raw job built by a test (bypassing the hub) with each bad field is refused by the child with `invalid_request`.
   - Attach creates a missing profile marked `SourceFromParent` and `RemoteWritten`; over no source; over a parent-set source (changed, and unchanged when equal); over a person-set different source `source_local` with the profile byte-identical; over a person-set equal source OK unchanged; a profile with references `secret_profile`; read-only `read_only`; a store write failure `config_failed`; the answer's `keyState` `stored` with a login record for exactly that account and `missing` without one (and `missing` with only a server-wide login).
   - Attach and detach run the guard and the write under one store lock: a test holding the lock sees no write until it releases, and a concurrent local write cannot slip between the guard and the save.
   - Detach keeps vars and hosts, clears the mark; no source answers unchanged; missing profile not found.
   - **Detach-then-attach and delete-then-attach** over a person-set source with a stored server-wide key and a stored `$ENVMGR_CONFIG_API_KEY`: both sequences succeed (the accident guard is not a boundary), the profile ends parent-set, and its activation reads no credential-store entry and makes zero requests to the fake server unless a login record exists for exactly the new account.
   - No fetch and no credential-store read during attach, detach and inventory: the fake server counts zero requests, the keyring seam fails the test if called.
   - `put` keeps `SourceFromParent`; `get` never carries it; `parent pull` of a child answer carrying `sourceFromParent: true` saves a valid profile without source or mark.
5. **G3 activation and keys.**
   - Parent-set source with `$ENVMGR_CONFIG_API_KEY` set and no stored key: activation fails with the 4.5 text, the fake server counts zero requests, status `no_key`.
   - Parent-set source with only a server-wide key stored (with or without its login record): no key found, the keyring seam is asked for the app/env account at most (never the server-wide one), zero requests, status `no_key`.
   - Parent-set source with an app/env key stored but no login record (a key from before G): gate closed, the keyring seam is not called, zero requests.
   - Parent-set source after `config login <app>/<env> --server <url>`: fetched, cache and status written (`stored`, `app`, `login` kept).
   - Exact-account gate against case folding: with a fake `keyringGet` that folds case (as the Windows Credential Manager does), a login for `https://a.test|billing/dev` does not open the gate for a parent-set `Billing/dev`, `billing/DEV` or `https://a.test/X` source: zero keyring reads, zero requests.
   - `Account` is injective: a property test over generated valid (server, app, env) triples, server-wide ones included, finds no two with the same account string; `NormalizeServer` refuses a URL holding `|`.
   - Person-set source keeps today's order (env var, app/env key, server-wide key) and records the scope that answered (`env`, `app`, `server`); with only a `Key` or `KeyContext` hook, `Remote` records the fetch fields and leaves the key fields as they were.
   - The hook path: `selected.SyncContext` for a selected parent-set profile behaves exactly as `use` (gate closed: zero requests; gate open: one fetch); with `NoResolve` it still answers `ErrResolveOff`.
   - Status writes: a `config login` racing an activation's `RecordFetch` (the entry lock held by one while the other writes) never loses `KeySource: login`; an activation that cannot get the lock in 200 ms skips its record and the activation succeeds.
   - `profile add --force` locally clears the mark; then the env var and the server-wide key are used again. The wizard's `KeepSame` re-run over an equal parent-set source writes nothing, keeps the mark and prints the adoption hint.
   - Status mapping for every code (401, 403, 404, 400, 302, 500 with and without cache, refused connection, deadline, oversized body, no key, key store error); a cache fallback keeps `lastOkAt` and records `server_error`; an interrupted command records nothing.
   - `config login` notice when a parent-set source uses exactly that account; `config check` and `config detach` outputs and exit codes; `profile show` lines.
   - Source scan: `internal/remote` (non-test files) names no `FindKey`, `FindAppKey`, `keyring`, `.Fetch(`, `configsrc.Client` or `profileops`.
6. **G3 inventory and no values.**
   - The block from files: for a person-set source key state from the newer of app/env and server-wide status, `unknown` without status; for a parent-set source `stored` only with the login record of exactly its account, else `missing` (a server-wide entry never read); `noCache` without cache, names sorted and filtered, 500 and 2000 caps with `remoteNamesCut`.
   - Child-side bounds: a person-set server of 300 bytes and one with a Unicode host give `server: ""`, `serverHidden: true`, and the hub accepts the block (not `invalid`); a 129-byte remote name is left out, counted, and sets `remoteNamesCut`.
   - Marker values (`VALUE-CANARY-...`) in the cache, the fake server's answer and a local override: absent from the inventory JSON, the hub's `inventory.json`, every API answer (profiles, machine inventory, attach, detach), audit, webhook payloads and the hub and agent logs; reveal of a remote-only name 400 `remote_variable` before the TOTP step (the step is still unused after), and the child answers not found for it.
   - Hash: times within one hour do not change the hash; a new error code, key state or name does.
   - Hub sanitizer: each invalid field gives `{"invalid": true}` and a 204 upload (never 400); valid blocks pass byte-identical.
   - Older-hub fallback: a hub stub that refuses `config` with 400 makes the agent send without it and keep it off; a stub that also refuses the dotfiles detail makes it drop both (two retries at most).
   - Locked profiles: `remoteNames` empty in both profile routes and in `GET /api/v1/machines/{name}/inventory`, count kept.
7. **G3 API, events, audit.**
   - Coverage recorder: the two routes, `PUT` `scopeNever` `cache`, `DELETE` `profiles:write` `cache`.
   - Attach order: each refusal of steps 1-4 leaves the TOTP step unused and is audited (`error`) where the C10 rule says so; TOTP missing 400, wrong 401 with the session kept, replayed 401, lockout 429; CSRF 403; token 403 "not available to API tokens".
   - Detach with a `profiles:write` token 200; with `read`, `hosts:write`, `dotfiles:write`, `packages:request` and `webhooks:admin` tokens 403.
   - `checkConfigAnswer`: OK without `Config`, attach `keyState` outside `{stored, missing}`, detach with a `keyState`, `NotFound` on attach, a refusal without a code and one with a dotfiles code each become 502 `invalid_answer`; `Config` on a non-config answer is dropped.
   - `configChildRefusal`: every row of its table (status, code, fixed text, audit reason), with a child answer whose `Error` holds a canary text that appears in no API answer, audit entry, webhook payload or hub log; `ErrAgentNoConfig` through `hdlRelayErr` 403; an older child 409 `unknown_operation` (a mirror forced to hold `config`); 504 `timeout` audited as possibly applied.
   - `emitResultLocked`: a config refusal fires `operation.failed` with `ConfigErrorText(code)`, never the child's text.
   - Caps route: `POST /v1/agent/caps {"cap":"config"}` from a G child sets the mirror; the refusal text for an unknown cap names "dotfiles, packages or config".
   - `Idempotency-Key`: a replayed attach returns the stored answer with no second relay and no second TOTP check.
   - Events: `profile.changed` with `op` only when changed; none for an unchanged answer; `operation.failed` for a refusal; payloads of `put`/`delete`/`set`/`unset` byte-identical to golden files.
   - Audit: ops, `who`; for an attach with a 256-byte server and 128-byte app and env, `target` holds the whole server and `app` and `env` hold the whole names (nothing cut); detach has none of the three.
   - Loopback admin relay refuses `config.*`.
8. **G3 panel (vitest).**
   - Badge and "set by parent" chip (also on the machine Profiles tab, from `InventoryProfile.config`); source card rows and every key-state text (both `missing` texts, by `setBy`) and error-code text; `serverHidden` text; `invalid` block text.
   - Two variable tables; "overridden locally"; no Reveal or Set on remote rows; `noCache` text; cut footer; locked profile shows neither.
   - Attach dialog: client checks with the fixed texts in the server's check order, the no-fetch sentence, TOTP field, 401 stays, 429, each 403, 409 and 502 code; detach dialog.
   - Banners in order: offline, update (below `MIN_CONFIG_VERSION`, unknown version, or `unknown_operation`), not allowed with the command, read-only, locked; a machine below `MIN_CONFIG_VERSION` without the grant shows the update banner and never the `agent allow config` text, also after a 403 `not_granted` answer.
   - The audit page lists both new ops and shows `app/env on <server>` for an attach; the grant removal list includes `config`.

## 10. Work split

**Contracts first (commit C0, by the integrator, before any work package starts):**
- `internal/admin`: `DefaultUsername`, `AccountKey`, `ValidateUsername` (complete: it is the rule), `AdminCreds.Username`, `Session.User`, `CreateFor`, `CreateWithTOTPStepFor` (complete, with the old methods as wrappers), the signature `InitCreds(dir, username, password)` with its one caller adapted to pass `DefaultUsername`, `GenerateQRURI(label, secret)` with its caller passing today's label, the signature `ScanRecoveryCodes(creds *AdminCreds, code string) bool` (stub `false`).
- `internal/profile/store.go`: `SourceFromParent` and its `Validate` rule; new `internal/profile/source_mark.go`: `AttachSource` and `DetachSource` (complete: they are the mark rule).
- `internal/configsrc/status.go`: the `Status` type, the key-state, scope and `KeySourceLogin` constants, `ErrorCodes`, signatures of `ErrorCode`, `RecordKey`, `RecordFetch`, `ReadStatus`, `ReadServerStatus`, `LoginRecorded` (stub `false`); `internal/configsrc/keys.go`: signatures of `FindKeyScopedContext` and `FindAppKeyContext` (stubs answer `ErrNoKey`; bodies `panic("C0")` are not allowed); `internal/configsrc/target.go`: the `|` refusal in `NormalizeServer` (complete: it is the injectivity rule).
- `internal/resolve/resolve.go`: the `KeyScopedContext` and `AppKeyContext` fields (not yet consulted).
- `internal/remote/ops.go`: `CapConfig` in `LocalCaps`; `OpConfigAttach`, `OpConfigDetach`; `ConfigTarget`; `JobArgs.Config` and `argNames`; the complete `Validate` rules of 4.7 (they are the contract), and `ExecuteJobContext` answering `CodeInvalidRequest` for a config job that fails them; `Result.Config`, `ConfigResult`; `CodeSourceLocal`, `CodeInvalidRequest`, `CodeConfigFailed`; `IsConfig`; `Mutates`; `putProfile` keeping the mark and `executeGet` clearing it; the `ExecuteJobContext` branch to `executeConfig` (stub answering "unknown operation").
- `internal/remote/dotfiles_contracts_test.go` and `packages_contracts_test.go`: the nested walk with the one `config.server` allow-list entry (4.7).
- `internal/remote/config_validate.go`: `checkConfigAnswer` (complete: it is the answer contract) and its table test; `internal/remote/config_texts.go`: `ConfigErrorText` with the whole section 7 table (complete).
- `internal/remote/inventory.go`: `InventoryConfig` (with `ServerHidden`), `InventoryProfile.Config`, `MaxRemoteNames`, the hash rule of 4.3 (times cut to the hour).
- `internal/remote/hub.go`: `ErrAgentNoConfig`, the `grantRefusal` line, the loopback refusal of `config.*`, the caps route refusal text (4.4), and in `Hub.result` the `case job.IsConfig(): res, invalid = checkConfigAnswer(job, res)` branch plus `res.Config = nil` in the `default` branch (and for packages jobs).
- `internal/remote/hub_events.go`: the `IsConfig()` branch of `emitResultLocked` (4.7: `operation.failed` with `ConfigErrorText`, `profile.changed` with `op` when changed).
- `internal/web/handler.go`: the two `apiRouteRules` entries and one `registerConfigRest(routes, h)` call; `internal/web/api_source.go`: stub handlers answering 501 through the `routeRegistrar`, and the `configChildRefusal` table (complete: it is the status contract); `internal/web/audit.go`: the `relayAuditMessage` line for `ErrAgentNoConfig` and the `auditEntry` fields `App`, `Env`; `internal/web/api_writes.go`: the `hdlRelayErr` case.
- `panel/src/api/types.ts` (`LoginRequest.username`, `LoginResponse.username`, `InventoryConfig` with `serverHidden`, `InventoryProfile.config` (the machine Profiles tab reads it), `ProfileSummary.config`, `ProfileInstance.config`, `AuditEntry.app`, `AuditEntry.env`) and `panel/src/api/phaseG.ts` (types, `MIN_CONFIG_VERSION = '1.0.0-beta.8'`).

**Exclusive ownership after C0:**

| WP | Owns (only this WP edits) | Depends on |
|---|---|---|
| Integrator | C0; the C0 files above for their C0 parts only; `CHANGELOG.md`; merge order; the final run; the GS9 reviews | none for C0; all for the final run |
| `wp-auth` (G1, Go) | `internal/admin/creds.go` (incl. `ScanRecoveryCodes` body), `totp.go` (label), `session.go`, `lockout.go` (comments only), their tests; `internal/web/api_login.go`, `actor.go`, `audit.go` (the `record` default and its test, not the C0 lines), the login and actor tests; `commands/envmgr/parent/admin.go` and its test | C0 |
| `wp-layout` (G2, panel) | `panel/index.html`, `panel/src/theme.ts`, `theme.test.ts`, `components/layout/Shell.tsx`, `pages/Login.tsx`, `hooks/AuthContext.tsx` (username in memory), `contentPhaseG.ts`, their tests | C0 |
| `wp-cfglocal` (G3, child-local) | `internal/configsrc/status.go` (bodies, the entry lock), `errcode.go`, `keys.go` (`FindKeyScopedContext`, `FindAppKeyContext` bodies, `storedKey` scope), their tests (the case-folding fake, the `Account` property test); `internal/resolve/resolve.go` (the parent-set rule with the gate, the hooks, status recording) and tests; `internal/selected` tests for the hook path (no non-test change); `internal/profileops/source.go` (`SetSource` via `AttachSource(src, false)` on writes, `KeepSame` keeping the mark, `ClearSource`) and tests; `internal/setup/steps/profiles_op.go` (the `KeepSame` adoption hint only) and its test; `commands/envmgr/config/*` (`check`, `detach`, the login and logout status with `KeySourceLogin`, the notice); `commands/envmgr/profile/show/*` (the source line) | C0 |
| `wp-child` (G3, agent) | `internal/remote/config_exec.go` (inside `underSecretGuard`, through `profile.Locked` and the C0 helpers), `inventory_config.go` (the block, the parent-set key state, the child-side bounds), `inventory.go` (calling the block, not the C0 types), `agent.go` (`omitConfig`, `withoutConfig`, the two-step fallback, the log line), their tests; `commands/envmgr/agent/allow.go` (the `config` disclosure only) | C0; `wp-cfglocal` for the status reader bodies |
| `wp-hub` (G3, hub and API) | `internal/remote/hub_inventory_config.go` (`sanitizeInventoryConfig` and its two call sites in `hub.go`'s upload and result paths, edited only there), its tests and the `checkConfigAnswer`/`emitResultLocked` end-to-end tests; `internal/web/api_source.go` (handler bodies; the C0 `configChildRefusal` table stays as written), `api_profiles.go` (config block, locked names, reveal refusal), `api_machines.go` (`redactLockedConfig` in `getMachineInventory`), `api_grants.go` (`removableCaps`, text), their tests; `commands/envmgr/parent/inventory.go` and `display.go` (a config line per profile in the human output); `commands/envmgr/parent/ops.go` (`childProfile` resetting `SourceFromParent` only) and its test | C0; `wp-child` for end-to-end tests |
| `wp-panel` (G3, panel) | `panel/src/api/phaseG.ts` (calls), `hooks/useConfigSource.ts`, `contentConfig.ts`, `components/config/*`, `pages/Profiles.tsx`, `pages/ProfileDetail.tsx`, `pages/MachineDetail.tsx`, `pages/Audit.tsx` (Details for the attach op only), `contentPhaseC.ts` (audit op list only), their tests | C0; `wp-layout` merged first (shared look) |
| `wp-docs` (GS8) | the files of section 13, `.claude/plans/admin-panel-progress.md` | all |

**Parallelism and merge:** `wp-auth`, `wp-layout`, `wp-cfglocal` start at C0 in parallel; `wp-child` starts at C0 and finishes after `wp-cfglocal`; `wp-hub` after `wp-child` for its end-to-end tests; `wp-panel` starts at C0 against fixtures and rebases on `wp-layout`. `wp-docs` drafts in parallel and closes last. Merge order: `wp-auth`, `wp-layout`, `wp-cfglocal`, `wp-child`, `wp-hub`, `wp-panel`, `wp-docs`, then the GS9 reviews (`/code-review`, `/security-review`), then GS10.

**Acceptance commands.** On Windows (Windows PowerShell 5.1), prefix each Go command with the gopass PATH strip of agent-prompt section 12 and `$env:GOTOOLCHAIN='local'; $env:GOFLAGS='-buildvcs=false'; $env:GOPROXY='off'`:
- `go vet ./...`
- `go test -buildvcs=false -count=1 ./internal/admin/ ./internal/web/ ./internal/webhooks/ ./internal/remote/ ./internal/configsrc/ ./internal/resolve/ ./internal/profile/ ./internal/profileops/ ./internal/selected/ ./internal/setup/steps/ ./commands/envmgr/config/ ./commands/envmgr/profile/... ./commands/envmgr/parent/ ./commands/envmgr/agent/`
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
- **G1-8. Every login request that carries a recovery code scans all stored recovery hashes, whichever part was wrong (`ScanRecoveryCodes`).** Why: without it the bcrypt work tells "username and password right" from "wrong", which is the enumeration G1 must not open. Rejected: leaving it as a recorded limit (revision round 1; cost: up to ten bcrypt comparisons per failed recovery attempt, bounded by the lockout).

**G2**
- **G2-1. The panel copies the site's dark tokens; a panel test reads `site/src/theme.ts` and fails on drift.** Why: no shared package (separate builds, the panel is embedded in Go), yet one source of truth stays checked. Rejected: a shared workspace package; importing across folders.
- **G2-2. No Google Fonts request; JetBrains Mono only when installed locally, else the system monospace.** Why: an admin panel on a LAN must not tell a third party when and where it is used, must work offline, and can later get a strict CSP. Rejected: committing font files in G (needs a download now and a licence file; a later step can add them); `@fontsource` (a new npm package).
- **G2-3. Active nav pill = contained primary, inactive = outlined with the divider colour; Logout is a text button outside the nav; nav labels title case.** Why: the owner's description; Logout is an action, not a page. Rejected: arcade's text/outlined pair (the owner asked for outlined pills with the current one filled).
- **G2-4. Dark only, no scheme switch.** Why: no icon package in the panel and none may be added; the panel is a dark-first tool screen. Rejected: a text-only switch (a light scheme would need its own contrast review of every status colour).
- **G2-5. Content width 1100.** Why: six pills, the wordmark and the account area fit on one line at desktop widths, as on the site. Rejected: keeping 960 (wraps the nav).

**G3**
- **G3-1. A parent-set source uses only the key of exactly its server, app and env, and only after the person's own `config login` recorded that account (the exact-account gate); never `$ENVMGR_CONFIG_API_KEY`, never a server-wide key; no fetch at attach or inventory; a fetch on every activation on the machine (hook, `follow` and tray included) once the gate is open.** Why: this is what makes the first URL-carrying operation safe (section 5): the parent can point a profile only at an account the person logged in to, so it cannot use the person's credential for an app/env the person never chose (the server-wide key repoint and the error-code oracle of revision round 1), and the byte-exact gate closes the case-insensitive Windows credential lookup. Rejected: allowing the server-wide key (reviewers showed it lets the parent pick any app/env through the hook and read back error codes and names); allowing the environment key (it is not keyed by server); treating parent-set sources as `NoResolve` in the hook until the person runs `use` (also valid, but it changes the hook's behaviour per source and still left the server-wide key open; the key rule closes both); restricting attach to accounts that already have a key (the owner wants attach to work before the key exists).
- **G3-12. The wizard's `KeepSame` over an equal parent-set source keeps the mark and writes nothing; it prints how to adopt the source.** Why: adopting turns on the environment key and the server-wide key for that source, which must be an explicit command naming the source, never a side effect of a re-run with `--yes`. Rejected: `KeepSame` adopting (silent widening).
- **G3-13. Keys stored before G are not used for parent-set sources until the person runs `config login` again for exactly that account.** Why: the gate needs the login record, and a pre-G key has none; person-set sources are unaffected. Rejected: treating a key found in the credential store as enough (the Windows case folding would let a case variant through).
- **G3-2. A new child-local allowance `config` guards attach and detach; the `rw` role is needed too.** Why: a URL from the network is a new kind of power, the master plan says a panel can never widen what a machine accepts, and existing `rw` children agreed to D21's "the parent can never set a source". Rejected: the existing profiles write role alone (would widen every existing binding silently).
- **G3-3. A parent cannot replace in one step a source the person set (`source_local`), but can detach any source; `source_local` is an accident guard, not a security boundary.** Why: it stops a panel admin from overwriting the person's source by mistake; detach (or delete) then attach still reaches a repoint, and what protects the person then is the mark and the key rule of G3-1 (the repointed source reaches only an account the person logged in to), plus the audit entry and `profile.changed`. Detach needs no more than `delete`, which the same grant and role already allow. Rejected: replacing any source in one step (no guard against mistakes); detaching only parent-set ones (no gain while `delete` exists); TOTP and session for detaching a person-set source (no gain while `delete` with a `profiles:write` token exists); a child-side tombstone refusing a parent attach after the parent removed the person's source (more child state for no protection the key rule does not already give).
- **G3-4. Attach re-asks TOTP and is session only; detach needs no TOTP and takes `profiles:write`.** Why: attach introduces a URL (the conservative D/E/F pattern for actions that widen), detach only narrows. Rejected: tokens attaching (no token reaches a TOTP-gated action); TOTP on detach.
- **G3-5. The agent never reads the OS credential store and never fetches; key state and fetch results come from status files the person's own commands write.** Why: a background credential-store read can show an unlock dialog, and the owner asked for no network at inventory time. Consequence: a parent-set source's key state is known from one file (the gate: `stored` or `missing`) right after an attach; a person-set source without a status file shows `unknown` ("not checked on the machine yet") until the person runs `config check`, `config login` or activates (open question 1).
- **G3-6. Remote names come from the offline cache, under the inventory grant; values never.** Why: names are what the inventory already shares for local variables; the cache is the only local record of them. Rejected: names only while the `config` allowance is held (the panel would show a source without its names on machines that never allow attach).
- **G3-7. No new webhook event: `profile.changed` with `op: config.attach|config.detach`; no server, app or env in payloads.** Why: it is a profile change; existing payloads stay byte-identical. Rejected: a `profile.source_changed` event.
- **G3-8. No `envmgr parent config` CLI and no loopback relay for `config.*`.** Why: the TOTP gate on attach has no side door (F decision 27's reasoning). Rejected: CLI parity.
- **G3-9. The hub replaces an invalid inventory block by `{"invalid": true}` instead of refusing the upload.** Why: a 400 would make a G agent drop the block as if the hub were older. Rejected: refusing the upload.
- **G3-10. Two small local commands, `config check` and `config detach`, and the parent mark in `profile show`.** Why: the person must be able to fill the panel's view and undo a parent's attach without editing JSON. Rejected: leaving `profile add --force` and file edits as the only ways.
- **G3-11. The audit entry of an attach names server (`target`), app and env (two new fields), none of them cut.** Why: where a machine was pointed is what the admin will want to find later; the URL is not a value (no user info, query or fragment is allowed in it); one combined `target` of up to about 530 bytes would be cut at 256 and hide app and env. Rejected: names-only target without the URL; one combined field.
- **G3-14. Remote names of a locked profile are hidden in every route that serves the block, the machine inventory route included (`redactLockedConfig`).** Why: one rule for the new block wherever it appears. The `varNames` that route already served raw are left as before G (out of scope, recorded).

## 12. Open questions for the owner

1. **Key state of a person-set source without a status file:** the panel shows "not checked on the machine yet" (`unknown`) until the person runs `envmgr config check <profile>`, `config login` or activates the profile, because the agent never reads the credential store (G3-5). (A parent-set source always has a known state from its login record.) Accept that, or let the agent read the credential store once (silent on Windows and macOS; on a Linux desktop a locked keyring may show an unlock dialog)? Recommendation: accept.
2. **Attach for automation:** attach is session plus TOTP only (G3-4). Should an API token be able to attach (for example under `profiles:write`, or a new `config:write` scope) without TOTP? Recommendation: no, as for hosts apply and dotfiles link.
3. **Fonts:** the panel stops loading JetBrains Mono from Google (G2-2) and uses it only when installed on the admin's machine. Should a later step commit the font files (OFL licence) into `panel/` so every browser shows it? Recommendation: yes, in a later small change, not in G.

## 13. Docs to update (GS8)

`.claude/docs/admin-panel.md` (login with username, layout, config-server profiles, routes, codes, audit ops, limits: the downgrade limit, names after activation, `source_local` as an accident guard, hook activations of a parent-set selected profile, pre-G keys needing a new `config login` for parent-set sources, the machine inventory route's pre-G `varNames`), `.claude/docs/config-server.md` (parent-set sources, the key rule, status files, `config check`, `config detach`, the panel), `.claude/docs/remote.md` (the `config` allowance, the two ops, the inventory block, the threat model rows), `.claude/docs/profiles.md` (`sourceFromParent`), `.claude/instructions/connect-a-child.md` (`agent allow config`), `.claude/instructions/config-server.md` (the new commands), `.claude/instructions/admin-tokens-webhooks.md` (`profile.changed` with `op`, `admin.login_failed` user values, the two routes and their scopes), the admin init instruction (username), `.claude/instructions/cut-a-release.md` (`MIN_CONFIG_VERSION`), `.claude/docs/site.md` (the panel copies the site's dark tokens; the drift test), `README.md`, `CHANGELOG.md` (by the integrator), both indexes when files are added, the status line and phase G section of `.claude/plans/admin-panel.md`, and the "Current state" of `.claude/CLAUDE.md`.

## 14. Change to the master plan

Made in the same commit as this note (`.claude/plans/admin-panel.md`):
- "Owner answers", **Login:** "admin username, password plus TOTP (username added in phase G)".
- "What stays as it is", the URL line gains: "Phase G's `config.attach` is the one exception for URLs: the URL is stored as profile content, nothing is fetched when it arrives, and it is contacted only by an activation on the machine (the person's commands, or the prompt hook, `follow` and the tray for the selected profile) and only with the key the person stored for exactly that server, app and env with `config login`; never the environment key or a server-wide key (phase G note, sections 4.5 and 5)."
- "Authentication and authorization": `admin init` creates the admin **with a username**; the TOTP re-check list gains "config-server source attach".
- "Machine grants": new capabilities gain `config` (phase G); the add rule names `envmgr agent allow dotfiles|packages|config`.
- "Features, 1. Inventory": the profiles line gains "the config-server source (server, app, env, set by the machine or the parent), its key state (never the key), last fetch and cache times, last error code and remote variable names (from the child's offline cache)".
- The phase G section (7) and its table row, and "Owner decisions of 2026-12-09"; the phase G section states the exact-account rule instead of "exactly that URL".
