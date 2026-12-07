# Initialize the admin account for the web panel (`envmgr parent admin init`)

`parent admin init` creates the credentials the web panel (`envmgr parent serve --web`) authenticates against: a password, a TOTP secret and ten one-time recovery codes. It writes only to disk, opens no listener, and the web can never create or reset the admin.

## Steps

1. Stop the hub if it is running — the command refuses while a hub is live (it checks the pid in `admin.json`).
2. Run:

   ```sh
   envmgr parent admin init
   ```

3. Enter a password twice (hidden input, at least 12 characters).
4. Scan the printed QR code with your authenticator app. If the terminal cannot render it, the `otpauth://` URI is printed as text to enter manually.
5. Copy the ten recovery codes somewhere safe. Each works once at login in place of a TOTP code; only bcrypt hashes are stored, so a lost list can only be replaced with `--force`.
6. Start the panel with `envmgr parent serve --web` (default `--web-addr 127.0.0.1:7780`). Binding a non-loopback address (`--web-addr <lan-ip>:7780`) is refused until the admin credentials with TOTP exist.
7. Open `https://127.0.0.1:7780` in a browser, accept the self-signed-certificate warning (the hub's fingerprint is printed at start) and log in with password + TOTP.

## Re-initialize

`envmgr parent admin init --force` deletes the old credentials and creates new ones; no old password is asked (physical access to the machine is the trust boundary). Sessions issued before the re-init stay valid until their idle or absolute timeout; a hub restart clears them.

## TOTP details

- In-house RFC 6238: SHA-1, 30-second period, 6 digits, tolerance ±1 step (30 s each side).
- The secret is stored in `<ENVMGR_HOME>/parent/admin-creds.json` (0600, atomic writes), plaintext — an owner decision; ENVMGR_HOME is already the trust boundary for every envmgr secret.
- Recovery codes are bcrypt-hashed in the same file and consumed (removed) on use.

## Try it safely

With a temp home, so nothing real is touched:

```sh
export ENVMGR_HOME=$(mktemp -d)
envmgr parent admin init
envmgr parent serve --web
```

The command never runs gopass or gpg and never touches the real hosts file or shell profiles.

## Troubleshooting

- `a hub is running (pid N)` — stop the hub before initializing.
- `credentials already exist` — pass `--force` (this replaces the password, TOTP and recovery codes).
- A correct TOTP code is rejected — check the machine's clock (tolerance is ±1 step, 30 s each side).
- Locked out for 15 minutes — ten failed logins lock the account regardless of IP; wait for the lock to expire. Lockout state is in-memory, so a hub restart clears it.
