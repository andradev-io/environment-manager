# Instructions index

Specialized how-to guides: how to do one specific thing in this repo (e.g. add a subcommand, add a shell emitter, release a build). One file per topic, step by step. Check here before starting a task; add a new one when a procedure is repeated or non-obvious.

Add one line per file: `file — what it explains`.

- `add-subcommand.md` — how to add a cobra subcommand and wire it into the root
- `add-integration.md` — add a shell or tool integration to `envmgr integration print` (files, placeholders, tests, committed plugin copies, trying it safely)
- `panel-behind-proxy.md` — serve the admin panel at `https://<name>` on the default ports behind Traefik or another reverse proxy (`--web-behind-proxy`), port 80 without root, what stays outside the proxy (7777), what each refusal means
- `admin-init.md` — create the panel's admin: the first-run setup page with its one-time code (phase G) or `envmgr parent admin init` (username, password, TOTP, recovery codes), in a container or for a service hub, replace it with `--force` (the hijack remedy) or reset a password with `--keep-tokens-and-webhooks`, try it with a temp home, troubleshoot
- `admin-panel-build.md` — build the panel UI (`make panel`), panel-only checks, the CI step and the release build that embeds the panel, placeholder page, troubleshooting
- `admin-tokens-webhooks.md` — use the admin panel's API tokens and outgoing webhooks: create/list/revoke scoped tokens with a required expiry, add webhook subscriptions and verify signatures, read and resend deliveries, safe trial with a temp home, troubleshooting
- `e2e-demo.md` — run the two-machine end-to-end demo and negative checks
- `connect-a-child.md` — connect a child machine to a parent (invite, join, operate, revoke, rotate)
- `remote-dotfiles.md` — let a parent control a child's dotfiles (admin panel phase E): `envmgr agent allow dotfiles` on the child, status, pull, plan, link and unlink from the panel or the API, what each refusal means, taking it back
- `config-source-from-panel.md` — attach a config-server source to a child's profile from the admin panel (phase G): `envmgr agent allow config` on the child, attach and detach in the panel, then `config login --profile`, `config accept` and `config status` on the machine, what each refusal means, taking it back
- `remote-package-requests.md` — let a parent ask a child for packages (admin panel phase F): `envmgr agent allow packages` on the child, a request from the panel or an API token's held draft, approving with `envmgr packages pending approve` (also from the TUI and the tray), what each state and refusal means, taking it back, troubleshooting
- `install-shell-hook.md` — install/uninstall the prompt hook that follows the tray selection (PowerShell, bash, zsh, fish), try it with a temp home, troubleshooting
- `edit-hosts.md` — edit the hosts file locally and from a parent (`--allow-hosts`), safely with a temp file, elevation on Windows and Linux/macOS
- `profiles-with-hosts.md` — define a profile with environment and hosts entries, apply env / hosts / both (`use --hosts`, `--only`, `hosts apply`), elevation notes, safe trial with temp files

- `config-server.md` — create a profile sourced from the config server, store its API key, use/deactivate, refresh an open shell, check with `config status`, troubleshoot, try it against a local fake server; named servers, `config get`, the prompt indicator.
- `record-showcase.md` — regenerate the showcase GIFs with `docs/showcase/render.sh` (VHS via nix/WSL), add or edit a tape, manual shot list for the tray and remote
- `edit-site.md` — run, change and publish the landing page (`site/`), add a feature row, enable Pages, troubleshooting
- `gopass-references.md` — use gopass secrets in a profile, troubleshoot, test against a real gopass without touching your own store
- `setup-wizard.md` — run `envmgr setup`, test it without touching your real home, profiles or gopass, add a step
- `packages.md` — install packages with `envmgr packages install` (plan, print, confirm, `--yes` after one reviewed run, approvals, `--expect-plan`) and `secrets install`; run the install tests safely (fakes only, the two build tags), the CI guard, local podman container runs, outstanding manual checks
- `add-catalog-package.md` — add or change a package in the built-in catalog: source file rules, confirmed ids only, check with `envmgr packages catalog validate`, regenerate `index.json`, the tests that pin it, the revision
- `dotfiles.md` — set up the `links` manifest, clone/register a dotfiles repo, status/link/pull/unlink, Windows `--copy`, trying it with a temp home

- `cut-a-release.md` — tag and publish a release, check assets/checksums, try the install scripts and `envmgr update`, roll back a bad release

- `mcp-server.md` — connect `envmgr mcp` to Claude Code or Claude Desktop, try it with a temp home, a raw JSON-RPC smoke over stdin (bash and PowerShell), add a tool (DTO, collector, register, schema, leak test), troubleshooting (stdout pollution, timeouts)

- `add-tui-screen.md` — how to add a screen (tab) to the TUI: `Screen` interface, registration, output contract, tests

Difference from `.claude/docs/`: docs explain what exists and why; instructions explain how to do a task.
