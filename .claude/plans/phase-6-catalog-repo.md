# Plan: phase 6, catalog repo, CI checks, site submissions

Status: **proposed, not approved** (2026-11-28, review round 1 applied). Parent: `roadmap-setup-packages-secrets.md` section 1. Builds on the **contract**, `phase-4-package-plan.md` section 4 (formats, index, trust, `catalog validate|build`; not repeated here), and on `phase-5-package-install.md` (`install`, used by catalog CI). Nothing is built or created. Phase 8 (`phase-8-pinned-releases.md`) depends on the signing decided here.

Marks: **[decided]** confirmed by the owner (in the roadmap only the three bullets of section 5 are; nothing here is) · **[roadmap]** written in the roadmap as an idea, a proposal or its phase table, not confirmed · **[proposed]** recommended here · **[verify]** not checked. "Docs" means read in official documentation on 2026-11-28 (section 11). Unmarked design is [proposed].

Names from the phase 4-5 contract used here: `packages install --via <manager>`; released binaries refuse `--catalog` with `--yes` or `--expect-plan`; catalog CI uses the build tag `envmgr_catalogci`, compiled from source.

## 1. Goal and done-when

**Done when [roadmap phase table]:** a community PR reaches users.

| # | Testable statement [proposed] | Proof |
|---|---|---|
| D1 | A GitHub account with no rights on the catalog repo opens a PR that adds a package; checks run; a maintainer reviews with evidence of 3.3 and merges; the index publishes; an **already released** envmgr runs `packages catalog update` and `packages plan <name>` shows the new command with the new catalog revision | one recorded end-to-end run with a second account |
| D2 | The same PR can be prepared from the site without installing anything (cut with WP F) | same run |
| D3 | The client refuses a bad signature, wrong catalog id, wrong hash or size, and a lower revision; it warns on an expired manifest; it falls back to the embedded catalog | tests with a fake server |
| D4 | No job that handles PR content has a secret or a write permission | workflow lint test plus owner review (section 6) |
| D5 | The adversarial PR set (section 7) is rejected or flagged **by the evidence of 3.3**, not by the PR's own run | fixtures in validator and review-tool tests; a few live ones |

**Smallest useful version [reviewer recommendation; owner decides]:** the repo, PR validation and install, signed publish, and `catalog update` with signature, expiry and rollback checks. Cut or postponed, each its own work package: the retest issue writer (R), scheduled automatic re-signing (S), site editing forms (F), the mapping helper (M). **The downloaded catalog (WP G) ships only after** the publish rules of 3.5, the review choice of 3.7 and the release prerequisites of 3.8 are done. No signature or checksum control is cut. Without S the owner starts a publish by hand at least every 30 days.

## 2. What users and contributors see

**Users.**
```
envmgr packages catalog update            # the only command that downloads the catalog
envmgr packages catalog status            # source, revision, generated, expires, signature key id
envmgr packages catalog reset [--yes]     # delete the cache, use the embedded one; keeps every high-water mark
envmgr packages catalog use --revision N  # explicit pin to an older cached revision; --latest removes it
envmgr packages catalog export -o <file>  # (hidden) write the cached index after verifying it; used by CI
```
- **This changes the phase 4 contract (section 10, N1):** without `--catalog`, `plan`, `search` and `check` use the verified cache, else the embedded catalog (phase 4 says built-in). They still never download. Header: `Catalog: envmgr-community r142 (2026-12-03)`; older than 7 days adds "run `envmgr packages catalog update`".
- `install` and the wizard Packages step offer an update first, visibly; unattended they use what is cached.
- `secrets install` always uses the embedded catalog [phase 5].
- `--catalog <file>` keeps its meaning: untrusted, named in the header; installing with it always needs a person, so released binaries refuse it with `--yes` or `--expect-plan` (exit 2, phase 5 section 2).
- `export` fails, and writes nothing, when there is no cache, a check of 3.6 fails or the manifest is expired. It writes the exact signed index bytes.

**Contributors.** All ways end in GitHub under their own account:
1. Request a package: an issue form (name, homepage, source repository, platforms). No file needed. [roadmap: people request packages]
2. Add or fix a package: the site builds `packages/<name>.yaml` and hands over to GitHub (section 4; WP F, cuttable).
3. Edit the file by hand and open a PR.

