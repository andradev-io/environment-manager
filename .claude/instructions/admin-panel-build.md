# Build the admin panel UI (`make panel`)

The panel is a Vite + React + MUI app in `panel/`. The Go binary embeds whatever is in `internal/web/dist/` (`go:embed`), so the UI must be built and copied there before `go build` for the panel to serve the real app; without it the binary compiles fine and serves the committed placeholder page.

## Local build

```sh
make panel
```

The target runs, in order:

1. `cd panel && npm ci` — exact install from `panel/package-lock.json` (Node 22).
2. `npm run build` — production build into `panel/dist/` (typecheck and lint run separately; see below).
3. copy `panel/dist/*` into `internal/web/dist/` — the directory `go:embed` picks up.

Then build and run as usual:

```sh
make build
.bin//envmgr parent serve --web   # default --web-addr 127.0.0.1:7780
```

To rebuild the UI after a change, re-run `make panel` and `make build`. To go back to the placeholder, restore the committed `internal/web/dist/index.html` with git.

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

The `ci.yml` test job builds the panel before vet/test: setup-node 22 with the npm cache keyed on `panel/package-lock.json`, then the same steps as `make panel`. A change that only touches Markdown still skips CI (the rule is unchanged).

## Troubleshooting

- `vite build` warns the JS chunk is large (~550 kB): expected for a single-bundle MUI app; code-splitting is a later optimization, not an error.
- The panel shows the placeholder after a deploy: `internal/web/dist/` still holds the placeholder — run `make panel`, rebuild, and check the CI panel step ran before `go build`.
- `npm ci` fails on a fresh machine: use Node 22 (same as `site/`).
- Dependencies: only owner-approved npm packages go in (`react-router-dom` is approved); anything else needs an explicit yes first.
