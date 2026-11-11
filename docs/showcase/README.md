# envmgr showcase

Every clip below is recorded from the real binary by a [VHS](https://github.com/charmbracelet/vhs) script (`*.tape` in this folder), in a throwaway sandbox: nothing touches your profiles, hosts file or dotfiles. Regenerate them with `docs/showcase/render.sh` (see [`.claude/instructions/record-showcase.md`](../../.claude/instructions/record-showcase.md)).

## Profiles: a value per environment, per shell

`use` prints shell code that the shell evaluates, so a profile applies to the current session only. `deactivate` puts back what was there before.

![profiles](media/profiles.gif)

## Terminal UI

`envmgr tui` (or bare `envmgr` in a terminal) browses and edits profiles. It draws on stderr, so `eval "$(envmgr tui)"` can still activate the profile you pick.

![tui](media/tui.gif)

![tui screenshot](media/tui.png)

## Variables from your config server

A profile can pull its variables (read-only) from the config server. The API key is kept in the OS credential store (here an environment variable, since the demo runs in a container), never in the profile. The last good response is cached, so it still works offline.

![config server](media/config-server.gif)

## Hosts file

Only the lines between `# BEGIN envmgr` and `# END envmgr` are ever changed, after a backup. `--dry-run` shows the diff first.

![hosts](media/hosts.gif)

## Dotfiles

Clone your dotfiles repo and link its files into place from the `links` manifest. Whatever is in the way is moved to a dated backup, never deleted.

![dotfiles](media/dotfiles.gif)

## Not recorded by a script

These need a real desktop or two machines, so they are captured by hand (see the shot list in the instruction above):

- the Windows tray icon and its per-profile menu (`envmgr tray`),
- the prompt hook following a tray selection across open shells,
- parent and child machines (`envmgr parent serve`, `envmgr join`).
