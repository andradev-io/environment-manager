# Showcase

User-facing GIFs and screenshots: two in the top README, the full gallery in
`docs/showcase/README.md`. How to regenerate: `.claude/instructions/record-showcase.md`.

## Layout (`docs/showcase/`)

- `*.tape` — one [VHS](https://github.com/charmbracelet/vhs) script per clip: `profiles`, `tui` (also writes `media/tui.png`), `config-server`, `hosts`, `dotfiles`.
- `setup.sh` — sourced (hidden) by every tape: sandbox under `/tmp/envmgr-demo` (`HOME`, `ENVMGR_HOME` redirected, PATH to the freshly built binary, short prompt). `seed.sh` adds demo profiles for the TUI.
- `fake-config-server.py` — stand-in for the config server (`GET /config/billing-service/dev?format=env`, key `cfs_demo_readonly`), used by the config tape; also handy for manual tests.
- `render.sh` — builds envmgr, finds `vhs` (or fetches it with nix), renders all tapes or the named ones into `media/`.
- `media/` — the committed GIFs/PNG (a few hundred KB each).

## Decisions

- Recorded from the real binary on Linux (bash), so output is real, not mocked. Windows-only features (tray) and multi-machine flows are manual.
- Sandbox only: the demos never read or write the user's real profiles, hosts file or dotfiles.
- The config tape uses `ENVMGR_CONFIG_API_KEY` because a container has no OS keychain; the key is a made-up demo value.
- Media is committed (GitHub renders it in the README). Re-render after a change that alters visible output (messages, TUI layout).

## Pitfalls hit

- VHS `Output`/`Screenshot` paths must be relative (a leading `/` is a parse error), so tapes run from the repo root.
- Chromium (VHS) needs `VHS_NO_SANDBOX=true` as root (default WSL user); `render.sh` sets it.
- The nix Chromium finds no fonts and VHS then produces empty frames ("Could not find codec parameters ... unspecified size", 0-byte GIF); `render.sh` builds a fontconfig with DejaVu and JetBrains Mono and exports `FONTCONFIG_FILE`. The tapes set `FontFamily "JetBrains Mono"`.
- `pacman` in the WSL Arch was stale (404s on mirrors); nix was used instead of upgrading the system.
- A backgrounded server in a tape must be `disown`ed or the shell prints a "Terminated" job line.

## Not done

CI regeneration, the tray/prompt-hook/parent-child clips (manual), a Windows PowerShell clip.
