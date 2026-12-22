# Cut a release

Background and the asset contract: `.claude/docs/releases.md`. The remote is `origin` (`git@github.com:andradev-io/environment-manager.git`); until `safe.directory` is set in the global git config, git here needs `-c safe.directory=E:/repos/github/andradev-io/environment-manager`.

1. **Decide the version** (`vMAJOR.MINOR.PATCH`). Use a prerelease suffix (`v0.2.0-rc.1`) for a first run or risky change: it is marked prerelease. Once a stable release exists, `envmgr update` and the install scripts skip prereleases by default; until then they take the newest one.
2. **Docs**: add a `## <version>` section to `CHANGELOG.md` (what is in it, known limits), update the version named in the README beta note and in `site/src/content.ts` (`RELEASE`); for the first release that ships admin panel phase E, F or G, set `MIN_DOTFILES_VERSION` (`panel/src/api/phaseE.ts`, provisionally `1.0.0-beta.10`), `MIN_PACKAGES_VERSION` (`panel/src/api/phaseF.ts`, provisionally `1.0.0-beta.11`) or `MIN_CONFIG_VERSION` (`panel/src/api/phaseG.ts`, provisionally `1.0.0-beta.12`) to that release's version (without the `v`) and run the panel suite, and make sure README, `.claude/docs/` and `.claude/instructions/` match what ships (commands, flags, install). Update the indexes if you added files.
3. **Check locally** from an up-to-date `main`:
   ```bash
   go vet ./... && go test ./...
   make panel                                  # the admin panel UI (Node 22), as the release builds it
   ENVMGR_REQUIRE_PANEL=1 scripts/package.sh 0.2.0-rc.1 linux amd64 /tmp/envmgr-dist   # any os/arch: builds, packages, refuses the placeholder
   git checkout -- internal/web/dist/index.html   # make panel overwrote the committed placeholder: never commit it
   ```
   Extract the archive and run `envmgr version` and `envmgr --help`. Symlink tests skip on Windows without Developer Mode; run `wsl go test ./internal/dotfiles` for them.
4. **Tag and push** (the tag must point at a commit already on `main`):
   ```bash
   git tag -a v0.2.0 -m "v0.2.0"
   git push origin v0.2.0
   ```
5. **Watch the run**: `gh run watch --repo andradev-io/environment-manager` (workflow `release`). The `panel` job runs first and builds the admin panel UI; then all six `build` jobs must pass (each embeds the `panel-dist` artifact), then `release`.
6. **Check the release** (`gh release view v0.2.0`): six archives (`envmgr_0.2.0_<os>_<arch>.tar.gz|zip`) and `checksums.txt`, nothing else (no `panel-dist`); download one and `sha256sum -c --ignore-missing checksums.txt`; then replace the generated title and notes with the `CHANGELOG.md` section:
   ```bash
   awk -v v=0.2.0 '$0=="## "v{on=1;next} /^## /{on=0} on' CHANGELOG.md > /tmp/notes.md
   gh release edit v0.2.0 --repo andradev-io/environment-manager --title "envmgr 0.2.0" --notes-file /tmp/notes.md
   ```
   Then check that the released binary serves the real admin panel: extract the archive for this machine and, with a throwaway home (`export ENVMGR_HOME="$(mktemp -d)"`), run `./envmgr parent serve --addr 127.0.0.1:17777 --web --web-addr 127.0.0.1:17780` (spare ports, so a real hub on 7777 and 7780 is not in the way). Open `https://127.0.0.1:17780`, or from a second terminal with the same `ENVMGR_HOME` run `curl --cacert "$ENVMGR_HOME/parent/server.crt" https://127.0.0.1:17780/`: the page must be the built panel (the HTML loads files from `/assets/`), not `Admin panel UI not built`. With no admin in that home a release with admin panel phase G answers `/` with a 303 redirect to `/setup`: a browser shows the setup page (the code is in the hub's output), and for `curl` add `-L` or ask for `/setup` directly; an older release shows the login form. Stop the hub with Ctrl+C.
7. **Try the consumers against the new release**:
   - `curl -fsSL https://raw.githubusercontent.com/andradev-io/environment-manager/main/scripts/install.sh | ENVMGR_VERSION=0.2.0 ENVMGR_INSTALL_DIR=$(mktemp -d) sh` and the PowerShell equivalent (`$env:ENVMGR_VERSION='0.2.0'; $env:ENVMGR_INSTALL_DIR="$env:TEMP\envmgr-try"; irm .../install.ps1 | iex`); then run the installed `envmgr version`.
   - From an older installed build: `envmgr update --check`, then `envmgr update`, then `envmgr version`.

## If something goes wrong

- `package` fails with exit code 126: a script lost its executable bit (committing from Windows does not set it); fix with `git update-index --chmod=+x scripts/package.sh` and commit.
- `package` fails with `ENVMGR_REQUIRE_PANEL=1: no admin panel build to embed: <why>; run make panel first` (exit 1, no archive): `internal/web/dist` holds no panel build (`index.html` missing, the placeholder page, nothing loaded from `assets/`, or a loaded asset missing or empty). Locally, run `make panel` first. In the workflow, check the `panel` job's build and the build job's download and embed steps.
- `package` fails with `ENVMGR_REQUIRE_PANEL=1: the built envmgr does not embed <asset> from internal/web/dist` (`envmgr.exe` for windows): the binary does not carry the panel build that `internal/web/dist` holds, so the build did not embed that folder (check the `go:embed` line in `internal/web/embed.go`). Fix the build; do not drop the variable. `ENVMGR_REQUIRE_PANEL must be 1 or 0: <value>` (exit 2): the variable takes only `1` or `0`.
- A `panel` or `build` job fails: fix on `main`, delete the tag and any draft/partial release, tag again (below). Nothing is published until the `release` job runs.
- The `release` job fails while uploading (seen 2026-12-10: `HTTP 404` from `uploads.github.com` on one asset): check that no draft release is left, then `gh run rerun <run id> --failed`. The builds are not repeated.
- A bad release is out: `gh release delete v0.2.0 --cleanup-tag --yes --repo andradev-io/environment-manager`, then cut the fix as a new patch version. Do not move a tag that users may already have installed.
- Locally remove a tag: `git tag -d v0.2.0`.
