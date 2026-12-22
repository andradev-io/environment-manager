# Use API tokens and outgoing webhooks on the parent hub

Phase D of the admin panel as fixed on branch `phase-d` (not merged or released yet; on `main`, `envmgr parent token` and `envmgr parent webhook` are not attached and do not run): API tokens with scopes let automation call `/api/v1` without a browser session, and signed webhooks push hub events to a receiver you run. Reference (routes, status codes, limits): `.claude/docs/admin-panel.md`.

## Before you start

- Run every command on the parent machine.
- `envmgr parent token` and `envmgr parent webhook` do not talk to the hub: they read and write the store of the **current** `ENVMGR_HOME` (`$ENVMGR_HOME/parent/tokens.json` and `subscriptions.json`; without the variable, the default home in your user config directory). A running hub reads the files of its own home (tokens on every request, subscriptions for every event). Run the CLI with the same `ENVMGR_HOME` as `parent serve`, or the token is unknown to that hub (401) and the subscription never fires.
- Secrets go to stdout alone and every message to stderr, so capture stdout and nothing else.

## Create an API token

1. On the command line:

   ```sh
   TOKEN=$(envmgr parent token create --name ci --scope read --expires 90d)
   ```

   PowerShell: `$TOKEN = envmgr parent token create --name ci --scope read --expires 90d`.

   - stderr shows `token "ci" created (prefix envmgr_xxxxx, scopes read, expires ...)` and a reminder that the token is shown only once. Only its bcrypt hash is kept.
   - `--name`: 1 to 64 characters, the first a letter or digit, the rest letters, digits, `.`, `_` or `-`.
   - `--scope` repeats: `read`, `profiles:write`, `hosts:write`, `webhooks:admin`. `dotfiles:write` (phase E, branch `phase-e`, not merged) lets the token run a machine's dotfiles status, plan, pull and unlink (`.claude/docs/admin-panel.md`, "Dotfiles (phase E)"); a link is never open to a token, and the machine must still allow dotfiles control itself. In link mode a pull changes what every linked file shows at once, so give this scope only to callers you trust that far. A dotfiles 504 `not_delivered` changed nothing; a 504 `timeout` or `stopped` (also a pull that ran but whose state could not be read afterwards, answered without a result) may have: run status before you retry. `packages:request` (phase F, branch `phase-f`, not merged) lets the token read a machine's package options, create a request and cancel one; a token's create is a held draft that reaches no machine until an admin sends it from the panel with a TOTP re-check, and a token never sends `totpCode` (400). The machine must still allow package requests itself, and nothing installs until a person there approves (`remote-package-requests.md`).
   - `--expires` is required: a day count from `1d` to `366d` (`30d`, `90d`, `365d`), or a date `YYYY-MM-DD`, valid through that whole day in UTC and at most 366 days ahead. Tokens always expire.
   - At most 20 active tokens; a name already used by an active token is refused.
2. Or from the panel's Tokens screen (it asks for your current TOTP code and shows the token once with a Copy button). Through the API this is `POST /api/v1/tokens` `{"name","scopes","expires","totp"}` with the session cookie and CSRF header; tokens cannot create tokens. A TOTP code is accepted once for the admin account: a code you just used to log in or for another check, in any session, is refused (401 `invalid TOTP code`); wait for the next one.
3. Store the token in your secret store right away. It cannot be shown again; if it is lost, revoke it and create a new one.

## Pick the scopes

