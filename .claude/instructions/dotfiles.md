# Set up and use your dotfiles with envmgr

Background and safety model: `.claude/docs/dotfiles.md`.

## 1. Describe what goes where

In the dotfiles repository, add a `links` section to `.dotfiles.config.json` (keep its other keys):

```json
"links": [
  { "src": ".zshrc",              "dest": "~/.zshrc" },
  { "src": "nvim",                "dest": "~/.config/nvim" },
  { "src": "tmux/.tmux.conf",     "dest": "~/.tmux.conf" },
  { "src": "hyprland",            "dest": "~/.config/hypr", "os": ["linux"] },
  { "src": "zellij",              "dest": "~/.config/zellij", "requires": ["zellij"] }
]
```

`"requires"` lists commands that must be on `PATH`; while one is missing the entry shows as `skipped` (`needs zellij, which is not installed`) and nothing is linked, and the next `link` or `pull` links it once the tool is installed. It takes bare command names only (no path, spaces or leading dash) and envmgr only looks them up, it runs nothing. A shell without the tool's folder on `PATH` (for example `~/.nix-profile/bin` in a non-login `ssh host command`) counts the tool as missing.

A destination may use `~`, `$HOME`, `$USERPROFILE` (all three mean the `--home` folder), `$XDG_CONFIG_HOME`, `$XDG_DATA_HOME`, `$XDG_STATE_HOME`, `$XDG_CACHE_HOME`, `$APPDATA` and `$LOCALAPPDATA` (`$NAME` or `${NAME}`). Any other variable refuses that entry. Network (`\\host\share`, `//host/share`), device (`\\?\`, `\\.\`) and NT (`\??\...`) paths are refused, and on Windows so are device names (`NUL`, `CON`, `COM1`, `nul.txt`...) in a destination or `src`.

Take the destinations from the repo's own `scripts/zsh/init/*.zsh` (the `create_symbolic_link` calls) if it has them.

## 2. Get the repository

```bash
envmgr dotfiles clone git@github.com:you/dotfiles.git          # to ~/dotfiles, registered
envmgr dotfiles clone <source> /path/to/dest --link             # and link right away (asks first)
envmgr dotfiles register /path/you/already/have                 # use an existing checkout
```

## 3. Look before linking

```bash
envmgr dotfiles status          # ok / copied / missing / conflict / wrong-link / src-missing / skipped / refused / interrupted
envmgr dotfiles link --dry-run  # shows backups it would make
```

## 4. Link, update, undo

```bash
envmgr dotfiles link            # backs up anything in the way as <dest>.envmgr-bak-<time>
envmgr dotfiles pull            # git pull --ff-only, then link (asks when the links changed)
envmgr dotfiles unlink          # removes only what envmgr made, restores the backups
```

### When `pull` or `clone --link` asks

They link only links you approved. When the manifest's `links` changed since you last approved them (or on the first run), they list the change and ask:

```text
envmgr: the links of /home/me/dotfiles/.dotfiles.config.json changed since you approved them:
  + ~/.zshenv (/home/me/.zshenv) <- zsh/.zshenv  [sensitive]
  ~ ~/.config/nvim (/home/me/.config/nvim) <- nvim2 (was <- nvim)
  - ~/.tmux.conf <- tmux/.tmux.conf (no longer in the manifest; envmgr does not unlink it)
  Approve these links and link them? [y/N]
```

1. Check each `+` and `~` line in the repository (`git -C <repo> log -p -- .dotfiles.config.json`, and the source files) before saying yes. Nothing is shown of what the files hold.
2. A `[sensitive]` entry (shell start files, `~/.ssh`, `~/.gitconfig`, PowerShell profiles, `~/.npmrc`, `~/.aws`... full list in `.claude/docs/dotfiles.md`) is refused until you pass `--allow-sensitive`: `envmgr dotfiles pull --allow-sensitive` (it still asks).
3. In a script or cron job there is nobody to ask: add `--yes` (and `--allow-sensitive` if needed) only for a repository you trust; without them the command links nothing and exits 2. Exit 0 after a "no", 130 after Ctrl-C.
4. `envmgr dotfiles link` (by name) does not ask and approves what it links, so `envmgr dotfiles status` then `link` is the manual way to review. An unchanged manifest links without a question. After upgrading from a version without approvals, entries envmgr already linked count as approved.

`setup --yes --link` links a sensitive entry only once it was approved (by `pull`, `link` or an attended `setup`); otherwise it lists it for you.

## Windows

Symlinks need Developer Mode (Settings, For developers) or an elevated shell; envmgr does not elevate. Without them: `envmgr dotfiles link --copy` (copies are kept by `unlink` unless `--force`, since you may have edited them).

## Try it without touching your real home

```bash
export ENVMGR_HOME=$(mktemp -d)
envmgr dotfiles register ~/dotfiles
envmgr dotfiles link --home "$(mktemp -d)" --dry-run
```

`--home` changes what `~` means. The state files go under `ENVMGR_HOME`.

## Troubleshooting

- `.dotfiles.config.json not found` / `no "links"`: add the section (step 1).
- `.dotfiles.config.json: line N: invalid character ...`: a JSON mistake (a missing comma, a stray quote) at that line; fix it there. `//` and `/* */` comments are allowed.
- `A required privilege is not held by the client`: Windows symlink rights; see above.
- `dest uses $X, which is not set`: define the variable or use `~`.
- `dest uses $X, which envmgr does not expand (only ~, $HOME, ...)`: only the listed path variables are expanded (since the second security round). Write the path with `~` or one of them; the variable's value is never read.
- `dest ... is a network (UNC) or device path` / `... is a link to \\host\share, a network (UNC) or device path; envmgr does not follow it`: envmgr never looks up a network path from a manifest (on Windows that can send your credentials to that host). Use a local destination, or remove the link in the path. A home that is itself on a share (`--home \\srv\share\me`) may hold destinations.
- `the clone source uses a git remote helper ("<name>::")`: clone from a URL, an scp-style `user@host:path` or a path instead.
- `a remote of the repository uses a git remote helper ("<name>::") ...: remote.origin.url is ...` (`pull`): change that remote URL (`git -C <repo> remote set-url origin <url>`), or run `git pull` yourself if you trust it.
- `names the Windows device NUL` / `is a Windows device name`: Windows opens a device for such a name in any folder; rename the file or the destination.
- `the copied folder holds a junction or another special file` (`--copy`): replace the junction in the repository by a relative symlink or the files themselves.
- `refused: the repository folder ... is inside ENVMGR_HOME` (or the tools folder, your home, a folder above it, `is a filesystem root`): clone or register into a folder inside your home, such as `~/dotfiles`. The setup wizard shows the same refusal in `--plan` for `--dotfiles-dir` or `--dotfiles <folder>`.
- A destination shows `conflict`: it is a real file envmgr did not create; `link` will back it up and replace it.
- A destination shows `refused`: it is a filesystem root, your home or a folder above it, or at, above or inside the repository, `ENVMGR_HOME` or the envmgr tools folder; or its `src` leads outside the repository (a committed symlink). Change the manifest; envmgr never writes there.
- `one destination is the other or inside it`: two links write to the same place or one inside the other (`~/a` and `~/a/b`); give each its own destination.
- `(real path: ...)` after a destination: a parent folder is a link or junction, so the entry is really written there. Check it is where you expect before linking.
- A destination shows `interrupted`: an earlier `link` was stopped half way. `envmgr dotfiles link` completes it; `envmgr dotfiles unlink` undoes it and puts the original back. The detail names where the original is.
- `putting the original back failed ... it is at <path>`: the original is safe at that path and recorded; run `link` again, or `unlink` to restore it, or move it back by hand.
- `left <path> alone (...)` or `... is not something envmgr can show it made`: after an interrupted link, envmgr found a temp or a destination it cannot prove it created (for example a file you put there). It does not delete it: `link` backs it up like any conflict, `unlink` leaves it. Look at it and remove it yourself if you do not need it.
- `name "x." ends with a dot or a space` / `is another name (a short 8.3 name)` (Windows): write the destination with its full, exact name.
- `the record names ... as the backup, which is not a name envmgr makes`: `dotfiles-applied.json` was edited by hand; envmgr only restores `<dest>.envmgr-bak-...` files next to the destination. Fix the record or restore by hand.
- `another envmgr is changing the dotfiles record right now`: another `link`, `unlink`, `clone` or `register` is running. Wait for it and run the command again; nothing was written. The lock goes away when that process ends, also if it was killed; do not delete `dotfiles.lock` by hand. After `clone` with this error the folder was cloned but not registered: run `envmgr dotfiles register <dir>`.
- `... is a link or junction that cannot be followed` (Windows): a parent of the destination is a link or junction envmgr cannot open; fix or remove it.
- `the links in the dotfiles manifest changed since they were last approved ... nothing was linked` (exit 2): no terminal to ask; review the change and run again in a terminal, or with `--yes`.
- `the changed links include sensitive destinations ... nothing was linked` (exit 2): check the `[sensitive]` lines, then run again with `--allow-sensitive`.
- `the dotfiles manifest changed after it was reviewed`: someone changed it while you answered; run the command again.
- `the dotfiles approval record cannot be used (...dotfiles-approved.json: ...)`: the file was edited or damaged; delete it and every link is reviewed again (entries already linked count as approved).
- A destination shows `refused ... gopass's configuration` / `the password store` / `GnuPG's home`: envmgr never links into (or over a folder holding) gopass's and GnuPG's folders; manage them outside the dotfiles repository.
- git in `pull`/`clone` ignores `GIT_SSH_COMMAND`, `GIT_SSH` and other `GIT_*` variables, and runs no hooks: set `core.sshCommand` in your git config if you need another ssh command; run `git lfs pull` yourself for LFS files.
- `changed since it was checked`: something changed between the preview and the write (often an earlier entry of the same manifest); run `status` and look at the real paths.
