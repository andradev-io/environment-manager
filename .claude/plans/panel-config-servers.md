# Saved config servers in the admin panel

Asked by the owner on 2026-12-24, right after the first-run setup: "being able to set up the config server there". Branch `config-servers-panel`, on top of `phase-g`.

## What it adds

1. A **Config servers** page: save config servers under a name (`home`, `work`), change or delete them, mark one as the default.
2. The **attach dialog** offers the saved servers in a list, the default first chosen, and "Another server" to type a URL as before.
3. **First-run setup** ends on the Config servers page with an optional "Add your config server" step; "Skip for now" goes on to the machines.

## Decisions

- **S1. The hub keeps its own list**, `<ENVMGR_HOME>/parent/config-servers.json`. It is not the CLI's `<ENVMGR_HOME>/config-servers.json` (`envmgr config server`): that file has a current server which decides where the hub user's own `envmgr config` commands go, and a panel session must not change that.
- **S2. A saved server is a shortcut, nothing more.** It is a name and a URL. Nothing is fetched or probed when one is saved (no request leaves the hub, so the page cannot be used to reach addresses from it), no API key is asked for, stored or shown, and no machine is told.
- **S3. Machines never see the name.** An attach sends the URL, as before. Changing or deleting a saved server changes no profile already attached.
- **S4. No TOTP to save one.** The attach that uses it still asks for a code and shows the URL that will be sent. Writes are session-only (never a token); the list is readable with the `read` scope, like the server URLs in the inventory.
- **S5. The URL follows the attach rule** (`configsrc.ValidAttachServer`, the same texts), checked as typed, so a saved server can always be attached.
- **S6. The setup step runs after the setup is finished,** in the new admin's normal session. The setup routes do not change and stay closed once the admin exists.

## API

- `GET /api/v1/config-servers` (`read`): `{"servers":[{"name","url","default"}]}`, sorted by name.
- `PUT /api/v1/config-servers/{name}[?create=1]` (session): `{"url","default"?}`. `default` true makes it the default, false clears it when it was, left out keeps it. 400 for the name, the URL or more than 50 servers; 409 `config server already exists` with `create=1`.
- `DELETE /api/v1/config-servers/{name}` (session): 404 `config server not found`. Deleting the default leaves no default.
- Audit: `config-servers.create`, `config-servers.put`, `config-servers.delete`, target = the name, `server` = the URL.

## Not in it

Reading or changing values on the config server, API keys, a reachability check, renaming a server (delete and add), and choosing a server per machine.