| Scope | Allows |
| --- | --- |
| `read` | every `GET` except the webhook and token routes: machines, inventory, profile names, the audit log, tags, template names |
| `profiles:write` | profile put, set, unset and delete on one machine (on branch `phase-g` also detaching a profile's config-server source, `DELETE .../profiles/{profile}/source`), **and** fan-out (`/api/v1/fanout/use`, `unset`, `delete`, `push-template`) to every machine with a tag. Names starting with `ENVMGR_` and values with a NUL byte are refused (400). |
| `hosts:write` | add and remove hosts entries, enable and disable a user group (the machine also needs the `hosts` grant). Critical names (`localhost`, `broadcasthost`, `ip6-*`, ...) and profile groups (`profile:<name>`) are refused (400): a profile's hosts change only through apply and unapply, which no token can call. |
| `webhooks:admin` | list, create and delete subscriptions, list deliveries, resend |

No token, whatever its scopes, can log in, reveal a value, apply or unapply hosts, attach a config-server source (phase G), remove a grant, change tags, create, change or delete templates, or manage tokens: those answer 403 `not available to API tokens`. Give a token only the scopes its job needs; a `profiles:write` token can change every tagged machine at once.

## Call the API with a token

```http
GET /api/v1/machines HTTP/1.1
Host: 127.0.0.1:7780
Authorization: Bearer envmgr_<64 hex characters>
```

- No session cookie and no CSRF header are needed.
- Trust the hub's certificate (`$ENVMGR_HOME/parent/server.crt` unless `parent serve` got `--web-cert`; `parent serve` prints its fingerprint). Do not switch certificate checks off for a request that carries a token.
- Bodies are JSON, at most 1 MiB, without unknown fields.

To retry a write safely, send an `Idempotency-Key` (1 to 255 visible ASCII characters) with it:

```http
POST /api/v1/machines/laptop/profiles/dev/set HTTP/1.1
Authorization: Bearer envmgr_<64 hex characters>
Idempotency-Key: deploy-42-laptop-dev-API_URL
Content-Type: application/json

{"variable":"API_URL","value":"<value>"}
```

- Use a new key for every distinct request. A key is bound to the method, the path with its query and the body: reusing it for another request is 409.
- A repeat of a request that succeeded (2xx) within 24 h gets the stored answer with `Idempotency-Replayed: true`; the change is not applied again.
- A failed request (409 offline, 504, 500, ...) is not stored: retrying with the same key runs it again. A 504 `agent did not answer in time; the change may have been applied` means the machine was handed the change and did not answer: read the profile before you retry.
- A fan-out that runs answers 200 with one result per machine (an invalid body or tag 400; tags that cannot be read 500). When no machine took the change (none matched, or all were skipped or failed), the answer is not stored and a retry with the same key runs again; when at least one did, the answer is stored, so retry the failed machines with a new key or a single-machine write.
- A set or a fan-out `use` needs a `value`: a missing or `null` value is 400 `value is required` (`""` is a value).
- The keys live in the hub's memory: after a hub restart a retried write applies again.

## List and revoke tokens

```sh
envmgr parent token list [--json]
envmgr parent token revoke <name>
```

The listing shows name, prefix, scopes, created, expires and last used (updated at most once a minute), never the token. A revoked token is refused from its next request on. Revoke tokens that are no longer used.

## Add a webhook subscription

1. On the command line:

   ```sh
   SECRET=$(envmgr parent webhook add --name audit --url https://receiver.example.internal/hook --event machine.online --event profile.changed)
   ```

   PowerShell: `$SECRET = envmgr parent webhook add --name audit --url https://receiver.example.internal/hook --event machine.online --event profile.changed`.

   - stderr shows `subscription "audit" created (events ...; id wh-...)`; keep the id for `remove` and `deliveries`.
   - `--event` repeats and takes literal names only (no `*`): `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `operation.failed`, `admin.login_failed`, `admin.created` (phase G), `dotfiles.changed`, `packages.requested`, `packages.approved`, `packages.finished`, `packages.failed`. On `main` and `phase-e` the four `packages.*` events are accepted but nothing emits them; on branch `phase-f` they are emitted and no event is reserved, so the reserved part and note below do not appear there. `envmgr parent webhook add --help` lists every name on the `--event` line: the emitted ones, then the reserved ones after `; not emitted yet:`. Without `--event` the command fails with `at least one --event is required (valid: ...)`, naming every event the same way. A reserved event can be subscribed; `add` then prints `note: <events> is not emitted yet (reserved for a later phase); the subscription receives nothing for it until then` on stderr (`are` and `them` for more than one).
   - The URL must be `https`, or plain `http` only to `localhost`, `*.localhost`, `127.0.0.0/8` or `::1`, without a user or password in it. Redirects are never followed.
   - At most 20 subscriptions; names follow the token name rule.
   - From the panel's Webhooks screen or `POST /api/v1/webhooks/subscriptions` (scope `webhooks:admin`) the answer is 201 with the secret. A request without events (`events` left out, `null` or `[]`) is 400 `webhooks: at least one event is required (valid: ...)`, naming every event the same way (the reserved ones after `; not emitted yet:`). The API accepts a reserved event without a note.
2. Store the signing secret: it is shown once and never served back (the hub keeps it in clear in `subscriptions.json` to sign).
3. A running hub picks the subscription up with the next event; no restart is needed.

What a receiver gets: `POST`, `Content-Type: application/json`, `User-Agent: envmgr-webhooks`, the header `X-Envmgr-Signature: t=<unix>,v1=<hex>` and a JSON body with only the keys `event`, `ts`, `machine`, `op`, `profile`, `variable`, `error`, `user`, `ip` (empty ones left out), for example `{"event":"profile.changed","ts":"2026-12-09T12:00:00Z","machine":"laptop","profile":"dev","variable":"API_URL"}`. Never a value or a secret reference; but `operation.failed` carries the child's error text (for a dotfiles job, and on branch `phase-g` for a config-server source change, the hub's fixed text for its code instead), `admin.login_failed` the client IP and as `user` the stored username when the typed one matched, else `(unknown)` (the username since phase G), and `admin.created` (phase G: the first-run setup page created the admin) `user` and `ip`. On branch `phase-g` a `profile.changed` for a config-server source attach or detach carries `op` (`config.attach` or `config.detach`) and never the server, app or env. `dotfiles.changed` carries only `machine` and `op` (`dotfiles.pull`, `dotfiles.link` or `dotfiles.unlink`). On branch `phase-f` two keys follow `ip`: `request` and `state`; a `packages.*` event carries `machine`, `request`, `state` and, for `packages.failed`, the fixed text of its state and reason as `error`, never a group or package name. Field details: `.claude/docs/admin-panel.md`, "Webhooks".

## Verify deliveries in the receiver

The signature is the hex HMAC-SHA256 of the decimal `t`, a `.` and the raw body, keyed with the secret **as printed** (the 64 hex characters as text, not hex-decoded). Verify against the raw body bytes as received, before any JSON decoding, and answer 2xx only for a good signature. This receiver mirrors `webhooks.VerifySignature` (`internal/webhooks/sign.go`):

```go
package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// verify checks an X-Envmgr-Signature header ("t=<unix>,v1=<hex>") for body.
func verify(secret, header string, body []byte, now time.Time) error {
	var t int64
	var sig string
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return errors.New("malformed signature header")
		}
		switch k {
		case "t":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return errors.New("malformed signature timestamp")
			}
			t = n
		case "v1":
			sig = v
		}
	}
	if t == 0 || sig == "" {
		return errors.New("malformed signature header")
	}
	if d := now.Sub(time.Unix(t, 0)); d > 5*time.Minute || d < -5*time.Minute {
		return errors.New("stale signature timestamp")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", t)
	mac.Write(body)
	if !hmac.Equal([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil)))) {
		return errors.New("signature mismatch")
	}
	return nil
}

