# Record the showcase

Background and decisions: `.claude/docs/showcase.md`.

## Regenerate everything

On Linux or WSL, from anywhere in the repo:

```bash
docs/showcase/render.sh            # all tapes
docs/showcase/render.sh tui        # one tape, by name
```

Needs Go and either `vhs` (with `ttyd`, `ffmpeg`) or `nix` (VHS and fonts are fetched; first run downloads a few hundred MB). From Windows: `wsl bash -lc 'cd /mnt/<drive>/path/to/repo && bash docs/showcase/render.sh'`.

Then look at the result before committing: GIFs open in a browser; to check the final frame of one: `ffmpeg -sseof -0.3 -i media/profiles.gif -frames:v 1 -update 1 last.png`.

## Change or add a clip

1. Copy a tape in `docs/showcase/` (`hosts.tape` is the simplest). Start with `Hide`, `source $SHOWCASE/setup.sh` (add `seed.sh` for demo profiles), `clear`, `Show`.
2. `Output docs/showcase/media/<name>.gif` — relative path only.
3. Keep the same `Set` block (font JetBrains Mono, Catppuccin Mocha) so clips look alike; size the height to the content.
4. Anything long-lived (a server) goes in the hidden part and is `disown`ed.
5. Use only sandbox paths (`$DEMO`, `$HOME`); never the real home.
6. `render.sh <name>`, view the last frame, then reference it from `docs/showcase/README.md` (and the README if it is a headline clip).

## Manual shots (not scripted)

Capture by hand (Windows: ScreenToGif or Snipping Tool) into `docs/showcase/media/` and link from `docs/showcase/README.md`:

1. Tray: `envmgr tray`, right-click menu with profiles (environment / hosts / both), a ticked profile.
2. Prompt hook: two open shells; `envmgr select dev` in one, the other switches on its next prompt.
3. Parent/child: `envmgr parent invite`, `envmgr join <code>` on the other machine, `envmgr parent profiles <child>`.

## Troubleshooting

- `could not start browser`: run as root without `VHS_NO_SANDBOX=true` (the script sets it) or Chromium is missing.
- 0-byte GIF, ffmpeg "unspecified size": no fonts for Chromium; set `FONTCONFIG_FILE` (see the docs file).
- `Invalid command: tmp`: an absolute path after `Output`/`Screenshot`.
