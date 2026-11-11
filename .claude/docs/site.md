# Landing page (GitHub Pages)

Single-page site in `site/`, published by `.github/workflows/pages.yml`. How to work on it: `.claude/instructions/edit-site.md`. Reference for the pattern: the `nvim-skill-arcade-challenges` repo (same stack and look).

## Stack and look

Vite 8 · React 19 · TypeScript 6 strict · MUI 9 + Emotion · Vitest. `src/theme.ts` and the pre-paint dark-mode script in `index.html` are copied from nvim-skill-arcade-challenges (andradev.io look: JetBrains Mono, olive accent, flat surfaces, pill buttons). Colors come from the theme, no hard-coded hex in components (the only exception is the dark frame behind terminal recordings, `Shot.tsx`).

## Layout (`site/`)

- `src/content.ts` — all copy and data (install commands, feature rows, extras). Components stay presentational.
- `src/components/{layout,sections,common}` — `TopBar`, `Footer`; `Hero`, `Install`, `Features`/`FeatureRow`, `How`; `CodeBlock` (copy button), `Shot` (GIF frame).
- `src/hooks/useClipboard.ts` — copy with feedback, fails soft.
- `scripts/copy-media.mjs` — copies `docs/showcase/media` into `public/media` before dev and build (git-ignored). The README and the site share the same GIFs; there is one source.
- `vite.config.ts` — `base: './'` so it works at `<user>.github.io/environment-manager/` and on a custom domain.

## Deploy

`pages.yml` runs on push to `main` when `site/**`, `docs/showcase/media/**` or the workflow change (and on demand): `npm ci`, lint, typecheck, test, build, then `upload-pages-artifact` of `site/dist` and `deploy-pages`. `ci.yml` has a `site` job with the same checks on every PR.

**One-time setting** (not done by the workflow): repo Settings > Pages > Source = **GitHub Actions**. Until then the deploy job fails. With the CLI: `gh api -X POST repos/dev-vinicius-andrade/environment-manager/pages -f build_type=workflow`. Custom domain, if wanted, is set in the same page (add a `CNAME` only if using the branch source; with Actions it is a setting).

## Decisions

- Page URL is not hard-coded anywhere; `og:image` is omitted because it needs an absolute URL (add it once the domain is known).
- Install commands point at `raw.githubusercontent.com/.../main/scripts/install.*`, the same as the README.
- `content.test.ts` fails if a feature references a media file that is not committed, so renaming a GIF cannot silently break the page.
- `.gitattributes` forces LF (as in the reference repo) so the shell scripts under `docs/showcase` and `scripts/` keep working from a Windows checkout in WSL.

## Not done

Custom domain, `og:image`, analytics, a docs section beyond the README link, a PowerShell clip.
