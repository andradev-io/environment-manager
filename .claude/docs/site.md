# Landing page (GitHub Pages)

Single-page site in `site/`, published by `.github/workflows/pages.yml`. How to work on it: `.claude/instructions/edit-site.md`. Reference for the pattern: the `nvim-skill-arcade-challenges` repo (same stack and look).

## Stack and look

Vite 8 · React 19 · TypeScript 6 strict · MUI 9 + Emotion · Vitest. `src/theme.ts` and the pre-paint dark-mode script in `index.html` are copied from nvim-skill-arcade-challenges (andradev.io look: JetBrains Mono, olive accent, flat surfaces, pill buttons). Colors come from the theme, no hard-coded hex in components (the only exception is the dark frame behind terminal recordings, `Shot.tsx`). The admin panel (`panel/`) copies the site's dark tokens into its own `panel/src/theme.ts` (admin panel phase G, branch `phase-g`; no package or import crosses between the two), and `panel/src/theme.test.ts` reads `site/src/theme.ts` and fails when a copied value drifts: a change to the site's dark colors, font or radii must be copied into the panel's theme in the same change (`admin-panel.md`, "Panel UI").

## Layout (`site/`)

- `src/content.ts` — all copy and data (install commands, feature rows, extras). Components stay presentational.
- `site/go.mod` — stub so `go build/test ./...` skips this folder (some npm packages ship Go files).
- `src/components/{layout,sections,common}` — `TopBar`, `Footer`; `Hero`, `Install`, `Demo` (the walkthrough videos and their language switch), `Features`/`FeatureRow`, `How`; `CodeBlock` (copy button), `Shot` (GIF frame), `ChapterVideo` (a video with a button per step).
- `src/hooks/useClipboard.ts` — copy with feedback, fails soft.
- `scripts/copy-media.mjs` — copies `docs/showcase/media` into `public/media` before dev and build (git-ignored). The README and the site share the same GIFs; there is one source.
- `vite.config.ts` — `base: './'` so it works at `<user>.github.io/environment-manager/` and on a custom domain.

## Languages

The whole page is in English or Brazilian Portuguese, switched by EN / PT in the top bar. The choice is kept in `localStorage` (`envmgr-lang`); a first visit follows the browser language. All text is in `src/content.ts` (`UI`, `FEATURES`, `EXTRAS`, `DEMOS`), read through `useLang` (`src/lang.ts`). Commands, the GIFs and the static tags in `index.html` stay English.

## Demo videos

The "See it run" section shows the main walkthrough and, below it and smaller, a second video for the config server integration, marked optional. Both are narrated and follow the page language. They start muted, with a button over the video that turns the sound on. Data: `DEMOS` in `src/content.ts`, with separate chapter times per video and language.

| Video | English | Portuguese |
| --- | --- | --- |
| Main | `demo.mp4`, `demo-poster.jpg` | `demo.pt.mp4`, `demo-poster.pt.jpg` |
| Config server | `demo-config-server.mp4`, `demo-config-server-poster.jpg` | `demo-config-server.pt.mp4`, `demo-config-server-poster.pt.jpg` |

All are in `docs/showcase/media/`, recorded from the compose lab by `lab/demo/record.sh`: terminals with VHS, the web panel and config server with Playwright (`lab/demo/browser/demo.spec.ts`), joined and captioned by `compose-video.sh`. It uses its own compose project (`envmgr-lab-demo`) and throwaway values only; the admin QR code and recovery codes are cut from the recording, while the join code shown is used up and its server destroyed. Recorded with podman in WSL; not tried with `docker compose`.

## Deploy

`pages.yml` runs on push to `main` when `site/**`, `docs/showcase/media/**` or the workflow change (and on demand): `npm ci`, lint, typecheck, test, build, then `upload-pages-artifact` of `site/dist` and `deploy-pages`. `ci.yml` has a `site` job with the same checks on every PR.

**One-time setting** (not done by the workflow): repo Settings > Pages > Source = **GitHub Actions**. Until then the deploy job fails. With the CLI: `gh api -X POST repos/andradev-io/environment-manager/pages -f build_type=workflow`. Custom domain: `envmgr.cli.andradev.io`, set with `gh api -X PUT repos/andradev-io/environment-manager/pages -f cname=envmgr.cli.andradev.io` (with the Actions source there is no `CNAME` file; it is a setting). DNS, at the andradev.io zone: `envmgr.cli` CNAME `andradev-io.github.io` (the record created before the repo moved pointed at `dev-vinicius-andrade.github.io`). After the DNS check passes and GitHub issues the certificate, turn on HTTPS: `-F https_enforced=true` (it fails with "The certificate does not exist yet" before that).

## Decisions

- The domain appears in `index.html` (`og:url`, `og:image`, canonical) and the README link; change those if the domain changes. Assets use relative URLs (`base: './'`), so the page works on any host.
- Install commands point at `raw.githubusercontent.com/.../main/scripts/install.*`, the same as the README.
- `content.test.ts` fails if a feature references a media file that is not committed, so renaming a GIF cannot silently break the page.
- `.gitattributes` forces LF (as in the reference repo) so the shell scripts under `docs/showcase` and `scripts/` keep working from a Windows checkout in WSL.

## Not done

Analytics, a docs section beyond the README link, a PowerShell clip.
