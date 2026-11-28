# Changelog

Versions follow [Semantic Versioning](https://semver.org/). Each release section is also the text of its GitHub release.

## Unreleased

- Windows install script: adding the install directory to your user `PATH` no longer expands `%VAR%` references or changes the registry value type. (The script is downloaded from `main`, so this already applies to new installs.)

## 1.0.0-beta.1

The first public release of **envmgr**, a terminal tool that manages your environment: named profiles of environment variables per shell session, the hosts file, other machines you control, and your dotfiles.

**This is a beta.** The features below work and have automated tests, but they have not had real-world use yet. Commands, flags and file formats may still change before 1.0.0. Please [report what breaks](https://github.com/andradev-io/environment-manager/issues).

### Install

Linux and macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

Archives are provided for Linux, macOS and Windows on amd64 and arm64, with a `checksums.txt`. While there is no stable release, the install scripts and `envmgr update` use the newest pre-release.

### What is in this release

**Environment profiles**

- A profile (`local`, `dev`, `external`...) holds environment variables, hosts entries, or both.
- `use` activates it in the current shell session only; `deactivate` restores the previous values. Both print shell code that your shell evaluates.
- bash, zsh, fish, PowerShell and cmd.
- `set`, `unset`, `list`, `current`, `profile show|delete|hosts`, and `run <profile> -- <command>` for a one-off that leaves your shell untouched.
- Values are masked in `profile show` unless you pass `--reveal`.

**Profiles from a config server** (read-only)

- `profile add <name> --from-config <app>/<env>`; values are fetched on `use`, and local `set` values override them.
- The API key is kept in the OS credential store (`config login|logout`) or `ENVMGR_CONFIG_API_KEY`, never in the profile.
- HTTPS only (except localhost). The last good response is cached for when the server is unreachable; a rejected key or a missing env never falls back to the cache.

**Machine-wide selection**

- `select` picks a profile for the machine; shells with the prompt hook (`hook --install`) follow it. `use` pins a shell until `follow`.
- A tray icon on Windows (`tray`) to pick the profile and what to apply.

**Hosts file**

- `hosts` edits only the block between `# BEGIN envmgr` and `# END envmgr`, writes a backup first, and has `--dry-run`, groups and `restore`.
- Hosts entries stored in a profile are applied only when you ask (`use --hosts`, `hosts apply`).

**Controlling another machine**

- A parent (`parent serve`, `parent invite`) issues a single-use, expiring join code; a child (`join`) dials out over TLS 1.3 with the parent's certificate pinned, and opens no port.
- The parent can manage the child's profiles. `--read-only` limits it; editing the child's hosts block needs the separate `--allow-hosts` grant. `parent revoke` cuts a child off.
- There is no remote command execution, by design.

**Dotfiles**

- `dotfiles clone|register|status|link|unlink|pull`, driven by the `links` list in your repository's `.dotfiles.config.json`.
- Whatever is in the way is moved to a dated backup; `unlink` removes only what envmgr created and restores the backups.

**Terminal UI and updates**

- `tui` (or bare `envmgr` in a terminal) browses, edits and activates profiles.
- `version`, and `update` with SHA-256 verification and a self-test of the new binary before it replaces the old one.

### Known limits

- **Releases are not signed or notarized.** macOS Gatekeeper and Windows SmartScreen may warn. The checksums detect corrupted downloads, not a tampered release.
- Profile values are stored as plain text in files with mode `0600`.
- Editing the hosts file needs an elevated shell or `sudo`; envmgr never elevates itself.
- On Windows, dotfile symlinks need Developer Mode or an elevated shell; otherwise use `link --copy`.
- The tray icon is Windows only.
- fish output is generated and unit-tested, but has not been run in a real fish shell.
- The config server source was tested against a local stand-in, not against a live server.
- `parent serve` and the child agent run in the foreground; there are no background services.
- The terminal UI covers profiles only (not parent/child or the raw hosts block).
- Dotfiles cannot yet adopt existing files, and a parent cannot manage a child's dotfiles.
- `go install` names the binary `environment-manager` and reports version `dev`.

Project page: <https://envmgr.cli.andradev.io>
