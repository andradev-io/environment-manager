# Shell and prompt integrations

Asked by the owner on 2026-12-24: plug envmgr into the tools people already use (starship, oh-my-zsh and others).
Plan only; nothing built.

## What exists

- `envmgr prompt zsh|bash|powershell` shows `envmgr:<profile> cfg:<server>[!]`. The prompt never runs envmgr
  (`commands/envmgr/prompt/snippet.go`). No fish snippet.
- `envmgr hook <shell>` follows the selected profile (bash, zsh, fish, PowerShell).
- `envmgr completion <shell>` is cobra's default command. Profile and server names are not completed
  (no `ValidArgsFunction` in `commands/`).
- `ENVMGR_PROFILE` alone is enough for a tool that can read an environment variable.

## Rules for every integration

- Same words, same order as `envmgr prompt`: profile, then server, `!` for write access.
- Same server precedence: `$ENVMGR_CONFIG_SERVER`, `$ENVMGR_CONFIG_URL` (shown as `env-url`), current file.
- Names only, filtered to `[A-Za-z0-9._-]`. Never values, URLs or keys.
- Never edits a shell profile or a tool's config. envmgr prints; the user pastes or redirects.
- A missing or old `envmgr` leaves the shell working and silent.
- Prefer no process per prompt. Where a tool forces one, measure it first (step 1).

## Steps

1. **`envmgr prompt status`** (`--format text|json`): prints the segment, or nothing, exit 0. No network, no secret
   reads. Go tests run the same cases as the snippet tests, so the two cannot drift. Then measure process start on
   Windows and Linux and record the numbers here.
   - Built (2026-12-25). Text is the segment without color; `--format json` is
     `{"segment","profile","server","write"}`; nothing to show prints nothing in both.
   - Process start, `prompt status` with a profile and a current server, warm, Ryzen 9 5900X:
     - Windows 11 (go1.26.12, Defender real-time on): median 60-63 ms in three runs of 50 (min 52, p90 63-70;
       one earlier, busier run 81-96 ms). `cmd /c exit` on the same machine: 22 ms.
     - Linux (WSL2 archlinux, cross-built binary, run from `/tmp`): median 9 ms (min 6, p90 12-14), 50 runs.
       `/bin/true`: 1 ms.
   - So on Windows a process per prompt is noticeable: keep `custom.envmgr` in starship opt-in, as step 3 says.
2. **Completion of names:** `ValidArgsFunction` for profile arguments and `config server use|remove`. Reads local
   files only. Useful to every shell without any plugin.
3. **`envmgr integration print <tool>`**: writes an integration file to stdout from files embedded in the binary,
   so it matches the installed version. First tools: `starship`, `oh-my-zsh`.
   - `starship`: an `[env_var.ENVMGR_PROFILE]` block (no process, profile only) and a commented
     `[custom.envmgr]` block calling `prompt status` (profile and server).
   - `oh-my-zsh`: `envmgr.plugin.zsh`, for `$ZSH_CUSTOM/plugins/envmgr/`. Defines `envmgr_prompt_info` for themes,
     loads completion, and reuses the `prompt zsh` read logic. Off unless set with `zstyle`: the right-prompt
     indicator, the hook, aliases.
4. **Docs:** `.claude/docs/shell-integrations.md` with its index line, README section, CHANGELOG.
5. **Later, on demand:** Powerlevel10k segment, oh-my-posh segment, fish (prompt snippet and a fisher plugin),
   tmux status line, install through zinit or antidote straight from the repo.

## Open questions

- Aliases: which ones, if any? Proposed: none by default; `em`, `emu` (use), `emd` (deactivate) when enabled.
- A separate plugin repo (easier for plugin managers) or this one? Proposed: this one until asked.
- Red for write access in starship: a module has one style; check whether custom output may carry its own color.
- Upstream listing (oh-my-zsh, a native starship module): not attempted; revisit with users.

## Done means

- Each printed file tried in the real tool (starship in zsh and PowerShell; oh-my-zsh), in a throwaway container or
  temp home, never the owner's shell profiles.
- `go vet` and `go test ./...` pass.
