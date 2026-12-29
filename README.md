<div align="center">

If you support my work and want to keep me motivated to continue developing useful open source tools, consider leaving a GitHub star. ⭐ And if you really think it is worth it, support me by [buying me a coffee](https://buymeacoffee.com/andradev.io). ☕

<a href="https://buymeacoffee.com/andradev.io"><img src="https://cdn.buymeacoffee.com/buttons/v2/default-yellow.png" alt="Buy Me A Coffee" height="48"></a>

</div>

# envmgr

A terminal tool to manage your environment: **named profiles of environment variables per shell session**, the **hosts file**, **other machines**, and your **dotfiles**.

> **Beta.** The current release is `1.0.0-beta.18`. It works and is tested, but commands, flags and file formats may still change before 1.0.0, and releases are not signed yet. What is in it and the known limits: [`CHANGELOG.md`](CHANGELOG.md).

![envmgr profiles demo](docs/showcase/media/profiles.gif)

<p align="center"><img src="docs/showcase/media/tui.png" alt="envmgr terminal UI" width="720"></p>

More clips (config server, hosts file, dotfiles, TUI): [`docs/showcase`](docs/showcase/README.md).

Project page: <https://envmgr.cli.andradev.io> (source in [`site/`](site)).

## What it does

1. **Environment profiles.** A profile (`local`, `dev`, `external`, `test1`...) holds environment variables, hosts entries, or both. Activating one changes the current shell session only, and `deactivate` restores what was there before. Useful for several cloud accounts, several API keys, several environments of the same service.
2. **One machine controlling another.** A *parent* hands out a single-use, expiring join code; a *child* joins with it and stays bound to that one parent, which can then run profile operations on it. No remote command execution, ever.
3. **Dotfiles.** Clone your dotfiles repository and link its files into place from a small manifest, with backups and a safe undo.

Plus a terminal UI, a Windows tray icon to pick the machine-wide profile (open shells follow it), and hosts-file editing through a block that envmgr owns.

## Install

While there is no stable release, the install scripts and `envmgr update` take the newest beta.

**Linux and macOS**

```bash
curl -fsSL https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.sh | sh
```

**Windows (PowerShell)**

```powershell
irm https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.ps1 | iex
```

The scripts download the archive for your OS and architecture from the latest [release](https://github.com/andradev-io/environment-manager/releases), verify its SHA-256 against `checksums.txt`, and install `envmgr`. Settings, as environment variables:

| Variable | Meaning | Default |
| --- | --- | --- |
| `ENVMGR_VERSION` | version to install, for example `1.2.0` | latest |
| `ENVMGR_INSTALL_DIR` | where to put the binary | `~/.local/bin` (Linux, macOS); `%LOCALAPPDATA%\envmgr\bin` (Windows, added to your user `PATH`) |

**Manual download.** Pick `envmgr_<version>_<os>_<arch>.tar.gz` (Linux, macOS) or `.zip` (Windows) from the [Releases](https://github.com/andradev-io/environment-manager/releases) page (`os`: `linux`, `darwin`, `windows`; `arch`: `amd64`, `arm64`), check it against `checksums.txt`, extract `envmgr` (`envmgr.exe`) and put it on your `PATH`:

```bash
sha256sum -c --ignore-missing checksums.txt
tar -xzf envmgr_1.2.0_linux_amd64.tar.gz && install envmgr ~/.local/bin/
```

```powershell
(Get-FileHash .\envmgr_1.2.0_windows_amd64.zip -Algorithm SHA256).Hash   # compare with checksums.txt
Expand-Archive .\envmgr_1.2.0_windows_amd64.zip -DestinationPath $env:LOCALAPPDATA\envmgr\bin
```

**From source** (Go 1.24 or newer):

```bash
go build -o envmgr .                 # or: make build
go install github.com/andradev-io/environment-manager@latest   # binary is named environment-manager; version shows "dev"
```

## Quick start

### Set up a machine

`envmgr setup` checks the machine, clones or registers your dotfiles repository, installs the groups of your package file (see Packages below), offers to install gopass when it is missing, sets up a gopass store when there is none (gopass's own `setup` or `clone`, on your terminal), links its files, creates profiles (a variable, a config-server source with its API key typed at a hidden prompt, or a gopass reference) and adds the shell hook. It shows each change and asks before making it, and leaves alone what is already done, so it is safe to run again.

```bash
envmgr setup --plan          # what it would do (on stdout); changes nothing
envmgr setup                 # guided
envmgr setup --step hook     # one step: check, dotfiles, packages, secrets, link, profiles, hook
envmgr setup --yes --dotfiles git@github.com:you/dotfiles.git --link --hook bash   # unattended
```

`--yes` does only what the flags ask for: `--link` links only missing entries inside your home and backs nothing up; `--groups` names the package groups to install; it installs no gopass, sets up no store, creates no profile, stores no key and decrypts nothing (an API key never comes from a flag). Exit codes: 0 done, 1 a step failed, 2 refused (bad flags, no terminal, `sudo`, another setup running), 3 something needs you (listed), 130 interrupted. On a fresh machine a bare `envmgr` offers the wizard once. See [`.claude/docs/setup.md`](.claude/docs/setup.md).

### Profiles

```bash
envmgr set dev MY_API_URL https://api.dev.example.com     # creates the profile if needed
envmgr set local MY_API_URL http://localhost:8080
envmgr list                                               # profiles
envmgr profile show dev                                   # values are masked; --reveal shows them
envmgr unset dev MY_API_URL
envmgr run dev -- curl "$MY_API_URL"                      # one command, nothing changes in your shell
envmgr shell dev                                          # a new shell with the profile; exit returns
```

`envmgr shell dev` opens your own shell inside this terminal, with your usual startup files and the profile on top: its values win over a `.bashrc` or `.zshrc` that exports the same names. Your other terminals are not affected, and `exit` brings you back. `--shell bash|zsh|fish|powershell|pwsh|cmd` picks another shell. It is also the easy way to use a profile with secrets in cmd. Hosts entries are not applied.

A program cannot change its parent shell's environment, so `use` and `deactivate` print shell code for the shell to evaluate (messages go to stderr; on an error stdout stays empty):

| Shell | Activate | Back |
| --- | --- | --- |
| bash, zsh | `eval "$(envmgr use dev)"` | `eval "$(envmgr deactivate)"` |
| fish | `envmgr use dev --shell fish \| source` | `envmgr deactivate --shell fish \| source` |
| PowerShell | `envmgr use dev --shell powershell \| Invoke-Expression` | `envmgr deactivate --shell powershell \| Invoke-Expression` |
| cmd | `envmgr use dev --shell cmd > "%TEMP%\envmgr.cmd" && "%TEMP%\envmgr.cmd"` | same with `deactivate` |

A profile can also pull its variables from your config server (read-only; the API key goes in the OS credential store, never in the profile):

```bash
envmgr config login billing-service/dev --server https://config.demo.andradev.io   # hidden prompt
envmgr profile add dev --from-config billing-service/dev --server https://config.demo.andradev.io
eval "$(envmgr use dev)"      # exports the server's values (local `envmgr set` overrides win)
eval "$(envmgr refresh)"      # later: fetch again and update this shell (keeps it pinned or following)
envmgr config status          # key source, server answer, variable count, cache age (never values)
```

Servers can be named, like kubectl contexts, and read without a profile:

```bash
envmgr config server add home --url https://config.example.com
envmgr config get --app billing-service --env dev database.host   # one value
envmgr config get --app billing-service --env dev --format json    # everything (env, json, yaml)
eval "$(envmgr prompt zsh)"                                       # shows the profile and server in the prompt
```

Open shells do not see a change made on the server until you run `envmgr refresh`. The last successful response is cached for offline use. See [`.claude/docs/config-server.md`](.claude/docs/config-server.md).

A variable can also come from [gopass](https://github.com/gopasspw/gopass) (1.17.0 or newer, installed and set up by you; `envmgr secrets install` can install it, see Packages below). envmgr stores only the reference and reads the secret when you activate:

```bash
envmgr secrets ref dev API_KEY work/api/dev          # --field name reads one field
envmgr run dev -- some-command                       # the value reaches only this command
envmgr secrets check dev                             # is every reference in gopass (status, setup: see --help)
```

This keeps secrets off disk; after `use` the value is in your shell's environment. cmd cannot activate such a profile (use `run` or `shell`). See [`.claude/docs/secrets.md`](.claude/docs/secrets.md).

`envmgr current` shows the active profile. Details, quoting rules and limits: [`.claude/docs/profiles.md`](.claude/docs/profiles.md).

### Pick a profile for every open shell (tray and hook)

`envmgr select <profile>` records a machine-wide choice. Shells with the **hook** follow it on their next prompt; a shell that ran `envmgr use` is pinned until `envmgr follow`.

```bash
envmgr hook --install bash        # or zsh, fish, powershell; run once, then open a new shell
envmgr select dev                 # every following shell switches to dev
envmgr select --none
```

The hook never prompts: for a profile with secrets or a config-server source it gives up after a short budget (5 s, `ENVMGR_HOOK_TIMEOUT`), keeps the shell as it was and tells you to run `envmgr follow`.

#### Changed values reach open shells

With the hook installed, a change to the active profile (`envmgr set`, `envmgr unset`, or an edit of its file) is applied to open shells, pinned ones included. You do not need to source `.zshrc` or `.zshenv` again; plain `$VAR` has the new value. Removed variables are restored, and `envmgr deactivate` still brings back the values from before activation.

```bash
envmgr set dev MY_API_URL https://new.example.com   # in any shell
echo $MY_API_URL                                    # in a shell using dev: the new value
```

| Shell | When the new value shows up |
| --- | --- |
| zsh, fish | on the next command line |
| bash | at the next prompt (press Enter once); on the next command line with [bash-preexec](https://github.com/rcaloras/bash-preexec) |
| PowerShell | at the next prompt (press Enter once) |
| cmd | no hook: run `envmgr follow` or `use` again |

A running script or program keeps the values it has, and so do the other commands on the same line. Changes made only on a config server or in gopass are not noticed. A shell that was already open before you updated envmgr runs the old hook: reload its profile file once.

On Windows, `envmgr tray` shows a tray icon with a menu per profile (environment, hosts, both). It runs in the background and starts with Windows if you tick that option. See [`.claude/docs/tray.md`](.claude/docs/tray.md) and [`.claude/instructions/install-shell-hook.md`](.claude/instructions/install-shell-hook.md).

### Hosts file

envmgr only edits the lines between `# BEGIN envmgr` and `# END envmgr`; everything else is left byte for byte, and a timestamped backup is written before every change.

```bash
envmgr hosts add 10.0.0.5 api.dev.local --group dev --dry-run    # preview the diff
envmgr hosts add 10.0.0.5 api.dev.local --group dev              # needs an elevated shell / sudo
envmgr hosts list
envmgr hosts restore --list
```

A profile can carry hosts entries (`envmgr profile hosts add dev 10.0.0.5 api.dev.local`), applied only when you ask: `envmgr use dev --hosts`, `envmgr use dev --only hosts`, `envmgr hosts apply dev`. envmgr never elevates itself. See [`.claude/docs/hosts.md`](.claude/docs/hosts.md).

### Another machine

On the **parent**:

```bash
envmgr parent serve --addr 0.0.0.0:7788                                   # keep running
envmgr parent invite --name laptop --addr-public parent.example.com:7788   # prints: envmgr join <code>
envmgr parent profiles laptop
envmgr parent set laptop dev MY_API_URL https://api.dev.example.com
```

On the **child**: `envmgr join <code>`. It connects and keeps running in the background (since `1.0.0-beta.16`; `envmgr agent status`, `stop` and `start` control it, `envmgr agent service install` starts it when you sign in). The child dials the parent (it opens no port), pins the parent's certificate, and takes orders only from it. Codes are single-use and expire (since `1.0.0-beta.15` the admin panel's Machines page makes them too, and `parent serve --addr-public <host:port>` sets the address for all of them); `invite --read-only` makes a read-only child, `--allow-hosts` additionally lets the parent edit the child's hosts block; `envmgr parent revoke laptop` cuts it off. See [`.claude/docs/remote.md`](.claude/docs/remote.md) and [`.claude/instructions/connect-a-child.md`](.claude/instructions/connect-a-child.md).

Since `1.0.0-beta.6`: `envmgr parent serve --web` adds a web admin panel and HTTP API on the parent (login from `envmgr parent admin init`, API tokens from `envmgr parent token`, signed webhooks from `envmgr parent webhook`), and new invites let the parent collect a read-only inventory of the child (`--no-inventory` opts out). `envmgr parent service install` and `envmgr agent service install` install the hub and the agent as background services (tested with fakes only). See [`.claude/docs/admin-panel.md`](.claude/docs/admin-panel.md), [`.claude/instructions/admin-init.md`](.claude/instructions/admin-init.md) and [`.claude/instructions/admin-tokens-webhooks.md`](.claude/instructions/admin-tokens-webhooks.md).

Since `1.0.0-beta.12`: with `envmgr agent allow dotfiles` on the child the panel can check, pull and link its dotfiles; with `envmgr agent allow packages` the panel can ask the child for packages, which a person at the child reviews and installs with `envmgr packages pending approve` (the parent never installs anything itself); the panel signs in an admin with a username and, on a fresh hub, creates that admin from a first-run setup page with a one-time code that `parent serve --web` prints; with `envmgr agent allow config` on the child the panel can attach a config-server source to a profile (picked from the config servers saved on the panel, or typed), which the child fetches only after `envmgr config login --profile <p>` and `envmgr config accept <p>` there (`envmgr config detach <p>` removes it); `parent serve --web-behind-proxy <proxy-ip>` puts the panel behind Traefik or another reverse proxy on the default ports ([`.claude/instructions/panel-behind-proxy.md`](.claude/instructions/panel-behind-proxy.md)). See [`.claude/instructions/remote-dotfiles.md`](.claude/instructions/remote-dotfiles.md), [`.claude/instructions/remote-package-requests.md`](.claude/instructions/remote-package-requests.md) and [`.claude/instructions/config-source-from-panel.md`](.claude/instructions/config-source-from-panel.md).

### AI agents (MCP)

`envmgr mcp` lets an AI agent such as Claude Code or Claude Desktop look at envmgr on this machine over the Model Context Protocol (stdio). It is read-only and gives names, counts and flags, never values: profiles and their variable names, what `envmgr use` would set or unset, the selected profile, config-server cache age, the hosts block, dotfiles and packages status.

```bash
claude mcp add --transport stdio envmgr -- envmgr mcp
```

An MCP server cannot change your shell, so the agent can preview a profile switch but you still run `envmgr use` yourself. See [`.claude/docs/mcp.md`](.claude/docs/mcp.md) and [`.claude/instructions/mcp-server.md`](.claude/instructions/mcp-server.md) (Claude Desktop setup, trying it with a temp home).

### Dotfiles

Keep your dotfiles in a Git repository and describe where each file goes in its `.dotfiles.config.json` (comments allowed; other keys are ignored):

```json
{
  "links": [
    { "src": ".zshrc",   "dest": "~/.zshrc" },
    { "src": "nvim",     "dest": "~/.config/nvim" },
    { "src": "hyprland", "dest": "$HOME/.config/hypr", "os": ["linux"] },
    { "src": "zellij",   "dest": "~/.config/zellij", "requires": ["zellij"] }
  ]
}
```

```bash
envmgr dotfiles clone git@github.com:you/dotfiles.git    # clones to ~/dotfiles and registers it
envmgr dotfiles status                                   # ok / missing / conflict / wrong-link
envmgr dotfiles link --dry-run                           # then without --dry-run
envmgr dotfiles pull                                     # git pull --ff-only, then link
envmgr dotfiles unlink                                   # removes only what envmgr made, restores backups
```

A file already at a destination is moved to `<dest>.envmgr-bak-<timestamp>`, never deleted. On Windows symlinks need Developer Mode or an elevated shell; without them use `link --copy`. See [`.claude/docs/dotfiles.md`](.claude/docs/dotfiles.md).

### Packages (tested only in CI and containers)

Since `1.0.0-beta.2`. List the packages you want in `.envmgr.packages.yaml` (in your dotfiles repository or the envmgr home); envmgr installs them with this machine's own package managers.

```bash
envmgr packages plan --group base         # how this machine would install a group (reads files only)
envmgr packages plan git ripgrep          # catalog names, no file needed
envmgr packages search ripgrep            # look a name up in the built-in catalog
envmgr packages check                     # validate the file (--public: rules for sharing it)
envmgr packages adopt                     # make a copied setup your own (shows it, then asks)
envmgr packages install --plan --group base   # ask the managers, show the plan and its id; runs nothing
envmgr packages install --group base      # show every command, ask, then run them one at a time
envmgr secrets install                    # install gopass (and git; GnuPG is shown for you to install)
```

`install` shows every command first (those that run with `sudo` first) and runs only after you type `y`; sudo asks for your password itself and envmgr runs `sudo -k` afterwards. It never removes or upgrades anything, and leaves alone what is already installed. `--yes` runs unattended, but never for someone else's package file or a `--catalog`, and for the file in your dotfiles repository only for entries you confirmed once on this machine. Exit codes: 0 done, 1 something failed, 2 refused before anything ran, 3 something needs you, 130 interrupted. The setup wizard has a Packages step (`envmgr setup --step packages --groups base`), and the TUI's Secrets tab installs gopass with `i`.

**Known limits.** Real installs have run only on throwaway machines. On 2026-11-30 the GitHub workflow passed with apt (Debian, Ubuntu), dnf (Fedora only), pacman (Arch), nix, Homebrew (macOS arm64 and Linux), flatpak, choco, scoop and winget, with the sudo checks and the real gopass installs. The catalog sweep (every catalog entry) has never run. gopass is never installed with apt on Debian or Ubuntu, and envmgr does not install GnuPG. With choco in an administrator terminal, Windows PowerShell may load modules from your Documents folder as administrator; envmgr only warns. Windows installs ran only in an administrator terminal on a CI runner, macOS installs only on arm64, and no one has run the manual checks. See [`.claude/docs/packages.md`](.claude/docs/packages.md).

### Terminal UI

`envmgr tui` (or just `envmgr` in a terminal) opens an interactive screen to browse, edit and activate profiles, add gopass references (`s`), and check them in the Secrets tab (where `i` installs gopass when it is missing). To activate from it, run it through your shell as shown in [`.claude/docs/tui.md`](.claude/docs/tui.md).

## Shell completion

```bash
envmgr completion zsh --output ~/.envmgr-completion    # also bash, fish, powershell
```

Then source the file from your shell's startup file when it exists, after the completion system is loaded (zsh: `[[ -r ~/.envmgr-completion ]] && source ~/.envmgr-completion`). Without `--output` the script is printed on stdout. The script asks `envmgr` for the matches live, so it does not need to be regenerated when envmgr is updated.

In PowerShell, this loads it in the current session (add the line to `$PROFILE` to keep it); Tab cycles through the matches and Ctrl+Space lists them:

```powershell
envmgr completion powershell | Out-String | Invoke-Expression
```

Tab offers names from envmgr's local files, never values: profiles, their variables and hosts entries, config servers, and on a parent its children, their profiles and variables as of the last inventory, pending invites, API tokens and webhooks, and on a child the open package requests.

## Prompt and shell integrations

Since `1.0.0-beta.13`. They show `envmgr:<profile> cfg:<server>`, with `!` for a server with write access: names only, never values. envmgr only prints; you choose where it goes. Profile and server names also complete with Tab once shell completion is loaded.

```bash
eval "$(envmgr prompt zsh)"       # plain prompt: also bash; fish: envmgr prompt fish | source
                                  # PowerShell: envmgr prompt powershell | Out-String | Invoke-Expression
envmgr prompt status              # the same text for your own status bar (--format json)
```

**starship** (add once; `mkdir -p ~/.config` first if needed):

```bash
envmgr integration print starship >> ~/.config/starship.toml
```

**oh-my-zsh** (then add `envmgr` to `plugins=(...)`):

```bash
mkdir -p "${ZSH_CUSTOM:-$HOME/.oh-my-zsh/custom}/plugins/envmgr"
envmgr integration print oh-my-zsh > "${ZSH_CUSTOM:-$HOME/.oh-my-zsh/custom}/plugins/envmgr/envmgr.plugin.zsh"
```

**antidote** (in `.zsh_plugins.txt`), **zinit** and **fisher** install from this repository:

```text
andradev-io/environment-manager path:integrations/zsh
```

```bash
zinit ice pick"integrations/zsh/envmgr.plugin.zsh"; zinit light andradev-io/environment-manager
fisher install andradev-io/environment-manager//integrations/fish
```

**fish** without fisher, **Powerlevel10k**, **oh-my-posh** and **tmux**:

```bash
envmgr integration print fish > ~/.config/fish/conf.d/envmgr.fish
envmgr integration print powerlevel10k > ~/.envmgr.p10k.zsh   # the file says how to load it
envmgr integration print oh-my-posh                           # paste into a "segments" list (JSON)
envmgr integration print tmux >> ~/.tmux.conf
envmgr integration print tmux --shell zsh >> ~/.zshrc         # or bash, fish
```

The zsh and fish plugins can also show the right prompt, follow the selected profile and add `em`/`emu`/`emd`; all off by default, see the top of each file.

**Limits.**

- Never run: any of the fish code, and the antidote, zinit and fisher installs. Powerlevel10k and tmux were tried only with stand-ins. oh-my-posh was tried on Windows (26.20.1), starship (1.26.0) and oh-my-zsh in WSL. starship on PowerShell and macOS are untried.
- starship: a `format` without `$all` or the module shows nothing. Adding the block twice makes starship reject the whole config.
- Most printed files hold this machine's envmgr home: print them where they are used (for WSL, in WSL).
- starship's profile-only block starts no process; the optional profile-and-server one starts envmgr at every prompt (about 60 ms on Windows).
- tmux 3.0 or later (bash 4.4 or later inside it), no PowerShell part.

Details: [`.claude/docs/shell-integrations.md`](.claude/docs/shell-integrations.md).

## Updating

> **Windows, `1.0.0-beta.1` to `1.0.0-beta.3`:** `envmgr update` fails with `the downloaded binary does not run` and leaves your install unchanged. Fixed in `1.0.0-beta.4`: from those versions, install it with the Windows script under [Install](#install).

```bash
envmgr version             # version, commit and build date
envmgr update --check      # is there a newer release?
envmgr update              # download it and replace this binary
```

`update` asks GitHub Releases for the latest version (the newest beta while no stable release exists), downloads the archive for your OS and architecture, verifies its SHA-256 against the release's `checksums.txt`, and replaces the running binary. If `envmgr` is a symlink the real file is replaced and the link stays. On Windows the old `envmgr.exe` is renamed aside first, since a running executable cannot be overwritten. Set `GITHUB_TOKEN` to avoid API rate limits. Releases are cut by pushing a `vX.Y.Z` tag: see [`.claude/docs/releases.md`](.claude/docs/releases.md).

## Security notes

- No remote command execution: a parent can only list, read, write and delete profiles (and edit the child's hosts block when the child was invited with `--allow-hosts`).
- Join codes are single-use and expire; the transport is TLS 1.3 with the parent's certificate pinned by SHA-256 fingerprint.
- Admin panel: the web listener is off unless `--web` and refuses a non-loopback address until the admin has a password and TOTP; API tokens are stored hashed, expire within 366 days and can never reveal values, change grants or manage tokens; webhook payloads carry machine, profile and variable names, a child's error text and, for a failed login, the client IP, never values.
- The hosts file is only changed inside the envmgr block, with a backup; envmgr never elevates itself.
- Config-server profiles: the API key lives only in the OS credential store (or `ENVMGR_CONFIG_API_KEY`, sent only to `ENVMGR_CONFIG_URL` or a server in `ENVMGR_CONFIG_TRUSTED_SERVERS`), a server cannot set `PATH`, `LD_PRELOAD`, shell start-up or similar variables, the server must be `https` (plain `http` only for localhost), redirects are not followed, and a rejected key or a missing env never falls back to the cache.
- Dotfiles never delete a file envmgr did not create; what is in the way is backed up first.
- The MCP server (`envmgr mcp`) never returns values, secrets, reference paths or API keys; it only reads envmgr's files, starts no process and opens no network connection, and returns text from files or servers only under an `untrusted` field.
- Secret references store a gopass path, never the value; a parent machine has no access to a profile that has them.
- Profile files are stored with mode `0600` in `$ENVMGR_HOME` (default: your user config directory, `envmgr/`). Literal values are plain text: use a gopass reference for secrets you would not keep in a file readable by your account.

## Development

```bash
go vet ./...
go test ./...                       # symlink tests skip where the OS cannot create symlinks
```

On Windows without Developer Mode, run the symlink tests in WSL: `wsl go test ./internal/dotfiles`. Cross-compile with `make build_all` or package one release target with `scripts/package.sh <version> <os> <arch> <outdir>`.

To try the whole tool (server with web panel, a user machine and a config server) run `docker compose up --build -d`; see [`lab/README.md`](lab/README.md).

Project knowledge lives under [`.claude/`](.claude/): `docs/` explains what exists and why, `instructions/` has step-by-step how-tos, `plans/` holds task plans. Start from [`.claude/docs/README.md`](.claude/docs/README.md) and [`.claude/instructions/README.md`](.claude/instructions/README.md); every change updates them.

## License

[MIT](LICENSE)
