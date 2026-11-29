# Plan: phase 7, setups repo, `--from hub:`, publish and copy

Status: **proposed, not approved** (2026-11-28, review round 1 applied). Parent: `roadmap-setup-packages-secrets.md` sections 3, 4 and open decisions 9, 10. Builds on the **contract** `phase-4-package-plan.md` (3.2 and section 4: package file, `Public`, publication rules, `origin`, `adopt`), on `phase-5-package-install.md`, and on `phase-6-catalog-repo.md` (signed catalog, `catalog export`, workflow rules, site). Nothing is built or created.

Marks: **[decided]** confirmed by the owner (in the roadmap only the three bullets of section 5 are) · **[roadmap]** written in the roadmap as an idea, a proposal or its phase table, not confirmed · **[proposed]** recommended here · **[verify]** not checked. "Docs": official documentation read 2026-11-28. Unmarked design is [proposed].

## 1. Goal and done-when

**Done when [roadmap phase table]:** the ownership check is tested adversarially **before** auto-merge.

| # | Testable statement [proposed] | Proof |
|---|---|---|
| D1 | Every case of 7.1 gives "not eligible" in unit tests on real git objects | CI of the setups repo |
| D2 | The live cases of 7.2 give the expected result on a real repo with two non-maintainer accounts, auto-merge in **dry run** | recorded table: case, PR, decision, reason |
| D3 | Auto-merge is switched on only after D1 and D2 are recorded and the owner approves | `AUTOMERGE_ENABLED` unset until then |
| D4 | A published setup is seen on a second machine with `setups show`, `copy` and `setup --from hub:`; no path installs without a person's confirmation | e2e run |
| D5 | A file breaking the publication rules (contract 4.4) is rejected by CI, publish **and** the client | shared fixtures |

