# Connect a child machine to a parent

The **parent** controls the profiles of its **children**. The child dials the parent, so only the parent needs a reachable port. For background, see `.claude/docs/remote.md`.

The example uses:
- **parent**: LAN IP `192.168.1.10`;
- **child**: a laptop that can reach `192.168.1.10:7777`.

## 1. On the parent: run the hub

```sh
envmgr parent serve --addr 192.168.1.10:7777
```

- It prints the certificate fingerprint and a warning, because the address is not loopback.
- Keep it running (foreground); Ctrl+C stops it.
- Allow inbound TCP 7777 from the children only (firewall).
- For a child on the same machine, the default `envmgr parent serve` (127.0.0.1:7777) is enough.
- If the hub listens on `0.0.0.0`, or children reach it through NAT/DNS, add `--addr-public <host:port>` to `serve`: every invite then tells children to connect there. On a release up to `v1.0.0-beta.14` add it to every `invite` below instead.

## 2. On the parent: create a join code

With the admin panel (`v1.0.0-beta.15` or later): Machines, **Invite machine**, copy the command it shows once, and go on with step 3. Or on the command line:

```sh
envmgr parent invite --name laptop                 # read-write, valid 15 minutes
envmgr parent invite --name kiosk --read-only --expires 1h
envmgr parent invite --name laptop --addr-public parent.example.lan:7777
```

- stdout is one line: `envmgr join <code>`.
- Send it to the child over a channel you trust. Treat it like a password until it is used or expires.
- It works **once**.

## 3. On the child: join

```sh
envmgr join <code>                 # enroll and connect; keeps running in the background
envmgr join <code> --foreground    # keep it in this terminal instead (Ctrl+C stops)
envmgr join <code> --no-run        # only enroll
envmgr agent stop                  # stop the background agent
envmgr agent start                 # start it again, for example after a restart of the machine
envmgr agent service install       # start it by itself when you sign in
envmgr agent run                   # run it in this terminal
envmgr agent status                # parent, role, local allowances, fingerprint, running, still accepted?
envmgr agent allow dotfiles        # phase E (branch phase-e): let the parent control this machine's dotfiles; asks first
envmgr agent deny dotfiles         # take that back (removed here first, then the parent is told)
envmgr agent allow packages        # phase F (branch phase-f): let the parent ask this machine for packages; asks first
envmgr agent deny packages         # take that back; also cancels the waiting package requests
envmgr packages pending            # phase F: the parent's package requests; approve one with `pending approve <id>`
envmgr agent allow config          # phase G (branch phase-g): let the parent set this machine's config-server sources; asks first
envmgr agent deny config           # take that back (sources it already set stay until `envmgr config detach <profile>`)
```

- `agent allow dotfiles` is only for the person at the child: it needs a terminal, shows what the parent may then do and asks (default no, no `--yes`). Run it as your own user, never with `sudo -E`, and not on an agent that runs as root or elevated, a Windows service as LocalSystem included (such an agent refuses every dotfiles job). Too many allow or deny runs in a row print `the parent refused: too many allowance changes; try again in a minute`: wait and run it again. Steps and what each refusal means: `remote-dotfiles.md`. `agent allow packages` works the same way; the parent can then only ask, and nothing installs until you run `envmgr packages pending approve <id>` here and answer yes: `remote-package-requests.md`.

- `agent allow config` (phase G) works the same way. A source the parent sets fetches nothing until you accept the profile with `envmgr config accept <profile>` and store a key for exactly its server, app and env with `envmgr config login --profile <profile>`; `$ENVMGR_CONFIG_API_KEY` and a server-wide key are never used for it. Steps: `config-source-from-panel.md`.

- Up to `v1.0.0-beta.15`, `join` stays in the terminal and there is no `agent start` or `agent stop`. Do not use `agent service install` on Windows with those versions: Microsoft Defender can block the scheduled task it makes and remove `envmgr.exe`. Remove such a task with `envmgr agent service uninstall`.
- What the background agent prints is in `<envmgr home>/agent/agent.log`.
- If the parent did not fix `--name`, the child may choose one: `envmgr join <code> --name laptop`.
- A child that already has a parent refuses to join; add `--force` to switch parents.
- A fingerprint mismatch means stop: it is not the parent that issued the code, or the parent's identity changed.

