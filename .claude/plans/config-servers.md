# Named config servers

Asked by the owner on 2026-12-24: name config servers like kubectl contexts, have more than one kind of access to
the same server, read values without creating a profile, and see the current one in the shell prompt.

## Model

- A named server is a URL plus an access level, in `<envmgr home>/config-servers.json`. One URL may have several names.
- One entry is current. `$ENVMGR_CONFIG_SERVER` overrides it in one shell.
- `--server` takes a name or a URL. Without it: `$ENVMGR_CONFIG_SERVER`, `$ENVMGR_CONFIG_URL`, the current entry.
- `--env` is the server's environment name. A profile name is free (usually the same).
- Profiles keep storing the URL, so existing profile files do not change.
- Naming a server never widens where `$ENVMGR_CONFIG_API_KEY` may be sent.

## Steps

1. **Read** (this step): `config server add|list|use|remove|current`, `config get --app --env [KEY]`,
   `envmgr prompt <shell>`. Access is `read` only; API keys are stored as before (by URL, app and env).
2. **Profiles by name:** `profile add <name> --from-config <app>/<env>` using the current server, asking for the API
   key when none is stored; a "not found" message that names the command to create the profile.
3. **Write:** `--access write` entries with their own admin credentials, `config set`, a confirmation before each
   write. Needs a study of the server's write API and login first. Never available to `envmgr mcp` or a parent.

## Open

- Should the profile remember the server's name instead of its URL (moving a server would then be one edit)?
- fish prompt snippet (see `shell-integrations.md`).
