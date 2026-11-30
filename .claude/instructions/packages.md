# Install packages with envmgr, and test the install code safely

What exists and why: `.claude/docs/packages.md` (section "Install"). Plan: `.claude/plans/phase-5-package-install.md`.

**Before you start.** Real installs have run only on throwaway machines: the GitHub workflow passed on 2026-11-30 (every job except the catalog sweep, which has never run), and on 2026-11-29 the jobs `apt-debian`, `apt-ubuntu`, `dnf` (Fedora only), `pacman`, `nix`, `sudo-allowed`, `sudo-password` and `gopass-debian` passed in local podman containers (linux/amd64, images pinned in `images.sh`), which proved the apt, dnf and pacman preflights: a release build now installs with them. What was not covered: `.claude/docs/packages.md`, "What has run". Try real installs only on a throwaway machine or container.

## Install packages (as a user)

1. Write `.envmgr.packages.yaml` in your dotfiles repository or in the envmgr home (the packages commands print a starter example when no file is found). Check it:

   ```bash
   envmgr packages check
   ```

2. See what would happen. `packages plan` reads files only; `install --plan` also asks the managers read-only questions:

   ```bash
   envmgr packages plan --group base
   envmgr packages install --plan --group base      # prints the plan and its id; runs nothing
   envmgr packages install --print --group base     # the bare command lines; runs nothing
   ```

3. Install, in a terminal. envmgr shows every command (elevated ones first) and asks; only `y` runs:

   ```bash
   envmgr packages install --group base        # remembered for a later bare "envmgr packages install"
   envmgr packages install jq ripgrep          # catalog names (your file's mappings apply)
   envmgr packages install gh --via brew       # names with one manager only
   envmgr packages install --all --no-save
   ```

   - sudo asks for your password itself; envmgr never sees it and runs `sudo -k` after the last elevated command.
   - Run envmgr as yourself, never as `sudo envmgr ...` (refused, exit 2).
   - On Windows use a normal terminal for winget and scoop, an elevated one for choco. In an elevated terminal envmgr asks again before running winget or scoop as administrator (or takes `--allow-elevated`). Every choco plan warns that Windows PowerShell may load modules from your Documents folder as administrator.
   - Fresh apt system: add `--refresh` (a listed `sudo apt-get update` first). Without it, a name apt's package lists do not hold fails with that hint and nothing is installed.

4. Read the summary. Exit codes: 0 done, 1 something failed (the rest still ran), 2 refused before anything ran, 3 something needs you (the lines say what), 130 interrupted. Re-running is safe: what is installed is `present`.

5. Unattended, only after one reviewed run:

   ```bash
   envmgr packages install --yes --group base --accept-agreements      # choco, winget
   envmgr packages install --yes --group base --accept-repo-keys       # dnf, pacman
   ```

   - A package file in your dotfiles repository installs under `--yes` only entries you approved by confirming a run of the same file on this machine. Any change to the file asks again (exit 3 until you run it in a terminal once).
   - Someone else's file (one with an `origin` line) and `--catalog` never run under `--yes` or `--expect-plan` (exit 2). Review it in a terminal, or make the copy yours with `envmgr packages adopt`.
   - `--expect-plan <id>` runs only the plan you saw with `--plan` (same flags); it replaces only envmgr's question, so without `--yes` it still needs a terminal.
   - Remembered groups are never used or written with `--file` or `--catalog`: name the groups.

## gopass

```bash
envmgr secrets install --plan      # plan and id, on stderr; runs nothing
envmgr secrets install             # shows, asks, installs gopass, git, and GnuPG when no gpg is found
```

