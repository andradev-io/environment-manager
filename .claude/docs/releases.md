# Releases, CI and self-update

Pushing a version tag builds every target and publishes a GitHub release; `envmgr update` and the install scripts consume it. Step by step: `.claude/instructions/cut-a-release.md`.

Files: `.github/workflows/ci.yml`, `.github/workflows/release.yml`, `scripts/package.sh`, `scripts/install.sh`, `scripts/install.ps1`; the Go side is `internal/buildinfo`, `internal/update`, `commands/envmgr/{version,update}`.

## Contract (do not change without changing the updater and the install scripts)

- **Tag**: `vMAJOR.MINOR.PATCH`, or with a suffix (`v1.2.0-rc.1`) for a prerelease. The release workflow triggers on those tag patterns only.
- **Targets**: linux, darwin, windows, each for amd64 and arm64 (six archives). `CGO_ENABLED=0`; the Windows tray (`fyne.io/systray`) builds without cgo, so all targets cross-compile from one Ubuntu runner.
- **Asset names**: `envmgr_<version>_<os>_<arch>.tar.gz` (linux, darwin) or `.zip` (windows). `<version>` has no leading `v` (`1.2.0`, `1.2.0-rc.1`). Each archive holds, at its top level, `envmgr` (`envmgr.exe`), `LICENSE` and `README.md`.
- **`checksums.txt`**: one release asset in `sha256sum` format (`<hex>  <filename>`), covering every archive.
- **Version injection**: `-ldflags "-s -w -X <module>/internal/buildinfo.Version=<version> -X ...Commit=<sha> -X ...Date=<RFC 3339>"`. A build without it reports the default version (`dev`), for example `go install` or `go build`.

## Workflow

`release.yml` runs three jobs, one after the other:

1. `panel` builds the admin panel UI once: setup-node 22 with the npm cache on `panel/package-lock.json`, then `npm ci` and `npm run build` in `panel/` (the steps of `make panel`; `npm run build` is `tsc -b && vite build`, so this job typechecks too, while lint and the vitest run are in `ci.yml` only). It uploads `panel/dist` as the artifact `panel-dist` and fails if there is nothing to upload.
2. `build`, a matrix of 6 jobs on ubuntu-latest, waits for `panel`. Each job downloads `panel-dist`, replaces `internal/web/dist` with it (the folder `go:embed` takes the panel from; in git it holds only the placeholder page), runs `scripts/package.sh "${GITHUB_REF_NAME#v}" <os> <arch> dist` with `ENVMGR_REQUIRE_PANEL=1` and uploads the archive as `envmgr_<os>_<arch>`. All six binaries embed the same panel files.
3. `release` (the only job with `contents: write`) downloads only the `envmgr_*` artifacts (`pattern: envmgr_*`; every file in `dist/` becomes a release asset, so `panel-dist` must stay out), writes `checksums.txt` with `sha256sum`, and runs `gh release create <tag> dist/* --generate-notes --verify-tag` (plus `--prerelease` when the tag contains `-`). Release notes are generated from the merged PRs and commits since the previous tag.

