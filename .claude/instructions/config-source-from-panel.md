# Attach a config-server source to a machine's profile from the admin panel

Admin panel phase G (merged through pull request 36, first released in `v1.0.0-beta.12`). The parent's admin points a profile on a child machine at a config server (server URL, app, env) from the panel. The machine fetches from it only after the person at the machine has allowed it, accepted the profile and stored a key for exactly that server, app and env. The API key never goes through the parent. Background: `.claude/docs/admin-panel.md`, "Config-server sources (phase G)", and `.claude/docs/config-server.md`, "Sources set by a parent".

Steps happen in two places: **on the machine** (the child, by the person who uses it) and **in the panel** (the admin).

## 1. On the machine: allow it (once)

```sh
envmgr agent allow config
```

It needs a terminal, shows what the parent may then do, and asks (default no, no `--yes`). It fails with `the parent runs an older envmgr; update it first` when the parent is older than phase G. The panel shows `Config-server sources are not allowed on this machine. On that machine, run envmgr agent allow config` until this is done (or `This machine runs an older envmgr; update envmgr on this machine to attach config-server sources` when the machine is too old to have the command).

## 2. In the panel: attach

1. Open the profile page (or the machine page, `Attach a config-server source`, for a profile that does not exist yet; it is created).
2. On the machine's "Config-server source" card, choose Attach (or Change source).
3. Choose the server, enter app and env, and your current TOTP code. Servers saved on the panel's Config servers page are in the list; choose `Another server` to type a URL. Saving one there takes a name and the URL, and marking it as the default chooses it first.
   - Server: `https://<lower-case host>[:<port>][/<path>]`, or plain `http://127.x.x.x[:<port>]` / `http://[::1][:<port>]` for a server on that machine. No upper case in the host, no trailing `/`, no `localhost` name over plain http, no user, query or fragment. The panel refuses anything else with the rule.
   - App and env: 1 to 128 letters, digits, `.`, `_` or `-`, starting with a letter or digit.
4. The answer says whether the profile changed, and two things about the machine: whether it holds a key for exactly this app/env, and that it fetches nothing until someone there accepts the profile.

The attach is refused when the profile has secret references (`secret_profile`), when the person already set a different source for it on the machine (`source_local`), when the machine is offline or read-only, or when it lacks the allowance. Every attempt is in the audit log (`profiles.source-attach`, with the server, app and env).

Over the API this is `PUT /api/v1/machines/{machine}/profiles/{profile}/source` with `{"server","app","env","totpCode"}` and a session (never an API token).

## 3. On the machine: store the key and accept

Tell the person at the machine to run, for the profile (here `dev`):

```sh
envmgr config login --profile dev     # prints the server, app and env, then asks for the key (hidden)
envmgr config accept dev              # shows the profile's values (masked), hosts and source, then asks
envmgr config status dev              # one request; the panel then shows the result
```

- Check that the server `config login` prints is one you trust before you type the key. The key is stored in the OS credential store for exactly that server, app and env; a server-wide key and `$ENVMGR_CONFIG_API_KEY` are never used for a source the parent set.
- `config accept` asks again after every change the parent makes to the profile (attach, put, set, unset). To look at the values first: `envmgr profile show dev --reveal`.
- `config status` (or any activation, such as `envmgr use dev`) records the key state and the fetch result for the panel. The panel shows the variable names from the config server, never their values.

## 4. In the panel: check

The card shows the API key state, `Accepted on the machine` or the line saying it is not accepted, the last fetch, the cached copy and the last error. The names "From the config server" appear after the machine fetched once and sent its next inventory (on its next check, at most 10 minutes later). Their values stay on the machine and cannot be revealed.

## Remove a source

- In the panel: Detach on the card (a session, or an API token with `profiles:write` through `DELETE /api/v1/machines/{machine}/profiles/{profile}/source`). It removes any source, whoever set it; the local variables stay.
- On the machine: `envmgr config detach dev`.
- To stop the parent from setting sources at all: `envmgr agent deny config` on the machine, or Remove grant config in the panel. Sources already set stay until detached.

## Troubleshooting

- Panel: `config-server sources were not allowed on this agent (run envmgr agent allow config on it)`: step 1 was not done, or was taken back.
- Panel: `this profile's config-server source was set on the machine; the parent cannot replace it`: the person set another source; agree on it with them, or detach first (the new source then needs acceptance again).
- Panel: `no key this source may use ...`: the person has not run `config login --profile <p>` for exactly this account, or saved the key before phase G (run it again). Two saved spellings that differ only in case keep the source closed until one is removed with `envmgr config logout`.
- Machine: `profile "dev": its config-server source and its values were set by your parent; review them ... then run "envmgr config accept dev"`: step 3's accept is missing.
- Machine: `config server <host> does not resolve to a loopback address; plain http is only allowed on this machine`: plain http goes only to loopback addresses; use https.
- Machine: `profile "dev": its config-server source was set by your parent with a server URL envmgr does not accept; remove it with "envmgr config detach dev"`: the profile file was edited by hand.
- The panel still shows old names or `not checked on the machine yet`: run `envmgr config status <p>` on the machine and wait for its next inventory.