**Smallest useful version [reviewer recommendation; owner decides]:** a **maintainer-merged** repo (with the ownership check as the maintainer's local tool, and the auditing publish job), `setups show`, `copy` and `setup --from hub:`. **Phase 7 is not complete in this form:** its roadmap done-when is about auto-merge's adversarial tests (D1-D3). Reviewer recommendations recorded for the owner: **cut auto-merge for now**; possibly **postpone hub setups altogether until someone asks for them** (private files in one's own dotfiles already work). Section 9 is arranged so that each part can be cut.

## 2. What users see

```
envmgr setups show hub:<user>/<name>                  # file, owner id, then the plan for this machine
envmgr setups copy hub:<user>/<name> [--as <path>]    # writes a local copy; installs nothing
envmgr setups diff [<path>]                           # local copy against the published one (cuttable)
envmgr setups update [<path>]                         # shows the diff, asks, replaces (cuttable)
envmgr setups publish --name <n> [--file f]           # validates, shows, warns, hands over (cuttable)
envmgr setups unpublish --name <n>                    # explains and links the deletion PR (cuttable)
envmgr setup --from <file|repo|hub:user/name> [--groups g,...] [--plan]
```

- Using someone else's setup [roadmap: always show the plan, no `--yes`, copy rather than follow, updates show a diff]. Phase 5 section 2 adds: `--expect-plan` refused, no terminal refused, groups never remembered, nothing unattended.
- **Two exit cases, both tested (7.3):**

| Case | Result |
|---|---|
| `setup --from <someone else's file or hub:> --yes` | **exit 2** before any step |
| no `--from`; the file at the default location is a copy (it has `origin`; edited or not) and the run is unattended | Packages step **person needed (3)**; the other steps run |

- `setup --from hub:` holds the file in memory for this run and offers to save a copy at the end of an interactive run. Nothing later reads the hub by itself.
- Header: `Setup: hub:ana/work (GitHub id 123, published by that account; not reviewed by envmgr)`.
- **Publish** prints the exact bytes that will become public, the path, and this warning: public and in practice permanent; package lists can reveal security tools, habits and employer software; **the pull request is public as soon as it is opened, even if never merged**; git history, forks and PR refs keep copies; the commit may expose your e-mail unless GitHub e-mail privacy is on [verify wording]. The user types the setup name. No `--yes`.
- envmgr publishes with **no token**: it writes the checked file to a temp path, prints it with the GitHub new-file link and the site page. A prefilled link puts the list in a URL, so in browser history: copy and paste is the default. No `gh` automation in version 1.
- A file is never silently reduced to a publishable one. `publish` runs `pkgfile.CheckPublishable`, lists each offending line (mappings, `binaries`, comments, `origin`, non-catalog names) and stops. A copy has `origin`, so republishing someone else's list first needs `packages adopt`, which shows all of it.

## 3. Design: the repository

`environment-manager-setups` [proposed; open decision 9], separate from the catalog: different owners, review rules and blast radius.

```
setups/<login-lowercase>/owner.json     {"version":1,"id":<numeric GitHub user id>}
setups/<login-lowercase>/<name>.yaml    contract 4.4, publication rules
blocked.yaml                            numeric ids that may not publish
maintainers.yaml                        numeric ids whose merges publish accepts
tools/envmgr.pin, tools/ownership/      pinned envmgr; the check and audit (Go, standard library, tested)
.github/                                workflows, CODEOWNERS, issue forms
```

**Path rule:** byte for byte, `^setups/([a-z0-9](?:[a-z0-9-]{0,38}))/([a-z0-9](?:[a-z0-9-]{0,62})\.yaml|owner\.json)$` [verify GitHub login rules, including `_` in managed accounts, which would need a maintainer]. Lowercase ASCII only: no case twins or Unicode lookalikes by construction. Windows device names refused. Limits: 20 setups per folder, 64 KiB each, 10 changed files per auto-merged PR.

## 4. Ownership check, merging and auto-merge

### 4.1 Who is "the author"

Only the **pull request opener**: `user.id` from the REST API (docs; the object can be null: not eligible). Never commit author, committer, e-mail, signature, branch name, title or body. The folder is compared to `user.login` lowercased; the binding is the **numeric id** [roadmap].

- **Existing folder:** `owner.json` **as on `main`** must hold `id == user.id`. The PR's copy is never consulted.
- **New folder:** `owner.json` with the opener's id, folder = lowercase login, no other folder bound to that id. **A first publication is merged by a maintainer** (question 2).
- `owner.json` is immutable: changing or deleting it is never automatic. An emptied folder keeps it as a tombstone.
- **Reused usernames** (docs: a freed name can be claimed): the new holder's id does not match; manual. Folders are not handed over.
- **Renamed user:** the login no longer matches and the id owns a folder: manual move.
- `user.type` must be `User`. Bots and apps never. Organizations cannot open PRs as themselves; no organization folders in version 1.
- The head repository exists and `head.repo.owner.id == user.id` (the opener's own fork), so nobody else's branch controls later pushes. (Docs say opening a PR needs write access to the head branch; across forks [verify]; the rule does not depend on it.)
- Ids in `blocked.yaml`: never.
- A compromised account can change that account's folder: consumers are protected by plan, confirmation and diff.

### 4.2 Merging by a maintainer (smallest version)

A PR-triggered workflow can be rewritten by the PR, so its green check **and its whole report** are only feedback for the contributor (phase 6 section 3.3). The maintainer runs `tools/ownership` **locally from a clean checkout of `main`** with the PR number: bare fetch with `transfer.fsckObjects=true`, the rules of 4.4 from git objects and the API, printed with the head id. The maintainer merges **that head id**, squash only. The same code later serves auto-merge, so D1 is earned here.

Who may merge into owned paths, and the single-maintainer problem (authors cannot approve their own PRs, docs), is the same owner choice as phase 6 section 3.7.

### 4.3 Auto-merge workflow (postponed; recommendation: cut for now)

**Platform fact (docs, changelog 2026-11-02):** from **2026-12-02** a default Actions policy **blocks `pull_request_target` in public repositories** that have no applicable event policy. Also (docs): `pull_request_target` runs use the default branch's workflow and **run regardless of fork approval settings**.

| Shape | For | Against |
|---|---|---|
| **Sweeper from `main`** [proposed]: `automerge.yml` on `schedule` and `workflow_dispatch`, listing open PRs through the API and checking each | no privileged PR trigger, no event policy change; a replaced or cancelled run loses nothing, the next one sees all open PRs | minutes of delay; schedules can be delayed, dropped or disabled after 60 quiet days |
| `pull_request_target` | immediate | needs an explicit event policy allowing it, limited to this one workflow file (an owner decision); runs for anyone; lost pending runs need a sweep anyway |

`workflow_run` after a PR run is rejected: it hands untrusted data to a privileged run.

Invariants for either shape, with a lint test:
- the default branch's tools only; the PR is never checked out. PR objects are fetched into a **bare** repository by commit id with `transfer.fsckObjects=true` and read with `ls-tree`, `diff-tree`, `cat-file`: no working tree, so no links followed, no filters, hooks or submodule fetch;
- nothing from the PR is executed, used unvalidated as an argument, or put in `${{ }}` inside `run:`; only PR numbers and 40-hex ids pass, via `env:`;
- no secrets, caches or foreign artifacts; actions pinned by SHA (preferably only `actions/checkout`);
- two jobs. `check` (`contents: read`, `pull-requests: read`): all of 4.4, including YAML parsing by the pinned envmgr. `merge` (`contents: write`, `pull-requests: write` [verify minimum]) **recomputes path, mode and ownership rules itself** from the same ids (git objects and `owner.json`; no setup YAML parsed), needs `check` to have passed for them, then merges;
- **concurrency:** groups are repository-wide, names are case-insensitive, and a new pending run replaces the pending one unless `queue: max` (docs). The privileged group has a name used nowhere else (lint). A PR-controlled `pull_request` workflow could still declare it [verify whether it can cancel runs]; the design must tolerate lost runs, which the sweeper does.

**If the ruleset test of section 8 fails** (the bot cannot merge unowned paths, or can merge owned ones), **keep maintainer merges. Never loosen the ruleset and never add a GitHub App or other stored key to make it work.**

### 4.4 The check

With `H` = head id and `M` = current `main` tip, read from the API at run time:

1. PR open, not draft, base repository this one, base branch `main`.
2. Opener and head repository rules (4.1).
3. **What would change:** the merge result without a working tree (`git merge-tree --write-tree M H` [verify git version]); conflict: not eligible. Changes = `git diff-tree -r -z --raw --no-renames M <result>`: a rename is a delete plus an add, so both sides are checked [roadmap]. Not the files API: it stops at 3000 files (docs).
4. At least 1 and at most 10 changes.
5. Every changed path, deletions included [roadmap], matches the path rule, with the folder equal to the opener's lowercase login.
6. Old and new modes are `100644` or absent. Refused: `100755`, `120000`, `160000` (modes: docs), any type change.
7. Ownership (4.1) read from `M`.
8. No two paths in the result tree equal after case folding; nothing non-conforming under that folder.
9. Each added or changed `.yaml` blob: size limit, then the pinned envmgr, as data [roadmap: schema, catalog names only], against the **signature-verified** index obtained in the same job:
```
ENVMGR_HOME=<fresh temp dir> envmgr packages catalog update
ENVMGR_HOME=<same>           envmgr packages catalog export -o <temp>/index.json
envmgr packages check --public --catalog <temp>/index.json --file <blob in a temp file with a fixed name>
```
   (`catalog export`: phase 6 section 2. Any failure, an expired catalog included, means not eligible. A fresh home has no high-water mark, so rollback protection here is the pinned release's compiled floor and the expiry.) `owner.json`: exact schema.
10. One open PR per user; folder limits.

Anything else, any error, timeout or unexpected answer: **not eligible**, left for a maintainer. The check never closes or rejects on its own.

### 4.5 Merge, TOCTOU, force-push

- **Head:** merge with the API's `sha` = `H` (docs: 409 if the head moved). Never GitHub's "enable auto-merge", which would merge a later head.
- **Base:** the bot is serialised; `merge` re-reads `main` and the PR right before the call and restarts if `main` moved. A human merge can still slip in between: the post-merge audit below and the publish audit (5.1) catch it. [verify whether "require branches up to date" makes the API refuse; turn it on if so]. The docs recommend the asynchronous merge API: confirm it has the same `sha` guard before using it [verify].
- **Squash only**, with a bot-written title and message (`setups: update <folder> (#N)`). Merge commits would put intermediate commits (other files, links, secrets) into history; PR text must not reach commit messages (`[skip ci]`, mentions). Ruleset: linear history.
- **Post-merge audit** in the same job: the new commit's diff re-checked against rules 5, 6 and 8; failure opens a `halt` issue. It is only an early warning: if the job dies after merging, nothing here runs, and merges made with `GITHUB_TOKEN` start no `push` run (docs). **The publish audit is the real control.**
- `merge` then dispatches `publish.yml` (`GITHUB_TOKEN` can start dispatches, docs; `actions: write`).
- **Kill switch:** `AUTOMERGE_ENABLED` exactly `true`; otherwise dry run with reasons in the job summary.

## 5. Design: publication and client

### 5.1 `publish.yml` (from `main`)

Triggers: `push`, dispatch, daily schedule. Own concurrency group.

1. **Halt:** refuses while any open issue is labelled `halt`, or when it cannot ask. Halt stops publishing, not only auto-merge. (A takedown also waits: fix, then close the issue.)
2. **Independent audit of all history since the last published commit.** The anchor is a protected tag `published-<n>` (never read from the host); no tag: only a maintainer dispatch with `first_publication`. The anchor must be an ancestor of the tip. For **each commit** on the way, from git objects in a bare repository:
   - `diff-tree -r -z --raw --no-renames` against its parent; every entry under `setups/`: path rule, old and new mode `100644` or absent;
   - its pull request (API): opener id and who merged. No pull request (direct push): fail;
   - merged by a maintainer (ids from `maintainers.yaml` **as at the anchor**): other paths and `owner.json` changes are allowed, and every `owner.json` change is reported;
   - merged by anyone else (the bot): **full ownership**: every path in the opener's folder, `owner.json` in the parent holds the opener's id, `owner.json` untouched;
   - anything unknown or any API error: fail.
3. **Whole tip tree:** only conforming entries under `setups/`, each folder with a valid `owner.json`, unique ids, no case twins.
4. Failure: publish nothing; a separate job (`issues: write`, fixed text and commit id only) opens a `halt` issue. After repair, a maintainer dispatch naming the reviewed commit id may accept an unexplained commit.
5. Read each setup with `cat-file` from its blob id, **never through a working tree, never following links**; check publication rules with the pinned envmgr (index as 4.4 step 9); leave out blocked ids and files that fail, with a report.
6. Deploy Pages `/v1/users/<folder>.json`, then tag `published-<n+1>`:
   `{"schema":1,"user":"ana","id":123,"commit":"<sha>","setups":{"work":{"sha256":"...","content":"<file>"}}}`

**Hash definition:** `content` is the blob with a leading BOM removed and CRLF turned into LF. `sha256` is over **exactly the UTF-8 bytes of `content`**, which therefore equals contract `pkgfile.Hash` of both the blob and `content`. The client hashes the decoded string without further change.

A catalog name retired later removes the file at the next publish with a report (it fails `check`); existing copies plan that item as `unknown`.

**No signature for setups** (question 4): a public file names only catalog packages, is always shown and never installs unattended. A compromised repo or host can propose a list a person must still accept, or serve an old one.

### 5.2 Client

- **Reference:** `hub:<user>/<name>`; user lowercased; both matched against the path rules **before** a URL is built. Fixed compiled host, HTTPS, no redirects, size cap, no token, no machine data.
- The client checks `sha256`, then `pkgfile.Parse(content, Public)` and `CheckPublishable` [contract 4.4]. It never trusts CI. A published file with `origin` is refused.
- **Copy** (contract 4.4: whoever copies writes `origin`): default `<ENVMGR_HOME>/setups/<user>.<name>.yaml`, or `--as`; the same rule for both. envmgr inserts the one line `origin: {ref: "hub:ana/work", ownerId: 123}` at the top level, then re-parses: apart from `origin` the result must equal the fetched file, else nothing is written. Never overwrites without asking; never becomes the default package file by itself. The copy stays `Public` when edited or moved; `envmgr packages adopt` is the only removal envmgr offers.
- **Edit detection** (for `update` only, **never trust**): `<ENVMGR_HOME>/setups.json`, `{"version":1,"files":{...}}`, records per path the `pkgfile.Hash` of what envmgr wrote, plus ref and owner id. An unknown version counts as no record. Missing or unreadable record: treat the file as edited. Losing it cannot raise trust.
- **Update:** the expected owner id is the file's `origin.ownerId` (after adopt, the record's). A different published id: refuse, the name now belongs to another account. An adopted file has no `origin`: the ref and owner id come from the record; with neither `origin.ownerId` nor a record, `update` refuses and says to `copy` again. An edited or adopted file: show both differences, ask a second time. `update` writes `origin` again, so an adopted file becomes `Public` again; the confirmation says so.
- **`setup --from hub:` and `--plan` write nothing** under home or `ENVMGR_HOME`. [Chosen: a **content field** on `packages.Request` (section 10, N1), not a temp file. On Windows the usual temp folder is inside the user's profile, so "a private temp file elsewhere" cannot be promised.] The request carries the bytes, `Policy: Public`, `Origin{Kind: hub, Ref, OwnerID}`; the catalog is read from the existing cache or the embedded one.
- `--from <repo>`: any source that is not a local path or the registered dotfiles repository is `Public` (contract 4.4). Someone who wants private features clones and registers it deliberately, and phase 5's approval of repository files applies.
- `release` in `prefer` has no effect in any file, and the reserved `releases` key is never allowed in `Public` (contract 4.4), so a copy or an adopt cannot start release downloads.

**Site (cuttable):** a publish page (pick catalog packages or paste, validate in the browser, show the exact file and the warning with a required checkbox, hand over as in phase 6 section 4) and a browse list. A new folder also needs `owner.json`: the page may look up the numeric id through the public users API [verify limits, CORS], or envmgr prints it; a wrong id is not eligible. GitHub is the only authentication. A crafted link can prefill a file under the victim's folder; only they can submit it as themselves: say to read it.

## 6. Security: threats

| Threat | Control | Remaining |
|---|---|---|
| Writing into another folder | 4.4 rules 3, 5; publish audit | |
| Rename or move across folders; merge-time rename detection | no-rename diff of the merge result | |
| Symlink, submodule, executable bit, type change | mode rules; bare repo; publish reads blobs only | |
| Case twins, trailing dot or space, device names | lowercase path rule, case-fold check | |
| Unicode lookalikes, bidi in paths | ASCII rule on raw bytes, `-z` | lookalike **ASCII** logins are different real accounts; the header shows the id; first publication reviewed |
| Reused or renamed account | numeric id from `main`; client owner-id check | old references show the old owner's last content |
| Bot, organization, another person's branch | type and head-owner rules | the opener's own fork collaborators |
| Push or force-push after the check | `sha` on merge | |
| `main` moves, PR retargeted | re-read, serialised bot, audits | short race with a human merge, caught before publishing |
| Merge job dies after merging; halt ignored | publish audits all history itself and refuses while halted | |
| PR forges check or report | maintainer runs tools from `main`; the bot computes its own | |
| PR changes tools, CODEOWNERS, `maintainers.yaml` | tools from `main`; owned paths; maintainer list taken at the anchor | a careless maintainer merge |
| Silently ineffective CODEOWNERS | `*` default; errors API checked | |
| Crafted git objects | `transfer.fsckObjects=true`, bare repo | |
| Injection via titles, branches, names | invariants; fixed commit message | |
| Hostile YAML in a privileged job | parsing only without write permission | the publish build job parses it, with `contents: read` |
| Flooding, huge PRs | caps, fetch limits, per-user limit, manual first publication | maintainer noise |
| Cancelled or lost privileged runs | unique group name; sweeper | delay |
| Secret or personal data published | no place for variables, hosts or secret references [roadmap]; no comments; catalog names only; bounded `description`; warning and typed name | `description`, group names, the list; history and forks |
| Spam, harassment, impersonation | first publication reviewed, report form, `blocked.yaml` | later edits, if auto-merged |
| Hub setup installs unwanted software | catalog names only, plan, confirmation | a person who does not read |
| Copy gains trust by moving or editing | contract `origin` | a person deleting the line |
| Compromised repo or host | client re-check, owner id, confirmation, diff | old or altered lists (unsigned) |

### 6.1 Privacy, abuse and removal

- Folder = GitHub login: publishing ties a software list to that identity. Say so before publishing (CLI, site, README). No counts or telemetry.
- Owner removal: a PR deleting their own `.yaml` files. It leaves the published data at the next publish, **not** history, forks, PR refs or caches. GitHub Support can remove cached views and dereference PRs, only for sensitive data that rotation cannot fix (docs).
- Reporting: a public issue form, plus a **private contact** in `SECURITY.md` for reports that contain the sensitive data (private vulnerability reporting is meant for security researchers, docs); GitHub's abuse report for accounts.
- Takedown (`TAKEDOWN.md`, with a response time the owner can keep): delete by PR, add the id to `blocked.yaml`, publish; leaked secrets: tell the owner to rotate first. Legal notices go through GitHub.
- Contributors agree to the data licence. GitHub's acceptable-use rules forbid publishing others' private information (docs).

## 7. Test plan

### 7.1 Offline adversarial suite (generated git repositories; each "not eligible")

another's file added, changed, deleted; one good file plus a foreign deletion; renames in and out; copy; another folder deleted; `README.md`, `.github/**`, `tools/**`, `blocked.yaml`, `maintainers.yaml`, `.gitmodules`, `.gitattributes`; nested and top-level paths; `..` as a raw tree entry (and refused by fsck); `Setups/`, `setups/Me/`; Cyrillic or fullwidth, zero-width, bidi, NFD; newline, tab, quotes, `$( )`, leading `-`; `con.yaml`; trailing dot; `.yml`; links to `../you/a.yaml` and `/etc/passwd`; linked directory; submodule; `100755`; file/directory swaps; `owner.json` changed, deleted, wrong id, extra or duplicate keys; another's id in a new folder; second folder for one id; reused login; null user; `Bot`, `Organization`; null or foreign head repo; blocked id; draft; other base; conflict; empty diff; 11 files; 65 KiB; comments, `origin`, `releases`, mappings, unknown name, anchors, duplicate keys, UTF-16; stale head; moved `main`; unverifiable or expired catalog; API errors, pagination, odd answers; rename settings in the runner's git config.

Positives: add, change, delete, rename within the own folder. Fuzz: "eligible" implies every changed path is in the opener's folder with mode `100644` or absent.

**Publish audit** (same generator): open `halt`; API down; bad commit in the middle of a range and reverted later (still fails); direct push; merge by the bot of a foreign path; `owner.json` change by a non-maintainer; `maintainers.yaml` changed inside the range does not count; link or executable blob at the tip; anchor missing or not an ancestor; merge job killed after merging, then publish alone detects; nothing deployed on any failure; hash of CRLF and BOM blobs.

### 7.2 Live suite (before D3; dry run first, two non-maintainer accounts)

foreign-folder PR; PR rewriting every workflow; push and force-push between `check` and `merge` (hold `merge` with a temporary environment approval); retarget; another account's branch if GitHub allows it; hostile titles and branches; commit authored with the maintainer's name; two PRs racing; a PR workflow declaring the privileged concurrency group; kill switch; open `halt`. Then enable and repeat the first four. A review by someone who did not write the check.

### 7.3 Client

Hostile references (`../`, `%2f`, `@`, `?`, uppercase, empty); wrong hash, other user, changed id, redirect, oversize, private features, `origin` in published content; copy writes `origin` for default and `--as`, and an edited, moved copy stays `Public`; copy never overwrites silently; **`setup --from <hub: or such a file> --yes` exits 2**; **a copy at the default location, unchanged and then edited, no `--from`, unattended: Packages 3, other steps run**; `--expect-plan` and piped stdin refused; `setup --from hub: --plan` leaves home and `ENVMGR_HOME` byte-identical; `publish` on a private file or a copy lists every offending line, writes nothing, and refuses without a terminal.

## 8. Owner setup by hand

1. Create public repo `environment-manager-setups` (after decision 9); data licence.
2. No self-hosted runner access (phase 6 step 2). Fork approval for all external contributors (it covers `pull_request`; it does **not** hold back `pull_request_target`, docs).
3. Default token read-only; "Actions may create and approve PRs" off; SHA pinning required; allowed actions.
4. Squash merging only; repository "Allow auto-merge" off.
5. CODEOWNERS, **default-owned with one ownerless exception** (a later pattern without an owner removes ownership, docs):
```
*          @<maintainers>
/setups/
```
   so that any new top-level path is owned. Owners need write access and invalid lines are silently skipped (docs): check `GET /repos/{owner}/{repo}/codeowners/errors` after each change.
6. Ruleset on `main`: PR required, linear history, block force pushes and deletion, code owner review. With one maintainer this blocks the owner's own changes to owned paths: phase 6 section 3.7 choice. Tag ruleset for `published-*`: no update or deletion.
7. **Only if auto-merge is built:** required approvals 0 (so only owned paths need review), no bypass for Actions. [verify first, on this repo: `GITHUB_TOKEN` can merge a PR touching only `/setups/` and **cannot** merge one touching anything else.] **If either fails, stay with maintainer merges.** With the `pull_request_target` shape only: an event policy allowing it for that one file. `AUTOMERGE_ENABLED` unset until D3.
8. Pages from Actions; `halt` label; issue forms; `SECURITY.md` contact; `TAKEDOWN.md`; private vulnerability reporting; first publication by dispatch.

## 9. Work packages

| # | Task | Owns | Needs | Accept when | Part |
|---|---|---|---|---|---|
| N | Check only: contract N1 (section 10) is built by phase 4 work package E | no files | phase 4 merged | content request plans like a file; nothing written | smallest |
| B | Ownership check as a pure function, git adapter, local review command | setups `tools/ownership/` | none | D1 | smallest |
| D | Publish with halt and history audit, `/v1/users` | setups `.github/workflows/publish.yml`, `tools/publish/` | B, phase 6 `catalog export` | 7.1 publish cases | smallest |
| E1 | Hub client, `setups show`, `copy` | `internal/setups/**`, `commands/envmgr/setups/**` | N, D format, phase 5 | 7.3 | smallest |
| G | Wizard `--from hub:` and exit cases | `internal/setup/**`, **`commands/envmgr/setup/**`** (agreed with phase 3/5 owner) | E1 | both exit cases | smallest |
| E2 | `diff`, `update`, edit record | as E1 | E1 | 7.3 | cuttable |
| F | `publish`, `unpublish` (until then: contributors write the file by hand and `check --public`) | as E1 | E1 | 7.3 | cuttable |
| H | Site publish and browse | `site/src/**` | D, shared fixtures | D5 | cuttable |
| C | Auto-merge workflow, dry run, lint | setups `.github/` | B, D | 4.3 invariants | **auto-merge, cut for now** |
| I | Live suite, independent review, enable | | C, owner step 7 | D2, D3 | auto-merge |
| J | Docs: `.claude/docs/setups.md`, instructions (review, takedown, change the check), indexes, README, CHANGELOG, roadmap | | shipped parts | | |

## 10. Contract status

**N1 below is now part of the phase 4 plan** [proposed] (section 3.2, `Request.Content`; where the row differs, phase 4 wins), and phase 3's `--from` rule allows `File` or `Content`. The row stays as the reason for it.

**Already in phases 4/5** (no work here): `Request.Policy` and `Origin`; the in-file `origin` key, `packages adopt`, publication rules and `CheckPublishable` (no comments, no `origin`); `release` in `prefer` inert and `releases` reserved; `check --catalog`; the third-party install rules (phase 5 sections 2, 3.1 and 4).

| # | Section | Change still needed and reason |
|---|---|---|
| N1 | phase 4 3.2 `packages.Request` and `Service`; phase 3 section 8 `--from` rule | Add `Content []byte`, exclusive with `File`: parsed with the given `Policy` and `Origin`, no file located or read; `Plan.FilePath` empty, `FileHash` = `pkgfile.Hash(Content)`, `ThirdParty` as usual. `Request` takes only a path today, and `--from hub:` with `--plan` must write nothing. `--from` then sets `File` or `Content`, nothing else |

## 11. Facts checked / [verify]

Docs: list-files stops at 3000; merge `sha` gives 409; async merge API recommended; PR `user` may be null; tree modes; freed usernames can be claimed; `pull_request_target` uses the default branch and runs regardless of approval settings; **default policy blocking it in public repositories, enforced 2026-12-02**; `GITHUB_TOKEN` events start no runs except dispatches; concurrency scope and replacement; authors cannot approve their own PRs; CODEOWNERS behaviour and errors API; ruleset rules; path push rules documented only for private/internal repos (not relied on); sensitive-data removal limits; private vulnerability reporting; acceptable use.

**[verify]:** `GITHUB_TOKEN` merging under step 7; minimum permissions; up-to-date rule against the API; async API guard; commit-to-PR and merged-by data for squash merges; cross-fork PR creation; fork runs and concurrency groups; login rules; `git merge-tree --write-tree` version; users API limits and CORS; web-commit e-mail behaviour.

## 12. Not included

Following a setup; search, ratings, comments; organization folders; private or unlisted setups; setups with mappings, scripts, URLs, variables, hosts or secrets [roadmap]; publishing with a stored token; signing; parent control.

## 13. Open questions for the owner

0. **Build hub setups now, or wait until someone asks? And auto-merge?** [reviewer recommendation, which this plan supports: if built now, the smallest version with maintainer merges; auto-merge cut; phase 7 then stays open against its roadmap done-when]
1. **Decision 9: separate repo `environment-manager-setups`?** [recommend yes]
2. **Maintainer merges each account's first publication?** [recommend yes]
3. **Decision 10: auto-merge own-folder changes?** [recommend not now; later yes, deletions included, only after D1-D3, preferably as the sweeper]
4. **Sign published setups data?** [recommend no in version 1; revisit if unattended use is ever wanted]
5. **Keep `description` in public files?** [recommend keep, 200 characters, shown quoted]
6. **Who receives private abuse reports, how fast?** [recommend a role address, within 7 days]
