# Use gopass secrets in a profile

Background: `.claude/docs/secrets.md`.

## Before

gopass 1.17.0 or newer is installed, on `PATH`, and its store works (`gopass ls`, `gopass show <path>`). envmgr does not install or set up gopass. On Windows with GPG, Gpg4win's `gpg` must be on `PATH`; restart terminals and the tray after installing it.

## Add and use

```sh
envmgr secrets ref dev API_KEY work/api/dev
envmgr secrets ref dev DB_USER work/db/dev --field username
envmgr profile show dev                    # references only, nothing is read
eval "$(envmgr use dev)"                   # PowerShell: envmgr use dev --shell powershell | Invoke-Expression
envmgr run dev -- some-command             # value reaches only this command
envmgr unset dev API_KEY
```

A profile written by a parent (or pulled from a child) is refused until you review it:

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
| profile NOT applied (from the prompt hook) | run the `envmgr follow` command in the message; the shell may still have the previous profile |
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
