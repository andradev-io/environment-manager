# Docs index

Check here before starting a task. Add one line per doc: `file — what it covers`.

- `goals.md` — product goals (env profiles, remote control between machines) and open design questions
- `hosts.md` — hosts-file management (`envmgr hosts`, `parent hosts`): managed block safety model and format, backups/lock/atomic write, validation, profile groups (`hosts apply`), the remote `--allow-hosts` grant and threat model, privileges per OS, tests
- `config-server.md` — profiles sourced from the config server (`profile add --from-config`, `config login`): contract, merge rule, OS credential store, HTTPS rule, offline cache, tests, limits
- `showcase.md` — the showcase (GIFs/screenshots in README and `docs/showcase/`): VHS tapes, sandbox, render script, fonts/root pitfalls, what is manual
- `site.md` — the GitHub Pages landing page in `site/` (Vite + React + MUI, same pattern as nvim-skill-arcade-challenges): layout, media sharing with the showcase, `pages.yml` deploy, one-time Pages setting
- `profiles.md` — profiles (variables and/or hosts entries): `use`/`deactivate` shell code and scopes (env/hosts/both), `ENVMGR_*` state variables, shell support and quoting, profile commands, tests
- `dotfiles.md` — `envmgr dotfiles`: clone a dotfiles repo and link its files (manifest in `.dotfiles.config.json`, backup/unlink safety model, Windows symlink limits, tests, what is not done)
- `releases.md` — release contract (tag, six targets, asset names, `checksums.txt`, version ldflags), CI and release workflows, `scripts/package.sh`, how `envmgr update` and the install scripts find assets, limits
- `self-update.md` — `envmgr update`/`version` and the install scripts: flow, symlink and Windows replacement, trust model, tests, what is not done
- `tray.md` — machine-wide profile selection (`select`/`selected`/`sync`/`follow`), pinned vs following shells (`ENVMGR_PINNED`), the prompt hook (`envmgr hook`), the Windows tray icon (`envmgr tray`), tests, limits
- `remote.md` — remote control, parent/child hub model (`envmgr parent`, `join`, `agent`): who controls whom, invite lifecycle, API, background service install, inventory capability, threat model, limits
- `admin-panel.md` — web admin panel and API on the parent hub: phases A–D (service install, inventory, login, profile writes, audit log, tags and fan-out, templates, grant removal, API tokens with scopes, Idempotency-Key writes, signed outgoing webhooks) and the planned phases E–F (dotfiles, packages), decisions, security model, the `/api/v1` endpoints; phase plans in `../plans/admin-panel-phase-*.md`

- `secrets.md` — gopass secret references in profiles: `envmgr secrets ref`, file format and old-version marker, store lock, resolving and prompt modes, clean environment, cmd refusal, hook failure, limits, tests
- `setup.md` — `envmgr setup`, the setup wizard: steps (check, dotfiles, secrets store setup and read test, link, profiles creation with hidden API key, hook), flags and Question.ID answers, what `--yes` and `--plan` do, exit codes, `setup.lock`, elevated runs, the PowerShell policy probe, read-only detection, recheck before writing, junctions, the first-run offer, the step contract
- `packages.md` — `envmgr packages plan|search|check|adopt|install` and hidden `catalog validate|build`, with flags and exit codes; `install` (phase 5): review rules, approvals, remembered groups, `--expect-plan`, `--json`, exit codes 0/1/2/3/130, the engine (`internal/packages/install`), the process runner `internal/proc`, manager queries ("unknown means nothing runs") and the proven preflights, choco's fixed environment and folder check, elevated Windows, link and drive rules, the two build tags, CI and container checks (what ran locally on 2026-11-29 and in the GitHub workflow on 2026-11-30), known limits; the `internal/packages` service and the libraries (`pkgid`, `catalog`, `strictyaml`, `pkgfile`, `manager`, `plan`, `platform.DetectManagers`, `internal/execpath`): strict YAML rules, catalog source format and `Build`, the built-in catalog, package file format, trust/`origin`/adopt, `Locate`, security rules, the phase 5 settlements, what is still open
- `tui.md` — `envmgr tui` (and bare `envmgr` in a terminal): screens, keys, stderr UI / stdout activation code, the `Screen` extension point, tests, limits
- `spike-gopass.md` — phase 0 spike (Linux and Windows, not macOS): how `gopass show` behaves, how to read a secret without prompting, recommended invocation, install commands per OS, GnuPG sandbox pitfall; scripts in `.claude/tools/spikes/gopass/`
- `spike-package-mapping.md` — phase 0 spike: how well 54 package names map to install ids per package manager (Repology, own indexes, homepage check), Repology terms and licence gap, catalog pipeline advice; scripts and data in `.claude/tools/spikes/package-mapping/`

Related: `.claude/instructions/` for how-to guides, `.claude/plans/` for task plans, `.claude/skills/` for project skills.
