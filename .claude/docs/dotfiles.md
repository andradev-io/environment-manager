# Dotfiles (`envmgr dotfiles`)

The user's dotfiles repository stays the source of truth. envmgr clones it and links each file to where its tool expects it, safely and on Windows too. It is not a replacement for stow/chezmoi and does not install packages. Plan and rationale: `.claude/plans/dotfiles.md`; how-to: `.claude/instructions/dotfiles.md`.

## Manifest

The repository's `.dotfiles.config.json` (JSON, `//` and `/* */` comments allowed) gets a `links` section; every other key is ignored, so the repo's own package-manager data stays untouched.

```json
"links": [
  { "src": "nvim",   "dest": "~/.config/nvim" },
  { "src": ".zshrc", "dest": "~/.zshrc" },
  { "src": "hyprland", "dest": "$HOME/.config/hypr", "os": ["linux"] }
]
```

- `src`: relative to the repository, may not be absolute or leave it (`..`). A file or a directory. With every symlink resolved it must still be inside the (resolved) repository, else the entry is `refused`.
- `dest`: `~`, `$VAR`, `${VAR}` expanded (`~`, `$HOME` and `$USERPROFILE` always mean the `--home` folder, default the user's home, so an entry cannot reach another home than the one being checked; any other unset variable is an error); must be absolute afterwards. No two links share a destination, and no destination may equal or lie under another after expansion (`~/a` with `~/a/b`, `~/a` with `$HOME/a` or `~/b/../a`, `~/a` with `~/A` on Windows and macOS): such a manifest is refused as a whole.
- `os`: optional GOOS filter (`linux`, `windows`, `darwin`); other OSes show as `skipped`.

A stow-style "folder = package in ~" was rejected: the real repo maps `nvim/` to `~/.config/nvim`, `tmux/.tmux.conf` to `~/.tmux.conf`, so a manifest is required.

## Commands

`clone <source> [dest] [--link]`, `register <dir>`, `status [--check]`, `link [--dry-run] [--copy]`, `unlink [--dry-run] [--no-restore] [--force]`, `pull`. Global flags: `--dir` (repository, default the registered one), `--home` (what `~` means, default the user's home; used by tests).

State lives in `<ENVMGR_HOME>`: `dotfiles.json` (registered repository and its source) and `dotfiles-applied.json` (every destination envmgr created). A record holds `src`, `dest`, `mode`, `backup` (the original, restored by unlink: the oldest backup), and since the FX fixes optionally `newer_backups` (later backups of things found in the way; reported, never restored automatically), `real` (where `dest` really was when linked), `sum` (copies: fingerprint of what envmgr copied) and `intent` (a link that started and was not confirmed: `src`, `mode`, `backup`, `tmp`, `real`, and for copies the `sum` of the finished temp copy, saved before it is renamed into place). Records written by older versions have none of the new fields and load unchanged.

States (`status`): `ok`, `copied`, `missing`, `wrong-link`, `conflict`, `src-missing`, `skipped`, plus `refused` (breaks a safety rule below; never written) and `interrupted` (an earlier run stopped half way; `link` completes it, `unlink` undoes it). When a parent folder is a link or a junction, `status` and `link` print `(real path: ...)` next to the destination.

## Safety model

- Nothing is ever deleted that envmgr did not create. A destination that is a real file/directory or a link to something else is moved to `<dest>.envmgr-bak-<yyyymmdd-hhmmss>` first, then linked. If linking fails, the backup is put back, but only into an empty place; if that rename fails, the record keeps the backup path, the error line names it (`backup: ...`) and the next `link`/`unlink` uses it. Nothing is deleted to force a restore.
- Backups are never forgotten: re-linking an entry whose link the user deleted keeps the old backup as the restore target; when a second backup is made (the user put another file there), the oldest stays the restore target and the newer one is reported and listed in `newer_backups`.
- Each entry is saved as an intent (destination, source, mode, backup path) **before** anything is moved and confirmed after, so a killed run leaves an `interrupted` entry that the next `link` completes or `unlink` undoes. A copy is written to `<dest>.envmgr-tmp-<16 hex>` (random part, created exclusively) and renamed into place, so a partial copy never sits at the destination. After an interruption envmgr only does what it can show is its own: it removes a temp only when the record names it, it has exactly that form next to the destination, it is still where the intent put it (no parent swapped) and the guard allows it; it adopts a destination only when it is a link to the source or a copy whose fingerprint equals the `sum` saved before the rename. Anything else (a file the user put there, a folder named like a temp) is left alone and named in the output; the backup path stays recorded, so `link` backs the new thing up and `unlink` restores the original. `link` also refuses to complete an interrupted entry whose real path differs from the one recorded in its intent.
- Refused destinations (at plan time and again before every write): a filesystem root; the home folder (both `--home` and the user's real home when they differ) or a folder above it; anything at, above or inside a protected root: the repository, `ENVMGR_HOME`, and the planned tools folder (`%LOCALAPPDATA%\envmgr\tools`, `~/.local/share/envmgr/tools`, for each home; protected before it exists). Checks apply to the **real** path: existing parents are resolved (a link that leads nowhere or a non-folder is refused) and folders are compared by identity (`os.SameFile`), so links, Windows junctions, case and 8.3 names in the parents do not hide a match. An existing destination is also compared by identity with each of these folders and every folder above them (the destination itself is not followed: a link or junction there is what would be moved). On Windows a name that Windows would store or find under another name is refused: an element ending in a dot or a space (`home.` is `home`), an element with `:` (data streams) or a wildcard, and an existing last element written as its 8.3 short name (`HOME-F~1`). On Windows the final path comes from `GetFinalPathNameByHandle`, because `filepath.EvalSymlinks` no longer follows junctions (Go 1.23+).
- The plan can go stale while entries are written (an earlier entry can turn a parent into a link). So before each write (backup rename, creating parents, link, copy) the entry is inspected again and fails if its state or real path is not the previewed one; parents are resolved again after they are created. `unlink` checks the same rules before removing and restoring, and keeps an entry whose parent now leads somewhere else than when it was linked.
- Copy mode: a symlink inside a copied folder is copied as written only when its target is relative, stays inside the copied folder and resolves inside the repository; otherwise the entry is refused (a copied link pointing elsewhere would mean something else at the destination). A source that is itself a link is copied from where it resolves.
- `link` is idempotent: a correct link is left alone and creates no backup. A correct link that envmgr did not make is not recorded, so `unlink` will not touch it.
- `unlink` removes only recorded destinations that still match (a link to the recorded source, or for copies something that is not a link). A destination the user replaced, or a link retargeted elsewhere, is kept with a note. Then it restores the backup (`--no-restore` skips that) into an empty place only, and only when the recorded backup is a name envmgr gives a backup of that destination (`<dest>.envmgr-bak-...`, next to it); a record naming any other path is refused. Copies (`--copy`) are kept unless `--force`, since they may have been edited.
- `--dry-run` prints the same lines with a `would-` prefix and writes nothing.
- Entries fail independently; the exit code is 1 if any failed (a missing `src`, a refused entry, a symlink the OS refused...).
- `pull` is `git pull --ff-only` then `link`; it never merges or rewrites history. `clone` refuses a non-empty destination.
- Never elevates. On Windows, symlinks need Developer Mode or an elevated shell; the error says so and suggests `--copy`.

Limits: another process swapping a parent folder between the check and the write is not covered. Folders inside home such as `~/.ssh` are not protected: a repository may still name them openly as a destination, and the preview shows it, so linking a repository means trusting it. A link left inside a protected root by an older version is refused by `unlink` too; remove it by hand. There is no dotfiles lock yet (two `link` runs at once). The record file is envmgr's own state in `ENVMGR_HOME`: a hand-edited copy record (no `sum`, as records of older versions) still lets `unlink --force` remove whatever its `dest` names, if the rules above allow that destination (for example `~/.ssh`); old copy records cannot be told apart, so this is accepted.

## Code

`internal/dotfiles` (manifest + JSONC stripping + expansion, `BuildPlan`/`Apply`/`Unlink` in `link.go`, the containment rules in `guard.go` (`Guard`, `NewGuard`, `ToolsDir`), real paths in `realpath_*.go`, state files, git wrappers), `commands/envmgr/dotfiles` (cobra wiring and reporting). `BuildPlan` and `Apply`/`Unlink` take a `Guard`; `Options.Save` persists the record per entry.

## Tests

Unit tests on temp dirs (manifest parse/validation/expansion, states, backup, idempotence, unlink/restore, altered destination, copy mode, state round trip) and command tests through cobra (register, status, link, unlink, clone of a local repo, refused home destination, nested manifest, re-link keeping the backup). The FX regressions are in `internal/dotfiles/fx_test.go` (each failed on the code before the fix: re-link keeping the backup, half-way copy, dangerous destinations, nested destinations, the item 10 containment fixture with variants aimed at `~/.ssh`, `ENVMGR_HOME`, the tools folder, a source leaving the repository, an earlier link, a swapped parent, Windows junctions), `fx_round1_test.go` and `fx_round1_windows_test.go` (tester round 1: an interrupted copy never adopts a user file, foreign temps are left alone, `$HOME` follows `--home` and the real home is protected, hand-edited backups are not moved; Windows short names, trailing dots and spaces, identity check) and `fx_stages_test.go` (fault injection through the unexported `Options.fault` hook: a stop after each stage converges by `link` or by `unlink`, failed restore reported and recorded, old record files load, unlink with a swapped parent, copy-mode links). All tests use a temp home, repository and `ENVMGR_HOME`. The symlink tests skip where the OS cannot create symlinks (Windows without Developer Mode); run them on Linux (for example `wsl` with Go, with a temp `HOME`) to cover that path. Junction tests run on Windows only (`mklink /J` needs no special rights).

## Not done

`adopt <path>` (move an existing file into the repo and link it back: needs comment-preserving edits of the manifest); profiles choosing which links to apply; a parent controlling a child's dotfiles (would sit behind an explicit invite grant like `--allow-hosts`); package installation (the repo's own scripts do it); PowerShell's `$PROFILE` as a destination (write the explicit path).
