# Build the admin panel UI (`make panel`)

The panel is a Vite + React + MUI app in `panel/`. The Go binary embeds whatever is in `internal/web/dist/` (`go:embed`), so the UI must be built and copied there before `go build` for the panel to serve the real app; without it the binary compiles fine and serves the committed placeholder page.

## Local build

```sh
make panel
```

The target runs, in order:

1. `cd panel && npm ci` — exact install from `panel/package-lock.json` (Node 22).
2. `npm run build` — production build into `panel/dist/` (`tsc -b && vite build`, so it typechecks too; lint and the tests run separately, see below).
3. copy `panel/dist/*` into `internal/web/dist/` — the directory `go:embed` picks up.

Then build and run as usual:

```sh
make build
.bin//envmgr parent serve --web   # default --web-addr 127.0.0.1:7780
```

To rebuild the UI after a change, re-run `make panel` and `make build`.

The build output is never committed: `panel/dist/` and `internal/web/dist/assets/` are git-ignored, and only the placeholder `internal/web/dist/index.html` is committed. `make panel` overwrites that file, so git shows it as modified afterwards; do not commit it. To go back to the placeholder, restore it:

```sh
git checkout -- internal/web/dist/index.html
```

The ignored files stay on disk (a later `go build` embeds them too); the placeholder page loads none of them.

## Without building the UI

A plain `go build` (and `go test ./...`) works with only the committed placeholder: `internal/web/dist/index.html` says the UI is not built. Nothing in the Go code needs node.

## Panel-only checks

```sh
cd panel
npm ci            # first time
npm test          # vitest behaviour tests
npm run typecheck # tsc --noEmit
npm run lint      # eslint
npm run build     # production build into panel/dist/
```

## CI

The `ci.yml` test job builds the panel before vet/test: setup-node 22 with the npm cache keyed on `panel/package-lock.json`, then the same steps as `make panel`. On Linux it also runs `scripts/package.sh` with `ENVMGR_REQUIRE_PANEL=1` twice: before the panel build it must refuse the committed placeholder (exit 1, no archive), and after the embed step it must package (exit 0, an archive holding `envmgr`, `LICENSE` and `README.md`); details in `.claude/docs/releases.md`. Those two steps have not run on GitHub yet. A change that only touches Markdown still skips CI (the rule is unchanged).

The release workflow (`release.yml`) builds the panel too, so release archives embed the real UI. Its `panel` job (setup-node 22, the same npm cache, `npm ci`, `npm run build` in `panel/`) uploads `panel/dist` as the artifact `panel-dist`; since `npm run build` runs `tsc -b`, it typechecks, while lint and the vitest run stay `ci.yml`-only. Each of the six build jobs downloads that artifact, replaces `internal/web/dist` with it and runs `scripts/package.sh` with `ENVMGR_REQUIRE_PANEL=1`, which refuses (exit 1, no archive) a missing or placeholder `index.html`, one that loads nothing from `assets/`, a missing or empty asset, and a binary that does not embed the assets. The release job takes only the `envmgr_*` artifacts, so `panel-dist` never becomes a release asset. Details and messages: `.claude/docs/releases.md` and `.claude/instructions/cut-a-release.md`. None of this has run on GitHub yet: only a tag push proves the `panel` job, the artifact hand-off and the release.

## Troubleshooting

- `vite build` warns the JS chunk is large (~550 kB): expected for a single-bundle MUI app; code-splitting is a later optimization, not an error.
- The panel shows the placeholder after a deploy: `internal/web/dist/` still holds the placeholder — run `make panel`, rebuild, and check the CI panel step ran before `go build`.
- `npm ci` fails on a fresh machine: use Node 22 (same as `site/`).
- Dependencies: only owner-approved npm packages go in (`react-router-dom` is approved); anything else needs an explicit yes first.