## 4. On the parent: use it

```sh
envmgr parent agents                         # NAME ROLE CAPS ENROLLED LAST SEEN ONLINE
envmgr parent profiles laptop
envmgr parent show laptop dev                # values masked
envmgr parent show laptop dev --reveal
envmgr parent push laptop dev                # local "dev" -> laptop (replaces its variables; keeps laptop's hosts entries if "dev" has none, and its config-server source)
envmgr parent pull laptop dev [--force]      # laptop "dev" -> local store
envmgr parent set laptop dev MY_API_URL https://api.dev.example
envmgr parent unset laptop dev MY_API_URL
envmgr parent delete laptop dev
```

- Commands for a child that is not connected fail right away with "agent is offline".
- Commands for a read-only child fail on every mutation.
- A write the child took but did not answer within about 15 s fails with `agent did not answer in time; the child was handed the job, so the change may have been applied`. Check with `envmgr parent show` before you run it again.
- Variables named `ENVMGR_...` and values that contain a NUL byte cannot be set or pushed to a child (`variable "<NAME>" uses the reserved ENVMGR_ prefix`); `unset` still removes one stored earlier.
- `envmgr parent inventory laptop` prints the inventory the hub stored, or the child's live answer with a line on stderr that ends in `this is the child's live answer`. For a child invited with `--allow-hosts`, `--json` (and the admin panel's Hosts tab) also lists the entries of its managed hosts block; update the parent before such a child, because a parent built before this field refuses its inventory (400).
- `push`, `set` and `unset` mark the child's profile as written from another machine; `pull` marks the local copy. Adding a gopass reference to a marked profile (`envmgr secrets ref`) is refused until its values are reviewed and `--accept-parent-values` is passed; after that the parent has no access to it (it has references). See `.claude/docs/secrets.md`.
- `pull` never replaces a local profile that has references or cannot be read, even with `--force`, and does not copy a child's config-server source.

## Restrict, revoke, rotate

- **Read-only**: invites cannot be changed after the fact. To change a child's role:
  1. `envmgr parent revoke <agent>`;
  2. issue a new invite with or without `--read-only`;
  3. the child runs `envmgr join <new code> --force`.
- **Revoke**: `envmgr parent revoke laptop`.
  - It takes effect within about 2 s while the hub runs, or at the next start.
  - The child's loop stops with "the parent revoked this machine's access".
- **Rotate a child's credential**: revoke, re-invite with the same `--name`, and the child runs `envmgr join <code> --force`.
- **Pending invites**: `envmgr parent invites` to list them, `envmgr parent cancel <invite-name>` to withdraw one.
- **Child leaves on its own**: `envmgr agent leave`. It deletes `agent/parent.json` and tells the parent best-effort. A dotfiles, packages or config allowance goes with the binding: after a new `join`, allow it again if you want it. Leaving also cancels the waiting package requests (`left`).
- **Dotfiles control** (phase E): the parent never gets it through an invite. Take it back on the child with `envmgr agent deny dotfiles`, or on the parent's panel with Remove grant (the child then deletes its allowance at its next check-in). Only `envmgr agent allow dotfiles` on the child gives it back.
- **Package requests** (phase F): the same for `packages`: `envmgr agent deny packages` on the child or Remove grant in the panel, which also cancel the waiting requests; only `envmgr agent allow packages` on the child gives it back.
- **Config-server sources** (phase G): the same for `config`: `envmgr agent deny config` on the child or Remove grant in the panel; only `envmgr agent allow config` on the child gives it back. Sources already set stay until `envmgr config detach <profile>` (or Detach in the panel).
- **Rotate the parent identity**, for example if the key leaked:
  1. stop the hub;
  2. delete `<ENVMGR_HOME>/parent/server.crt` and `server.key`;
  3. start the hub, which prints a new fingerprint;
  4. re-invite every child; each joins with `--force`.

## Two homes on one machine (testing)

Set a different `ENVMGR_HOME` per role, for example in bash:

```sh
ENVMGR_HOME=.demo/parent envmgr parent serve &
ENVMGR_HOME=.demo/parent envmgr parent invite --name kid      # copy the code
ENVMGR_HOME=.demo/child  envmgr join <code>
```