On Debian and Ubuntu envmgr never uses apt for gopass (the distro package of that name is another tool): it offers nix or Homebrew when one is installed, else prints the gopass setup instructions. git may still be installed with apt there (apt's preflight is proven); with missing package lists git fails and nothing is installed (exit 1). `secrets install` has no `--refresh`, although that failure's hint mentions it: run `sudo apt-get update` yourself first. GnuPG is always shown as something to install yourself. In the TUI's Secrets tab, `i` does the same. Details: `.claude/docs/secrets.md`.

## Test the install code (developers)

### Go tests: always safe

Every Go test uses fake runners, fake manager programs and faked probes; none starts a real package manager, sudo or gopass outside the gated real-gopass test.

```bash
go test -buildvcs=false ./internal/proc ./internal/packages/... ./commands/envmgr/packages/... ./commands/envmgr/secrets/install ./internal/setup/... ./internal/tui ./internal/platform
go test -buildvcs=false -tags envmgr_catalogci ./internal/packages/install
go test -buildvcs=false -tags envmgr_preflightprobe ./internal/packages/manager ./internal/packages/gopassinstall ./internal/setup/steps ./commands/envmgr/secrets/install
```

- The tagged runs build the test-only switches (catalog CI build; preflights treated as proven). Tests fail if a release workflow, the `Makefile` or a release script mentions either tag: never add them there.
- Keep test environments controlled: give fakes an explicit `PATH`, and never let a test find a real `apt-get`, `brew`, `choco`, `winget`, `sudo` or `gopass`.
- `aptPreflightProven`, `dnfPreflightProven` and `pacmanPreflightProven` (`internal/packages/manager/preflight.go`) are `true` since the container jobs of 2026-11-29 (I6, I7); `TestProbeTagFiles` pins that and that no other file sets them. A preflight for a new root manager stays unproven until its container job shows it working, refusals included. The engine's unproven path is tested with the test-only switch `Host.testUnproven`; never add a seam a release build could use to change proven state.
- The real-gopass test stays sandboxed: `ENVMGR_TEST_GOPASS=1 go test -count=1 ./internal/secrets/realgopass` (`gopass-references.md`).

### Real installs: throwaway machines only

The scripts in `scripts/ci/packages/` install real packages. Every one that can install anything refuses (exit 2, nothing written) unless `ENVMGR_TEST_PACKAGES=1` **and** it runs on a GitHub-hosted runner or inside a container made by `container.sh`. **Never run them on a developer machine.** `guard-test.sh` checks that refusal and is safe anywhere:

```bash
bash scripts/ci/packages/guard-test.sh      # with ENVMGR_TEST_PACKAGES unset
```

GitHub: `.github/workflows/packages.yml` (dispatch it by hand; tick `sweep` for the catalog sweep). Results per assertion (PASS, FAIL, GAP, NOTE) and the raw query outputs are uploaded as an artifact per job. It also runs on pull requests and pushes that touch the packages code, and weekly. A job can pass with a GAP line (an assertion that could not be checked), and `winget` is allowed to fail, so read its `assertions.txt`, not only the check mark.

### Local containers (podman in WSL)

The Linux jobs can run in local podman containers. Images are pinned by digest (`images.sh`); no image or package is downloaded without the owner's approval of the list (phase 5 plan, section 0).

1. Build the binaries on the host (Git Bash, or PowerShell running bash), linux/amd64, CGO off. This only runs `go build`:

   ```bash
   bash scripts/ci/packages/build-binaries.sh /c/temp/envmgr-ci-bin
   ```

   It writes `envmgr`, `envmgr-probe` (`envmgr_preflightprobe`), `envmgr-catalogci` (both tags) and a copy of the built-in catalog.

2. In WSL, see the images and what a run downloads (images about 469 MB once; packages inside the containers about 0.75 GB per full run, measured or estimated on 2026-11-29):

   ```bash
   bash scripts/ci/packages/local-podman.sh images
   bash scripts/ci/packages/local-podman.sh downloads
   ```

3. Pull the images only after the owner approved the list. `pull` shows them and asks:

   ```bash
   bash scripts/ci/packages/local-podman.sh pull
   ```

4. Run the jobs (default: `apt-debian apt-ubuntu dnf pacman nix sudo-allowed sudo-password gopass-debian`). `run` uses `--pull=never`, so it never downloads an image; the package managers inside the containers do download packages:

   ```bash
   ENVMGR_TEST_PACKAGES=1 bash scripts/ci/packages/local-podman.sh run --bin-dir /mnt/c/temp/envmgr-ci-bin --results /tmp/envmgr-ci-results
   ENVMGR_TEST_PACKAGES=1 bash scripts/ci/packages/local-podman.sh run --bin-dir /mnt/c/temp/envmgr-ci-bin apt-debian
   ```

   Nothing runs on the WSL machine itself except podman: no package manager, no sudo. The real-gopass jobs (`gopass-dnf`, `gopass-pacman`, `gopass-nix`) need Go in the container and run in GitHub CI only. Windows and macOS jobs cannot run locally.

5. Read `<results>/<job>/assertions.txt` (without `--results`, `<results>` is `./envmgr-ci-results-<time>`). A GAP means the assertion could not be checked; record it. A summary line `PASS` needs exit 0 and a non-empty `assertions.txt` copied out of the container. The apt, dnf and pacman preflights were proven this way (I6, I7 PASS with the probe build) on 2026-11-29; a new root manager's preflight may be set proven only in the change whose job shows the same.

   Last local run, 2026-11-29: `apt-debian`, `apt-ubuntu`, `dnf` (Fedora only), `pacman`, `nix`, `sudo-allowed`, `sudo-password` and `gopass-debian` passed (`gopass-debian` before the preflights were set proven; the changed job passed in the GitHub workflow on 2026-11-30).

### Manual checks still outstanding

Plan section 1.2, to be run on throwaway machines and recorded here as run or not run: a real sudo password prompt, Windows UAC prompts (winget installers, choco from a non-elevated shell), winget agreement prompts, scoop as a normal user, the TUI install action (`eval "$(envmgr tui)"` and the PowerShell pipe), Ctrl-C during a real install, WSL, derivative distros, arm64, Intel macOS, the flatpak polkit dialog, gopass with Gpg4win after a new terminal. None has been run.