A PR gets a validation and install run as **feedback for the contributor**, then a maintainer review based on evidence the PR cannot control (3.3). No PR to the catalog merges automatically.

## 3. Design

### 3.1 Catalog repo `environment-manager-packages-sources` [roadmap name]

```
packages/<name>.yaml        one per package (contract 4.3)
policy/retired.yaml         contract 4.3: schema: 1, retired: [{name, reason}]
policy/reserved.yaml        names refused (OS commands, well-known tools not yet added)
tools/envmgr.pin            release version + SHA-256 per CI OS/arch, and the source commit for the test build
tools/review/               repo policy checks and the review tool (reads data only)
.github/workflows/          validate.yml, install.yml, install-review.yml, publish.yml (retest.yml with WP R)
.github/ISSUE_TEMPLATE/     request.yml, report.yml
.github/CODEOWNERS, SECURITY.md, CONTRIBUTING.md, LICENSE, README.md
```

- `validate` and `build` use the **released** envmgr named in `tools/envmgr.pin`, checked against the SHA-256 **stored in the pin file** (not the release's `checksums.txt`). Install jobs use the **test-only build** (phase 5 section 2), compiled from envmgr source at the pinned commit SHA with `go build -buildvcs=false -tags envmgr_catalogci -o envmgr-catalogci .`; a release binary cannot install from a local index. The build is never published, and only with `CI=true` does it allow `--yes --catalog` (`--expect-plan` stays refused). Bumping the pin is a reviewed change.
- Exact commands (contract section 2):
```
envmgr packages catalog validate packages --retired policy/retired.yaml
envmgr packages catalog build packages -o index.json --id envmgr-community --revision <n> \
    --generated <RFC 3339> --commit <sha> --retired policy/retired.yaml
```
  PR and review dry builds use `--revision 1` and the head commit's time as `--generated` (`--commit` is optional). Publish uses 3.5.
- Seed: the phase 4 built-in entries. The envmgr repo keeps its own embedded copy; drift is reported by a check run by hand (scheduled later). Generating the built-in data from the catalog repo is not part of this phase.

### 3.2 Checks on a PR (feedback only)

| Job | Trigger | Permissions | Does |
|---|---|---|---|
| `validate` | `pull_request` | `contents: read` | the two commands of 3.1; repo policy |
| `install` | `pull_request`, after `validate` | `contents: read` | one job per changed (package, manager), in the phase 5 containers/runners |

Each install job runs, with the test-only build:
```
envmgr-catalogci packages install <name> --via <manager> --yes --accept-agreements --catalog index.json --json
```
plus `--accept-repo-keys` for dnf and pacman, `--allow-elevated` on elevated Windows runners and `--refresh` for apt. The CI script, not envmgr, adds the scoop `extras` bucket and Flathub. A dnf or pacman source is install-testable only once that driver's preflight is proven (phase 5 section 3.4); until then it is "not install-tested". Variants whose `when` does not match the runner are not tested either.

then **runs the installed binary** [roadmap: CI installs and checks that the binary runs]: the CI script takes the binary names from the built index (contract pattern, passed through `env:`, never interpolated), finds them and runs `<binary> --version`. Not found: fail. Found but non-zero: "did not run", for the maintainer to judge.
- `--via` makes every changed (package, manager) really installed, not only the first in `prefer` order.
- A report of `present` means nothing was installed (runner images preinstall many tools): that pair is "not install-tested". Prefer clean containers.
- `--accept-agreements` accepts licences on a throwaway machine on the project's behalf; the owner should know this.
- Managers CI cannot run (winget may be missing [verify]) are "not install-tested"; the maintainer tests by hand or leaves the source out.

**Installing contributor-chosen ids is running third-party code.** Maintainer scripts and choco/scoop scripts run as root/admin. So: throwaway GitHub-hosted runners only, nothing to steal, one package per job, and "Require approval for all external contributors".

**Rules for all workflows:** no `pull_request_target`, no `workflow_run` consuming PR output, no secrets outside `publish.yml`'s signing job, no self-hosted runner, **no workflow restores or saves a cache**, no artifact from a PR run used by a privileged one, actions pinned by full SHA, no `${{ }}` inside `run:` for anything a contributor controls, file lists read NUL-separated. No bot comments or labels on PRs (both need a write token).

### 3.3 Review evidence (outside PR control)

With `pull_request` the run uses the PR's merge ref (docs). The PR controls the **workflows, `tools/review`, `tools/envmgr.pin`, `policy/` and the path allow-list** in that run, so it can fake not only the green check but **the whole report, including a hard fail**. **The PR run's output is never review evidence.** Review evidence comes only from:

1. **A maintainer-run local command** [recommended]: from a clean checkout of `main`, `tools/review` takes the PR number and the expected head id. It fetches the PR's objects into a bare repository with `transfer.fsckObjects=true`, reads them with `ls-tree`/`cat-file` (no checkout), applies the path allow-list and mode checks, uses **`main`'s** pin, policy and tools, runs validate, build and the checks of 3.4, and prints the report with the head id. It shouts when the PR touches `.github/`, `tools/` or `policy/`, which are reviewed as code, in a PR of their own. The retired list may only grow. The maintainer merges that head id and no other.
2. **Installs:** `install-review.yml`, started by a maintainer (`workflow_dispatch` on `main`) with PR number and head id. The workflow, tools and pin come from `main`; PR files are read as data. Same jobs as 3.2, `contents: read`, no secrets. `workflow_dispatch` may write default-branch caches (docs), and third-party code runs here: hence the no-cache rule (also set the job's cache mode to read-only [verify syntax]).

Not chosen: a read-only `pull_request_target` job reading git objects as in phase 7. It would work, but needs the event policy of phase 7 section 4.3 and puts a privileged trigger in this repo.

**Limit:** a package's install script runs as root in its own job and can fake that job's result. A green install shows a cooperative package works; it is no proof against a malicious one. Publisher and id review is the control.

### 3.4 Repo policy checks

**Left to `catalog validate` (contract 4.3), not re-implemented:** device names, names equal after removing `.`, `_`, `-`, retired names, and one (manager, bucket, id) per package (case-folded for winget, scoop and choco) with **reciprocal `sharedWith`** as the only exception.

Hard fail, added here (authoritative in 3.3 and publish; the PR run's copy is a hint):
- file mode other than regular non-executable; any path outside the allowed set for a package PR;
- a name in `reserved.yaml`;
- a package deleted without being added to `retired.yaml`, or a retired entry removed (needs the previous revision, so it is ours, per contract 4.3).

Flag "look closely":
- **any change to an existing entry's** ids, buckets, binaries, `sharedWith`, homepage, repository or manual URL (takeover);
- name within edit distance 1-2 of an existing name or id;
- id not found in the manager's own index (a hard fail where CI can check, phase 4 D3);
- index homepage/source URL differs from the entry's (spike heuristic D: it caught 7/7 different-program picks, but only 2/6 pinned versions and 0/2 disabled packages);
- ids that differ greatly between managers; low-trust namespaces (choco community, scoop `extras`);
- manual URL whose registrable domain matches neither homepage nor repository; shorteners, raw or gist hosts;
- manual note with command-like text (`curl`, `wget`, `| sh`, `iex`, `irm`, `sudo`).

The report shows old and new values side by side with full URLs. CONTRIBUTING gives the reviewer checklist: open both homepages, confirm the program is the same, check the id's publisher.

### 3.5 Publishing and re-signing

One workflow, `publish.yml`. **Publishing and re-signing are the same thing: rebuild from `main`.** Nothing that will be signed is ever read from the host. There is no `resign.yml`.

```
preflight -> build (contents: read) -> sign (environment "publish") -> record (contents: write) -> deploy (pages: write, id-token: write)
```
- Triggers: push to `main`; `workflow_dispatch` (input `first_publication`, default false). A dispatch is how to re-sign. A schedule for it is WP S.
- One concurrency group, `catalog-publish`, used by this workflow only, no cancel in progress. A newer pending run replaces an older pending one (docs); harmless, since each builds the tip.
- `preflight`: the run's commit must equal the **current** tip of `main` (a re-run of an old run would republish old content under a higher number). The live manifest is fetched and its signature verified with the public key from `main`. **Any fetch or verification error, 404 included, fails the run.** Only `first_publication=true` skips this, and it is refused if any `catalog-r*` tag exists.
- **Revision floor outside Pages:** protected tags `catalog-r<n>`. Next revision = highest tag + 1; a live revision **higher** than the highest tag fails the run. `record` creates the tag on the built commit after signing and before deploy, so a failed deploy only skips a number. Never derived from commit counts.
- `build`: pinned envmgr, commands of 3.1 on the tip.
- `sign`: receives only `index.json`; a few lines of pinned signing code; parses no package file. It holds the key and no write permission.
- Phase 8's offline-signed release file, when it exists, is a file committed on `main`; publish verifies it and refuses a sequence lower than the one the live manifest names. **Re-signing cannot extend that file's expiry** (phase 8 section 3.3).
- "A commit on `main`" means a reviewed commit only as far as the choice in 3.7 makes it so.
- Host: GitHub Pages of the catalog repo under `/v1/`: `manifest.json`, `index-<revision>.json`. One fixed host, no redirect expected [verify: effect of a custom domain on the organization site]. The host is **not** trusted.
- Expiry alarm: a read-only check, in the envmgr repo or external, that fails when the live manifest expires in under 10 days. GitHub disables schedules in public repos after 60 days without repository activity and may delay or drop them (docs) [verify what counts as activity].

### 3.6 Manifest and client rules (the phase 6 decision of contract 4.6)

Without a signature, whoever controls the deploy, the host or an intercepting TLS endpoint can serve any ids, mapping `git` to any package in the configured managers. The user still sees the command and managers still verify their packages, but a published malicious choco, scoop or nix package is within reach. From phase 8 the index carries download URLs and hashes: **arbitrary code**.

| Option | Protects against | Does not | Cost |
|---|---|---|---|
| A. checksum on the same host | corruption | any publisher or host compromise | none |
| **B. Ed25519, key in a protected environment** | host/CDN, mirrors, TLS interception, contributor PRs. A stolen maintainer credential **only if** it can neither put a commit on `main` nor satisfy the publish gate, which depends on 3.7 | a repo admin; with a single maintainer and bypass, a stolen owner session | free; standard library; rotation needs an envmgr release |
| C. Ed25519, offline key | also a compromised repo, CI or maintainer session | theft of the signing machine; being tricked into signing | every publish and re-sign is manual |
| D. Sigstore / artifact attestation | no long-lived key; public log (public repos, docs) | a compromised repo still gets a valid identity | large new dependency [verify size, offline verification] |
| E. TUF | rollback, freeze, key roles | | too much to run here |

**Recommend B** (subject to 3.7), two public keys embedded (active, plus a spare whose private half is offline and never in GitHub), plus phase 8's separate offline signature for release pins.

`manifest.json` = `{"payload": "<base64>", "signatures": [{"keyid": "...", "sig": "<base64>"}]}`. The signature input is a domain tag (`envmgr-catalog-manifest-v1` and a newline) followed by the decoded payload bytes (no JSON canonicalisation), so no other signed document can stand in for it. Payload:
```json
{"type": "envmgr.catalog-manifest", "manifest": 1, "catalog": "envmgr-community", "schema": 1,
 "revision": 142, "generated": "...", "expires": "...",
 "index": {"path": "index-142.json", "size": 81234, "sha256": "<64 hex>"}}
```
Unknown payload fields are ignored only if harmless (contract 4.5); unknown `manifest` or wrong `type` is rejected.

**Client (`internal/packages/catalog/remote`):**
1. HTTPS, fixed host and path compiled in; no redirects; caps 64 KiB and 8 MiB; size must equal the signed size. No token, cookies or machine data; proxy settings from the cleaned environment (phase 4 section 6).
2. Signature, then `type`, `catalog`, `schema`, `index.path` against `^index-[0-9]+\.json$`, hash, then `ParseIndex`; the index's `catalog` and `revision` equal the manifest's.
3. **Rollback:** refuse a revision below the high-water mark in `<ENVMGR_HOME>/catalog/state.json` (separate from the cache), or the same revision with another hash. Each envmgr release compiles in the build-time revision as a floor. `catalog use --revision` is the only way back, from the local cache, shown in every header.
4. **Freeze:** `expires` = 30 days. Expired: manager sources still usable with a loud warning (a dead publisher must not brick installs); release sources refused (phase 8). Tolerate 24 h skew on `generated`.
5. Atomic cache replace; signature and hash re-checked on every load. A failure keeps the previous cache, else the embedded catalog, and says which and why.

The downloaded catalog replaces the embedded one as a whole [contract 4.6, proposed there]. Publish fails if a name of the latest release's embedded set disappears without being retired.

### 3.7 Who can get a commit onto `main` and published (owner choice)

Pull request authors cannot approve their own pull requests (docs). So with one maintainer, "1 approval plus code owner review" either blocks the owner's own PRs or needs a ruleset bypass. **The owner must choose** (question 1):

| Choice | Rules | What option B then protects |
|---|---|---|
| **Second maintainer** [recommended] | 1 approval, code owner review, approval of the latest push; no bypass; publish needs no per-run approval | one stolen maintainer credential cannot merge alone. Not against an admin, or two accounts |
| **Explicit bypass** for the owner (limited to pull requests if GitHub offers that mode [verify]) | any credential acting as the owner with merge rights can put unreviewed content on `main` | only host, TLS and contributors, **unless** publish also needs a gate: then **manual publish approval or offline signing is required** |

In the bypass case:
- **Manual approval** of the `publish` environment (self-review allowed, there is nobody else) stops a credential that can merge but cannot approve deployments, and makes every publish visible. It does **not** stop a stolen owner session or a token able to approve deployments or change settings [verify which token permissions can approve through the API].
- **Offline signing** (option C for the manifest) is the only one of the two that survives a stolen owner session. Cost: every publish and monthly re-sign by hand; the signer must look at the diff against the last index kept locally.

An environment secret can be read by any job that references the environment on an allowed branch, so whoever can change a workflow on `main` and pass the gate can take the key.

### 3.8 Prerequisite: trust in the envmgr binary

The manifest keys, the revision floor and phase 8's keys travel **inside the envmgr binary**. Today releases are unsigned, the checksum comes from the same release (`docs/releases.md` Limits), and `release.yml` uses movable action tags (`actions/checkout@v4`, `setup-go@v5`, `upload-artifact@v4`, `download-artifact@v4`). **Hard prerequisites of WP G and of all of phase 8** (WP P):
1. immutable releases enabled on the envmgr repo (docs: tag and assets locked); the workflow creates a draft with all assets;
2. every action in every envmgr workflow pinned by full commit SHA, and the repository setting that requires it;
3. releases signed with an **offline** envmgr release key (separate from the catalog and release-pin keys, plus a spare): the owner signs `checksums.txt` before publishing the draft. `envmgr update` verifies the signature before it trusts any checksum and refuses an unsigned release. The signer should rebuild from the tag and compare hashes rather than sign what CI produced [verify build reproducibility].

Limits: `v1.0.0-beta.1`'s updater does not verify, and a first install through the scripts trusts the download (whether `sh` and PowerShell 5.1 can verify the signature [verify]). Document both.

## 4. Site submissions (no backend; WP F, cuttable)

- Pages in the existing `site/` [verify: or in the catalog repo], following the andradev.io look (design-philosophy skill when built): browse the index; "add or fix a package" form; "request a package". Without forms, the site links to the issue form and CONTRIBUTING.
- **What authenticates the author is GitHub, only.** No login, token or write API. It builds text; the user commits it on github.com in their own session. Without write access GitHub forks and helps open a PR (docs).
- Hand-over as in `nvim-skill-arcade-challenges` (`src/core/schema.ts`: `/new/main?filename=...&value=...`, length cap 7500). `value` is **not in the creating-files documentation [verify]**: always offer "copy file" plus a plain new-file link, and use it for long files. Edits: link to GitHub's edit page and offer copy.
- **The site is not a trust boundary.** Anyone can craft such a link or skip the site. A crafted link can prefill content a victim commits under their name: say "read the file in GitHub before committing".
- Index data is rendered as text only; `https` links shown in full with `rel="noopener noreferrer"`; Content Security Policy; no third-party scripts or analytics.
- The site does **not** call Repology (identifying User-Agent for bulk use, no stated data licence).

## 5. Security: threats

| Threat | Controls | What remains |
|---|---|---|
| Typosquatted or lookalike name | contract 4.1 and 4.3 name rules, edit-distance flag, reserved list, review | a convincing new name |
| Lookalike or malicious **id** | existence check, homepage match, publisher review, install and run check, plan shows the id | homepage fields are set by the publisher; a running binary proves nothing about who made it |
| Takeover of a name (changed ids) | flag, side-by-side evidence, review | careless approval; keep PRs small |
| Name reuse | contract retired list; our deletion check | |
| Malicious manual URL or note | contract text and URL rules (ASCII DNS hosts), domain flag, never executed or opened [roadmap] | a user copying a command from a note |
| PR forges check **or report** | 3.3: evidence from `main` only | a maintainer who trusts the PR page anyway |
| Head moves between evidence and merge | merge only the reviewed head id | human error |
| Privileged triggers | none used; lint test | a later addition |
| Injection through file names, titles, branches, YAML | no expressions in `run:`; names read NUL-separated; untrusted text in logs fenced and workflow commands disabled [verify `stop-commands`] | |
| Hostile git objects | bare repo, `transfer.fsckObjects=true`, mode checks, no checkout in review | |
| Poisoned cache or artifact | no cache anywhere; publish builds from `main` | |
| Malicious package in CI | ephemeral runner, read-only token, no secrets, approval | resource abuse; faked result of its own job |
| Compromised action | full SHA pins, allowed list, required pinning (docs) | |
| Host serves other content or a missing manifest | signature, hash, size; publish never signs host content and fails on fetch errors | denial of publishing |
| Re-run of an old publish; revision reset | tip check, protected tag floor, manual first publication | an admin deleting tags |
| Rollback | high-water mark, compiled floor | fresh install of an old envmgr; deleted `ENVMGR_HOME` |
| Freeze | expiry, warning, release refusal | warning-only window for manager sources |
| Maintainer or repo compromise | 3.7 | **option B does not stop an admin** |
| Compromised envmgr release | 3.8 | first install; old updaters |
| Spam, abusive text, personal data | review, `report.yml`, removal, GitHub abuse report | history and forks keep copies |

## 6. Owner setup by hand

1. Create public repo `andradev-io/environment-manager-packages-sources`; choose the data licence. Not from this plan.
2. **Confirm no organization self-hosted runner group is available to it.** The sibling project uses a self-hosted label in one workflow; a fork PR reaching such a runner owns it.
3. Actions: approval for all external contributors; default token read-only; "Allow Actions to create and approve pull requests" off; allowed actions list; require full-SHA pinning.
4. Decide 3.7, then the ruleset on `main`: PR required; code owner review; dismiss stale approvals; block force pushes and deletion; required check bound to the GitHub Actions app (a PR-run check: it stops accidents, not forgery). No path filters on a required check. Either a second maintainer, or the bypass **plus** publish approval or offline signing.
5. CODEOWNERS: `* @<maintainers>`. Owners need write access and **invalid lines are silently skipped** (docs): check `GET /repos/{owner}/{repo}/codeowners/errors` after every change.
6. Tag ruleset for `catalog-r*`: no update, no deletion.
7. Environment `publish`: `main` only; secret `CATALOG_SIGNING_KEY`; required reviewer as decided.
8. Two catalog key pairs generated on a trusted machine; active private key in the secret and an offline backup; spare offline only; public keys into envmgr.
9. Pages from GitHub Actions, HTTPS enforced. Private vulnerability reporting; labels; organization 2FA.
10. envmgr repo (3.8): immutable releases, SHA pins and the setting, offline release keys with a signing routine, updated `cut-a-release.md`.
11. First publication: dispatch with `first_publication`.
12. Ask Repology's maintainer before bulk derived use [spike].

## 7. Test plan

- **Client** (fake HTTPS server): good; bad, missing, unknown-key signature; spare key; a signed document of another `type`; other catalog id; revision lower, equal with other hash, higher; expired; future `generated`; size and hash mismatch; oversize; redirect; truncation; mixed deploy; corrupt cache and state; offline; concurrency; `plan` makes no request (panicking transport); `export` refuses each bad case and writes nothing.
- **Publish logic** (as a tested program, not only YAML): 404 or error without the flag fails; flag with an existing tag fails; live revision above the tags fails; stale run commit fails; host content never reaches the signer.
- **Policy and review tool** fixtures: `rip-grep`; Cyrillic in name, id, URL host; bidi in a note; `nul.yaml`; case twins; **`sharedWith`: reciprocal accepted; one-sided, unknown and unused refused; same id in two scoop buckets accepted; winget, scoop and choco case twins refused**; symlink or submodule; executable bit; retired name; retired entry removed; delete without retiring; changed id of `git`; duplicate keys; anchors; 300 KiB; file names `a$(id).yaml`, `-rf.yaml`, newline; PR title `${{ secrets.X }}`. **A PR that rewrites `tools/review`, `envmgr.pin`, `policy/` or a workflow changes nothing in the local evidence.**
- **Workflow lint** (both repos): no `pull_request_target`/`workflow_run` (except as phase 7 allows), no `${{ github.event` in `run:`, every `uses:` a 40-hex SHA, `permissions` on every job, no cache action or cache option.
- **Live:** D1 with a second account; a fork PR waits for approval; self-approval is impossible and the 3.7 choice behaves as written; a re-run of an old publish fails.
- **Site** (with F): file builder against the same fixtures as the Go parser; URL fallback; hostile text renders as text.

## 8. Licensing and terms

- Repology: no stated data licence (spike). Publish only ids confirmed in each manager's own index, credit Repology, never store or redistribute its responses, ask before bulk use [spike advice, not legal advice].
- Terms of other managers' indexes: not read [verify] before automated harvesting. Descriptions are written by contributors, not copied.
- The catalog needs a licence and a contribution statement.

## 9. Work packages

| # | Task | Where / owns | Needs | Accept when | Cut? |
|---|---|---|---|---|---|
| P | Release prerequisites 3.8 | envmgr `.github/workflows/{ci,pages,release}.yml`, `internal/update/**`, `scripts/{package,install}*`, release docs | owner step 10 | `update` refuses unsigned or wrong-key releases; lint passes | no |
| B | Manifest verify, cache, state, `catalog update/status/reset/use/export` | `internal/packages/catalog/remote/**`, `commands/envmgr/packages/catalog*` | phase 4 | D3 | no |
| B2 | Contract change N1: catalog selection, header and age line, update offer | `internal/packages/service.go`, `internal/packages/plan/**` (renderers), `commands/envmgr/packages/{plan,search,check,install}*`, `internal/setup/steps/packages*.go` | B, phase 5; owner approval | phase 4 D4 still holds; goldens for each catalog source; unattended uses cache; `secrets install` unchanged | with G |
| C | Repo skeleton, pin, policy, review tool | catalog repo `policy/`, `tools/` | phase 4 released | section 7 fixtures | no |
| D | `validate`, `install`, `install-review` | catalog repo workflows | C, phase 5 with `--via` and the test build | D4, D5 | no |
| E | `publish.yml`, expiry alarm | catalog repo | B, C, 3.7 decided, owner steps 4-8 | signed `/v1/` live; publish tests | no |
| G | envmgr release with keys and revision floor | envmgr | **P, E (3.5), 3.7 decided**, B, B2 | `catalog update` works from a signed release | no |
| F | Site pages and forms | `site/src/**` | C | D2 | yes |
| R | Scheduled retest and issue writer (below) | catalog repo | D | writer tests | yes |
| S | Scheduled re-sign: a schedule that dispatches `publish.yml` (same group and checks) | catalog repo | E; only if 3.7 needs no approval per publish and no offline signing | | yes |
| M | Suggest-only mapping helper (question 8) | catalog repo `tools/suggest/` | C | prints candidates with both homepages; writes nothing to the catalog without a person | yes |
| H | Docs: `.claude/docs/catalog.md`, instructions (review a PR; rotate keys; take down), indexes, README, CHANGELOG; catalog CONTRIBUTING | | all shipped parts | | no |
| I | End-to-end run D1 | | G | recorded | no |

**WP R design, if built:** one job per package (a shard per run if the matrix limit requires [verify]), `contents: read`. A separate writer (`issues: write`, `actions: read`) installs nothing and **trusts no file from those jobs**: it takes each result from the job's conclusion through the API, builds package and manager from its own matrix list, keeps only names that exist in `packages/` on `main`, maps status to a fixed enum, caps the number of issues and writes no free text. A package can still fake only its own result. Until R exists, a maintainer starts the retest by hand and reads it.

## 10. Contract status

**Already in the contract** (phases 4 and 5 as now written; no work here): `packages install --via`; refusal of `--catalog` with `--yes`/`--expect-plan` in released binaries; the `envmgr_catalogci` build and the CI call of 3.2; ASCII DNS hosts in URLs (4.1); device names, folded duplicates, one (manager, bucket, id) with `sharedWith`, retired names (4.3); `catalog build` inputs and `--retired`, `check --catalog` (section 2); `repository` in the index (4.5). Expiry and signature live outside the index, so 4.5 does not change.

**Still to change:**

| # | Section | Change and reason |
|---|---|---|
| N1 | phase 4 section 2 ("without the flag, against the built-in catalog"), 3.2 `Service`; phase 5 sections 2 and 4 | Without `--catalog`: verified cache, else embedded, for `plan`, `search`, `check`, `install` and the wizard; new header lines; an update offer in `install` and the wizard. `BuiltinOnly` requests never read the cache and are otherwise unaffected. Owned by WP B2 |

## 11. Facts checked / [verify]

Docs: `pull_request` fork runs get no secrets and a read-only token, ref is the PR merge ref; `workflow_run` gets secrets and write tokens; low-trust triggers get read-only default-branch caches, `workflow_dispatch` may write them; schedules disabled after 60 days without activity, may be delayed or dropped; secure-use advice; fork approval and SHA-pinning settings; **authors cannot approve their own PRs**; CODEOWNERS (invalid lines skipped, owners need write access, base-branch file, errors API); concurrency (repository-wide, names case-insensitive, a new pending run replaces the pending one unless `queue: max`); creating a file without write access forks; private vulnerability reporting; immutable releases; attestations use public Sigstore for public repos; Pages limits. Local: `release.yml` action tags; the sibling repo's submit URL and workflows (read-only).

**[verify]:** `value=` prefill; pull-request-only bypass mode; which tokens can approve a deployment; cache-mode syntax; `stop-commands`; matrix limit; Pages redirects and caching; repository activity; winget in CI; other index terms; build reproducibility; signature verification in the install scripts.

## 12. Not included

Setups (phase 7); release downloads (phase 8); auto-merge; bots that open PRs; site login, voting, statistics; third-party or user-configurable catalog URLs. The roadmap's possible config-server API key from gopass is not covered by this plan.

## 13. Open questions for the owner

1. **3.7: second maintainer, or explicit bypass?** If bypass: manual publish approval, or offline signing? [recommend a second maintainer; with one maintainer, bypass plus manual approval as the minimum, accepting that a stolen owner session defeats it; offline signing if that is not acceptable, and in any case before phase 8 pins, which have their own offline signature]
2. **Signing option?** [recommend B, with the limits of 3.6]
3. **Data licence?** [recommend CC0-1.0 for data, MIT for scripts; not legal advice]
4. **Catalog updates explicit only?** [recommend explicit, plus a visible offer]
5. **Site in `site/` or the catalog repo, and forms now or later?** [recommend `site/`; forms later]
6. **Expiry 30 days, warn only for manager sources?** [recommend yes; without WP S that is a manual publish each month]
7. **Cut to the smallest useful version of section 1?** [recommend yes]
8. **Automatic mapping** [roadmap: sources mapped automatically where possible; Repology first]: build WP M in this phase, or defer it? [recommend defer: the spike shows suggestions are about 3% wrong, winget needs its own mapper, and the review duty is the same; revisit when submissions show the need]