func main() {
	secret := os.Getenv("WEBHOOK_SECRET")
	http.HandleFunc("/hook", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "unreadable body", http.StatusBadRequest)
			return
		}
		if err := verify(secret, r.Header.Get("X-Envmgr-Signature"), body, time.Now()); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		fmt.Printf("%s\n", body)
		w.WriteHeader(http.StatusNoContent)
	})
	fmt.Println(http.ListenAndServe("127.0.0.1:9999", nil))
}
```

The 5-minute window refuses replays; keep the receiver's clock in sync. A resend carries the original body (same `ts`) under a fresh `t`.

## Inspect and resend deliveries

```sh
envmgr parent webhook list [--json]
envmgr parent webhook remove <id>
envmgr parent webhook deliveries <subscription-id> [--json]
```

- `deliveries` lists one line per attempt, newest first: status `pending` (with the next retry time), `delivered` or `failed`, the HTTP status, and a short reason (`HTTP 500`, `timeout`, `connection refused`, `redirect refused`, ...).
- Failed attempts are retried after 10 s, 20 s, 40 s, ... up to 5 minutes apart, until 24 h after the first attempt; then the delivery is `failed`. A 3xx answer or a URL the rules refuse fails at once, without retries.
- To send a delivery again, use "Send again" on the panel's Webhooks screen (offered for delivered and failed deliveries) or `POST /api/v1/webhooks/deliveries/{id}/resend` (scope `webhooks:admin`). It answers 202 `{"deliveryId":"dl-..."}`: a new delivery with `resendOf` set to the old id and the full retry policy. There is no CLI resend.
- `remove` stops the subscription's waiting retries before their next attempt (recorded `failed`, `subscription removed`); an attempt already on the wire may still land.

## Try it safely

Use a throwaway home, the **same one in every terminal**. A terminal without it runs the CLI against your real store: a token created there is real, and the trial hub refuses it.

The trial hub listens on ports 17777 and 17780. On the default ports (7777 and 7780) a running real hub keeps them, the trial hub fails to start, and a browser pointed at `https://127.0.0.1:7780` reaches the real hub: a wrong password there counts toward the real admin's login lockout and fires your real `admin.login_failed` webhooks.