The placeholder guard is `ENVMGR_REQUIRE_PANEL=1` in `package.sh`. Before the build, `internal/web/dist/index.html` must exist, must not be the placeholder page (which holds the text `Admin panel UI not built`) and must load at least one file from `assets/`, each of them present and not empty. After the build, the binary must contain the name of each of those files (only that build's `index.html` and file list hold them). A failed check exits 1 and writes no archive, so that `build` job fails, `release` never runs and a release cannot ship the placeholder. The variable takes `1` or `0` (unset or empty means `0`); any other value exits 2.

Not run on GitHub yet (2026-12-09): both workflow files were parsed with strict keys and the jobs, step order, `needs`, the `ENVMGR_REQUIRE_PANEL` value and the download pattern were asserted; the embed and package steps' shell ran on copies of the source in Git Bash and in WSL, for all six targets, with a local `panel/dist` build standing in for the artifact (`panel/dist/` and `internal/web/dist/assets/` are git-ignored since `7b62a9c`; only the placeholder `internal/web/dist/index.html` is committed). Only a tag push proves the `panel` job on a runner (`npm ci`, `npm run build`), the artifact upload and download between jobs, the `pattern` filter of `download-artifact@v4`, and the release built from them.

`ci.yml`: on push to `main` and on pull requests, on ubuntu, windows and macos, builds the panel UI (typecheck, lint, tests, build) into `internal/web/dist`, then runs `go vet ./...` and `go test ./...`. The Linux job also checks the placeholder guard both ways, running `ENVMGR_REQUIRE_PANEL=1 scripts/package.sh 0.0.0 linux amd64 <dir>` twice: before the panel build, on the committed placeholder page, the script must exit 1 with the guard's `no admin panel build to embed` message and write no archive; after the embed step it must exit 0 and write `envmgr_0.0.0_linux_amd64.tar.gz` holding exactly `envmgr`, `LICENSE` and `README.md`. These two steps have not run on GitHub yet (2026-12-09); their shell ran in Git Bash on copies of the source. `go vet` is clean (the former `signal.Notify` warning in `helpers/spinner.go` was fixed by buffering the channel).

`scripts/package.sh <version> <os> <arch> <outdir>` builds and packages one target; it works in Git Bash on Windows (zip via `zip`, else `bsdtar`, else `python3`). Use it locally to check packaging. It embeds whatever `internal/web/dist` holds: without `make panel` first that is the placeholder page, and the script says so in a `note:` line on stderr but still packages (`go build` and `go install` embed the placeholder too). To package the way a release does, run `make panel` and then the script with `ENVMGR_REQUIRE_PANEL=1`. `make panel` leaves `internal/web/dist/index.html` modified in git: never commit it (`git checkout -- internal/web/dist/index.html` restores the placeholder).

## How the updater finds things

`envmgr update` asks the GitHub API (`releases/latest`, which skips prereleases and drafts; if that finds nothing because no stable release exists yet, the newest non-draft prerelease) for the newest release, compares versions as semver against the running one, picks the asset named for its own GOOS/GOARCH, downloads it and `checksums.txt`, verifies the SHA-256 and replaces the running binary. The install scripts (`install.sh`, `install.ps1`) use the same asset names and checksum file; they honor `ENVMGR_VERSION` (default latest) and `ENVMGR_INSTALL_DIR`. `GITHUB_TOKEN` is used for API requests when set. Behavior and limits of the updater itself: `self-update.md`.

## Versions and release notes

First release: `v1.0.0-beta.1` (2026-11-28), then `v1.0.0-beta.2` (2026-11-30), `v1.0.0-beta.3`, `v1.0.0-beta.4` and `v1.0.0-beta.5` (all three 2026-12-01), then `v1.0.0-beta.6` (2026-12-10, first with the admin panel) and `v1.0.0-beta.7` (nix bootstrap and two fixes) `v1.0.0-beta.8` (dotfiles `requires`) and `v1.0.0-beta.9` (`completion --output`), then `v1.0.0-beta.10` to `v1.0.0-beta.14` (`envmgr shell`), `v1.0.0-beta.15` (invites from the admin panel), `v1.0.0-beta.16` (the agent in the background), `v1.0.0-beta.17` (administrator rights only for the hosts file on Windows) and `v1.0.0-beta.18` (more Tab completion), all prereleases; `1.0.0` is reserved for the first stable release. The text of each release lives in the root `CHANGELOG.md`, one `## <version>` section; after the workflow publishes (with generated notes), replace title and notes with that section (`.claude/instructions/cut-a-release.md`).

## Limits

- Archives are not code-signed or notarized (macOS Gatekeeper and Windows SmartScreen may warn on a browser download); integrity is the SHA-256 from the same release, which protects against corruption, not against someone who can edit the release.
- Only the six targets above; 32-bit and BSD builds from the Makefile are not released.
- A tag cannot be reused for different content: delete the release and tag and cut a new patch version.
