# Use gopass secrets in a profile

Background: `.claude/docs/secrets.md`.

## Before

gopass 1.17.0 or newer is installed, on `PATH`, and its store works (`gopass ls`, `gopass show <path>`). envmgr does not install gopass. On Windows with GPG, Gpg4win's `gpg` must be on `PATH`; restart terminals and the tray after installing it.

```sh
envmgr secrets status            # gopass found, version, store ready? (stderr only, never decrypts)
envmgr secrets setup             # no store yet: runs "gopass setup" in this terminal
envmgr secrets setup --clone <url>   # or "gopass clone <url>"; bring your private key yourself
```

`setup` refuses when gopass already has a store, when stdin or stderr is not a terminal, and for a risky clone URL (see `.claude/docs/secrets.md`, Commands). In the TUI the same is the Secrets tab, key `s`.

## Add and use

```sh
envmgr secrets ref dev API_KEY work/api/dev
envmgr secrets ref dev DB_USER work/db/dev --field username
envmgr profile show dev                    # references only, nothing is read
envmgr secrets check dev                   # is each path listed in gopass (nothing is read)
envmgr secrets check dev --decrypt         # also read each one; the value is thrown away (may prompt)
eval "$(envmgr use dev)"                   # PowerShell: envmgr use dev --shell powershell | Invoke-Expression
envmgr run dev -- some-command             # value reaches only this command
envmgr unset dev API_KEY
```

In the TUI: Profiles tab, `s` on a variable (or with nothing selected) opens the reference form; `ctrl+l` picks a path from `gopass ls`. The Secrets tab lists every reference and tests reads with `t` / `T` without prompting (`.claude/docs/tui.md`).

A profile written by a parent (or pulled from a child) is refused until you review it (the TUI refuses it too and shows the command below):

```sh
envmgr profile show dev --reveal                                   # check URLs, proxies, PATH, NODE_OPTIONS, hosts
envmgr secrets ref dev API_KEY work/api/dev --accept-parent-values # saves; dev is now local
```

## Troubleshoot

| Message | Do |
| --- | --- |
| no secret at this path | `gopass ls --flat`; use the exact spelling with `/`. A folder is not a secret. |
| could not decrypt / could not read it without prompting | check `gopass show <path>`; if it is locked, run the command the message names in a terminal |
| the entry has no field / has no password | check the entry with `gopass show <path>`; fix the reference with `envmgr secrets ref` and `--field` |
| profile NOT applied (from the prompt hook) ... `Run:` | run the `envmgr follow` command in the message (it may prompt); the shell may still have the previous profile. `envmgr current` shows `selected "x" is not applied here` until then |
| profile NOT applied ... `Fix it, then run:` | the reason in parentheses must be fixed first (a missing field or entry, a missing API key); then run the `follow` command |
| NOT applied (gave up after 5s ...) | the hook budget ran out: raise `ENVMGR_HOOK_TIMEOUT` (up to `15s`) or run `envmgr follow` |
| NOT applied (... ENVMGR_HOOK_RESOLVE=off) | you switched the hook's reads off: run `envmgr follow`, or unset the variable |
| `MISSING` in `secrets check` | the path is not in `gopass ls --flat`: fix it with `envmgr secrets ref` (or `s` in the TUI) |
| `gopass: unknown version` | the `gopass` on `PATH` may be another program (the Debian/Ubuntu package of that name is; see the hint printed) |
| the clone URL cannot be used | `secrets setup --clone` refused it: no leading `-`, no `<name>::` helper, no white space except plain spaces in a local path (encode spaces in a URL as `%20`) |
| gopass already has a store | `secrets setup` only creates a first store; manage existing ones with gopass |
| did not answer in time | a passphrase prompt may be open elsewhere; answer or close it |
| budget exceeded | many age references without an agent: enable `age.agent-enabled` or use a terminal |
| cmd cannot activate them | use `envmgr run`, or PowerShell |
| profile "x" was written from another machine | a parent wrote it, or it was pulled from a child: run `envmgr profile show x --reveal`, check every URL, proxy, `PATH`, `NODE_OPTIONS` and hosts entry, then rerun with `--accept-parent-values` (the profile becomes local; the parent loses access). Or put the reference in a new local profile |
| --field was given an empty name | omit `--field` to read the password (first line) |
| gopass paths use "/" | the path has a `\`; gopass separates folders with `/` |
| asked for the passphrase several times | interactive age without `age.agent-enabled` asks once per distinct reference; enable the age agent |
| invalid variable name "!requires-secrets" | an envmgr older than secret references is reading the file: update it and restart any running agent |

## Test against a real gopass without touching your own

`ENVMGR_TEST_GOPASS=1` enables the sandboxed integration test (age backend, generated key, fake secrets). Never point manual experiments at your own store; the isolation approach is in `.claude/tools/spikes/gopass/win_sandbox.py`. Never set `GNUPGHOME=$HOME/.gnupg` in a sandbox: that is GnuPG's default and uses the real agent.