The panel screens need a binary built after `make panel` (`.claude/instructions/admin-panel-build.md`); a plain `make build` or `go build` serves a placeholder page without a login form. The steps below do not need the panel: they use `curl`, which checks the trial hub's own certificate (`$ENVMGR_HOME/parent/server.crt`).

1. Terminal 1, create the home and start a hub on it:

   ```sh
   export ENVMGR_HOME="$(mktemp -d)"
   echo "$ENVMGR_HOME"            # note this path
   envmgr parent admin init       # needed: without an admin the API answers 503
   envmgr parent serve --addr 127.0.0.1:17777 --web --web-addr 127.0.0.1:17780   # keeps running
   ```

   Since phase G (branch `phase-g`) a hub without an admin answers every API route 503 `admin setup required` and `parent token create` refuses (`no admin exists yet; ...`), so create the admin first (`admin-init.md`; the setup page works too).

   PowerShell:

   ```powershell
   $env:ENVMGR_HOME = Join-Path $env:TEMP ("envmgr-try-" + [guid]::NewGuid())
   New-Item -ItemType Directory $env:ENVMGR_HOME | Out-Null
   $env:ENVMGR_HOME               # note this path
   envmgr parent admin init       # needed: without an admin the API answers 503
   envmgr parent serve --addr 127.0.0.1:17777 --web --web-addr 127.0.0.1:17780
   ```

2. Terminal 2, a loopback receiver (the Go program above saved as `receiver.go`):

   ```sh
   export ENVMGR_HOME=<the path from terminal 1>
   export WEBHOOK_SECRET="$(envmgr parent webhook add --name try --url http://127.0.0.1:9999/hook --event admin.login_failed)"
   go run receiver.go
   ```

   PowerShell: `$env:ENVMGR_HOME = "<the path from terminal 1>"`, then `$env:WEBHOOK_SECRET = envmgr parent webhook add --name try --url http://127.0.0.1:9999/hook --event admin.login_failed`, then `go run receiver.go`.

3. Terminal 3, a failed login on the trial hub:

   ```sh
   export ENVMGR_HOME=<the path from terminal 1>
   curl --cacert "$ENVMGR_HOME/parent/server.crt" -X POST https://127.0.0.1:17780/api/v1/login -d '{}'
   ```

   PowerShell: `$env:ENVMGR_HOME = "<the path from terminal 1>"`, then `curl.exe --cacert "$env:ENVMGR_HOME\parent\server.crt" -X POST https://127.0.0.1:17780/api/v1/login -d '{}'` (`curl.exe`: in Windows PowerShell, `curl` is an alias of `Invoke-WebRequest`).

   It answers 401 `{"error":"invalid credentials"}`, and terminal 2 prints the `admin.login_failed` payload. With a panel build, a wrong password at `https://127.0.0.1:17780` does the same; log in correctly and open the Webhooks screen to see the delivery.
4. Same terminal, a token against the trial hub:

   ```sh
   TOKEN=$(envmgr parent token create --name try --scope read --expires 1d)
   envmgr parent token list
   curl --cacert "$ENVMGR_HOME/parent/server.crt" -H "Authorization: Bearer $TOKEN" https://127.0.0.1:17780/api/v1/machines
   ```

   PowerShell: `$TOKEN = envmgr parent token create --name try --scope read --expires 1d`, `envmgr parent token list`, then `curl.exe --cacert "$env:ENVMGR_HOME\parent\server.crt" -H "Authorization: Bearer $TOKEN" https://127.0.0.1:17780/api/v1/machines`.

   The last command answers `{"machines":[]}`.
5. Clean up: stop the receiver and the hub (Ctrl+C), then delete the folder you noted (`rm -rf "$ENVMGR_HOME"`, PowerShell `Remove-Item -Recurse -Force $env:ENVMGR_HOME`), in a terminal where the variable still names it.

If a trial token or subscription landed in your real store by mistake, remove it from a terminal without `ENVMGR_HOME`: `envmgr parent token revoke try`, `envmgr parent webhook list` and `envmgr parent webhook remove <id>`.

## Troubleshooting

