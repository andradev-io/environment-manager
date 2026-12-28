# Shell and prompt integrations

envmgr plugs into tools people already use: prompts (starship, oh-my-posh, Powerlevel10k), zsh plugin managers,
fish and tmux. Plan and recorded decisions: `.claude/plans/shell-integrations.md`. Adding one:
`.claude/instructions/add-integration.md`. First released in `v1.0.0-beta.13`.

## Rules for every integration

- Same words, same order as `envmgr prompt`: `envmgr:<profile> cfg:<server>`, `!` for write access.
- Server: `$ENVMGR_CONFIG_SERVER`, else `$ENVMGR_CONFIG_URL` (shown as `env-url`), else
  `<envmgr home>/config-server.current`. Access is only known from that file.
- Names only, filtered to `[A-Za-z0-9._-]`. Never values, URLs or keys.
- envmgr only prints; it never edits a shell profile or a tool's config.
- A missing or old `envmgr` leaves the shell working and silent.
- No process per prompt where the tool allows it.

## Commands

- `envmgr prompt zsh|bash|fish|powershell`: snippet for the startup file. It starts envmgr once, when the shell
  starts. zsh and fish show the text on the right, bash and PowerShell after the prompt.
- `envmgr prompt status [--format text|json]`: the segment without color, for tools that run a command. Nothing to
  show prints nothing (both formats), exit 0. JSON: `{"segment","profile","server","write"}`. No network, no secret.
- `envmgr integration print <tool> [--shell zsh|bash|fish] [--portable]`: an integration file on stdout, from files
  embedded in the binary. `--shell` is for `tmux` only; `--portable` for `oh-my-zsh` and `fish` only.
- Tab completion of profile names, config server names (`config server use|remove`) and `--server` values comes with
  `envmgr completion <shell>` (`commands/envmgr/internal/complete`). Local files only; errors complete nothing.
  Since `v1.0.0-beta.18` also: variable names (`set`, `unset`, `secrets ref`), hosts entries (`profile hosts remove`), `<app>/<env>`
  (`config logout`), open request ids (`packages pending show|approve|reject`) and, on a parent
  (`commands/envmgr/parent/complete.go`), children, their profiles and variables as of the last inventory, invite
  and token names and webhook ids. A name outside `A-Z a-z 0-9 _ . : % / -`, or starting with `-`, is never
  offered: a child is untrusted and the shell puts a completion on the command line. A new command that takes a
  name should complete it.

## Tools

| Tool | What is printed | Process per prompt |
| --- | --- | --- |
| `starship` | `[env_var.ENVMGR_PROFILE]` (profile only) and a commented `[custom.envmgr]` calling `prompt status` | none; one with `custom` (about 60 ms Windows, 10 ms Linux) |
| `oh-my-zsh` | `envmgr.plugin.zsh`: `envmgr_prompt_info`, completion; `rprompt`, `hook`, `aliases` by `zstyle ':omz:plugins:envmgr'`, off by default | none |
| `fish` | `conf.d` plugin: `envmgr_prompt_info`; `envmgr_rprompt`, `envmgr_hook`, `envmgr_aliases` set to `yes`, off by default | none |
| `powerlevel10k` | `prompt_envmgr` segment; no `instant_prompt_envmgr` (its cache could show a stale profile) | none |
| `oh-my-posh` | one `text` segment as JSON (`.Env`, `readFile`), pasted into `segments` | none |
| `tmux` | without `--shell`, a `status-right` line; with it, the part for the shell inside tmux | up to two `tmux` per command line |

Aliases: `em` (envmgr), `emu` (use), `emd` (deactivate). `emu` and `emd` evaluate the output only when it is shell
code.

- **Embedded home:** the `fish`, `oh-my-zsh`, `powerlevel10k`, `oh-my-posh` and `tmux --shell` output holds the
  envmgr home of the binary that printed it (`ENVMGR_HOME` still wins at run time): print it on the system that uses
  it (for WSL, in WSL). `starship` and the tmux config lines embed nothing. `--portable` finds the default home when
  the file is loaded.
- **Committed plugins:** `integrations/zsh/envmgr.plugin.zsh` and `integrations/fish/` (conf.d and completions) are
  the `--portable` output, for antidote, zinit and fisher. `TestCommittedFiles` fails when they drift. Their install
  lines work only once `integrations/` is on the default branch.
- **Reuse:** the zsh and fish read code comes from `commands/envmgr/prompt` (`ZshParts`, `ZshFill`, `FishFill`).
  The oh-my-posh template is its own copy of the rules.
- **Right prompt in fish:** `prompt fish` and the plugin wrap `fish_right_prompt` at the first prompt. A right
  prompt redefined later loses the segment until the file is sourced again.
- **zsh `PROMPT_BANG`:** `!` is doubled in `prompt zsh` and the plugin.
- **tmux (3.0 or later):** the server cannot see a pane's environment, so the pane's shell sets the pane option
  `@envmgr` and the status line only reads it. The option is cleared before each command line and set after it, so
  nested shells, ssh and `exec` show nothing. bash needs 4.4 (`PS0`). No PowerShell part. Sourcing the config again
  adds a second copy (`set -ga`).

## Limits

- starship: a `format` without `$all`, `$env_var`/`$custom` or the module hides the block. Adding the block twice is
  a duplicate TOML key and starship drops the whole config.
- starship `custom.envmgr` has one style: `prompt status` prints no color, only `!` marks write access.

## Verification

Tried in the real tool:

- oh-my-posh 26.20.1 on Windows (`TestOhMyPoshSegment`; skips without oh-my-posh).
- starship 1.26.0 and oh-my-zsh, including the committed zsh plugin, on Linux in WSL with a temporary home.

Tried only with stand-ins: Powerlevel10k (a fake `p10k` in zsh) and the tmux zsh and bash parts (a fake `tmux`).

Never run or tried:

- **All the fish code** (`prompt fish`, the fish plugin and completions, `tmux --shell fish`). CI does not run it
  either; the CI fish job only covers the `use`/`deactivate` emitter.
- antidote, zinit and fisher installs (their subdirectory syntax was only checked in their docs and sources).
- tmux and Powerlevel10k themselves.
- starship on PowerShell; anything on macOS by hand; tab completion by keypress.

The shell tests skip where the shell is missing.
