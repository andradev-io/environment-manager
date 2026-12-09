# Use API tokens and outgoing webhooks on the parent hub

Phase D of the admin panel: API tokens with scopes let automation call `/api/v1` without a browser session, and signed webhooks push events to a receiver you run. Details and endpoints: `.claude/docs/admin-panel.md`.

## Create an API token

1. On the parent machine run:

   ```sh
   envmgr parent token create --name ci --scope read --expires 90d
   ```

   - `--scope` is repeatable: `read`, `profiles:write`, `hosts:write`, `webhooks:admin` (`dotfiles:write` and `packages:request` are reserved for later phases).
   - `--expires` is required: `30d`, `90d`, `365d` or an ISO date (`2027-03-01`). There are no never-expiring tokens.
2. Copy the printed plaintext token immediately — it is shown once and never retrievable again (it is stored bcrypt-hashed in `parent/tokens.json`).
3. Use it with `Authorization: Bearer envmgr_...`. Token requests need no session cookie and no CSRF header.

A token can never: log in or out, reveal values, remove grants, or manage tokens/webhooks other than through its own scope. Max 20 active tokens per hub; duplicate active names are refused (409).

## List and revoke tokens

```sh
envmgr parent token list [--json]
envmgr parent token revoke <name>
```

Revocation is immediate. Check `list` for last-used and revoke stale tokens.

## Add a webhook subscription

1. Run:

   ```sh
   envmgr parent webhook add --name audit --url https://receiver.example.internal/hook --event machine.online --event profile.changed
   ```

   - `--event` is repeatable. Known events: `machine.online`, `machine.offline`, `machine.inventory_changed`, `profile.changed`, `hosts.changed`, `admin.login_failed`, `operation.failed`; `dotfiles.changed` and `packages.*` are accepted but not emitted yet.
   - The URL must be HTTPS (plain HTTP only to loopback targets); redirects are refused.
2. Copy the printed signing secret — shown once, never served back (stored in `parent/subscriptions.json` so the hub can sign).
3. Verify deliveries in your receiver:

   ```go
   mac := hmac.New(sha256.New, []byte(secret))
   mac.Write([]byte(fmt.Sprintf("%s.%s", t, rawBody)))
   ok := hmac.Equal([]byte("v1="+hex.EncodeToString(mac.Sum(nil))), []byte(v1))
   ```

   Reject when `|now - t| > 5 minutes` (the replay window). Compare in constant time.

## Inspect and resend deliveries

```sh
envmgr parent webhook list [--json]
envmgr parent webhook remove <id>
envmgr parent webhook deliveries <subscription-id> [--json]
```

Each attempt is appended to `parent/deliveries.jsonl`. Retries back off 10 s, 20 s, ... capped at 5 minutes, until 24 h after the first attempt, then the delivery is `failed`. From the panel you can resend a delivery, which re-queues its stored payload with a fresh signature.

## Try it safely

Use a temp home so nothing real is touched:

```sh
export ENVMGR_HOME=$(mktemp -d)
envmgr parent serve --web
# in another terminal: token create / webhook add against a loopback receiver
```

## Troubleshooting

- `401` — the token is expired or revoked. Create a new one; expiry is required.
- `403` — the token lacks the scope the route requires (one scope table covers every route). Add a token with the right scope; tokens can never be widened to reveal, grants or token management.
- `409 duplicate active name` at create — pick another name or revoke the old token first.
- `409 {"error": "idempotency key reused with a different request"}` — the same `Idempotency-Key` was sent with a different body; send a fresh key or the original body.
- A delivery stuck in retries then `failed` — the receiver was down or too slow (5 s per attempt) for the whole 24 h window; check it, then resend.
- The idempotency cache is in-memory: after a hub restart a retried write applies again.