- `401 unauthenticated` with a token: unknown, mistyped, expired or revoked, or created in another `ENVMGR_HOME` than the hub's. Since phase G also a token of an earlier admin: `envmgr parent admin init --force` makes a new admin id, which ends every token of the earlier admin and revokes them, and removes every webhook subscription (`--keep-tokens-and-webhooks` keeps both). Create a new one.
- `429 too many failed token attempts, try again later`: 10 failed token attempts from this IP within 5 minutes. Every token from that IP is refused for 5 minutes (`Retry-After`); fix the client first. A 401 for a token that was revoked while its own request was being checked does not count toward the 10 (the token was valid a moment before).
- `403 not available to API tokens`: the route is one no token may call (see "Pick the scopes"), or it does not exist. Use the panel.
- `403 token lacks the required scope`: create a token with that scope; scopes of an existing token cannot change.
- `409 a token named "<name>" already exists` or `too many active tokens (max 20); revoke one first`: revoke the old one or pick another name.
- `invalid expiry ...`: use `1d` to `366d` or a date `YYYY-MM-DD` that is today or later and at most 366 days ahead (UTC).
- `invalid scopes (valid: ...)` from the CLI, or 400 `invalid scopes: use read, ...` from the API: a scope name is misspelled; the names are listed in "Pick the scopes". The API checks this before the TOTP code, so the code is not used up.
- `413 request body too large`: bodies are capped at 1 MiB.
- `400 invalid request body` on a fan-out route: the body has a field of another fan-out op (each route takes only its own: `use` `{tags, profile, variable, value}`, `unset` `{tags, profile, variable}`, `delete` `{tags, profile}`, `push-template` `{tags, template}`).
- `400 variable "<NAME>" uses the reserved ENVMGR_ prefix` or `value of "<NAME>" contains a NUL byte`: envmgr's own variables cannot be written from a parent, and no shell can carry a NUL byte.
- `400 template has no variables` on `push-template`: the push would empty the profile on every tagged machine; add variables to the template first.
- A fan-out result `skipped` with reason `not_found` or `re-enrolled`: the machine was revoked, or its name enrolled again, while the fan-out ran; the new machine carries none of the tags.
- `400 invalid Idempotency-Key header: 1 to 255 visible ASCII characters`: one header, no spaces or non-ASCII.
- `409 idempotency key reused with a different request`: this key was used within 24 h for another method, path, query or body. Use a new key.
- `409 a request with this idempotency key is still in progress`: wait for the first answer, then retry with the same key.
- `409 idempotency key already used; the response held a one-time secret and is not kept`: a token or subscription create was repeated with a key that already succeeded. List the tokens or subscriptions; if its secret is lost, revoke or remove it and create it again with a new key.
- `webhooks: unknown event: "<name>" (valid: machine.online, machine.offline, ...)`: event names are literal; pick one from the list the error ends with (the same list as `envmgr parent webhook add --help`, the reserved names after `; not emitted yet:`; see "Add a webhook subscription"). The API's 400 answer carries the same whole text.
- `at least one --event is required (valid: ...)` from the CLI, or 400 `webhooks: at least one event is required (valid: ...)` from the API: a subscription needs at least one event; pick from the list the error ends with.
- Receiver refuses every delivery: check that it uses the raw body bytes (not re-encoded JSON), the secret as printed (not hex-decoded), `<t>.` before the body, and a clock within 5 minutes of the hub's.
- `failed` with `redirect refused`: the receiver answered 3xx; give the final URL. `URL not allowed` or `address not allowed`: plain `http` to a host that is not loopback; use `https`.
- `pending` that never moves on: the hub was ended without a clean stop (SIGKILL or another hard kill, `schtasks /End`, a second Ctrl+C or SIGTERM during the stop, or a Windows logoff, shutdown or closed console window that ended the process before the stop finished); retries are not resumed after a restart. A clean stop (Ctrl+C, or SIGTERM from a systemd or launchd stop or a plain `kill`) records them `failed` with `hub stopped before the next attempt`. The panel offers "Send again" only for delivered and failed deliveries, so resend it through `POST /api/v1/webhooks/deliveries/{id}/resend`.
- An event with no delivery at all: the hub's event queue or the subscription's queue (256 waiting deliveries) was full (the hub log says `dropped event`; a dropped event cannot be resent), or the hub was ended without a clean stop before the delivery's first attempt (see the previous item).
- `503 delivery queue is full, try again later` on resend: retry later. `404 unknown delivery`: the delivery's subscription was removed, or its record is older than the kept delivery logs.
