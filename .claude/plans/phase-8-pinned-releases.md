# Plan: phase 8, pinned release downloads

Status: **proposed, not approved** (2026-11-28, review round 1 applied). Parent: `roadmap-setup-packages-secrets.md` section 1 (trust level 2). Builds on the **contract** `phase-4-package-plan.md` (3.2 actions, section 4; `sources.release` and the `releases` key are reserved), on `phase-5-package-install.md` (`Prepared.ID()`, review rules, approvals), and **requires** `phase-6-catalog-repo.md`. Nothing is built.

Marks: **[decided]** confirmed by the owner (in the roadmap only the three bullets of section 5 are; nothing here is) · **[roadmap]** written in the roadmap as an idea, a proposal or its phase table, not confirmed · **[proposed]** recommended here · **[verify]** not checked. Unmarked design is [proposed].

This is the first time envmgr itself puts an executable on the machine. With package managers a bad catalog can pick a wrong package from a signed repository; here it can pick **any bytes**.

**Smallest useful version [reviewer recommendation; owner decides]: none yet. Postpone phase 8 and decide after phase 6 has data** on how many wanted tools no manager provides and publish static builds. If built, the minimum is: schema, offline-signed pins, download and verification, safe extraction, install with receipts, `remove`, and all the rules of 3.3. Cuttable: `upgrade` (remove and install instead, which loses nothing in safety), `release path --install` (print the line only), zip or tar.gz or bare-binary formats not needed by the first pins, bump reports. **No signature or checksum control is cuttable.**

**Hard prerequisites (all of phase 8):** phase 6 section 3.8 (immutable releases, SHA-pinned actions, offline-signed envmgr releases verified by `update`: both trust roots ride in the binary), the phase 6 choice of 3.7, and a shipped phase 6 signed catalog.

## 1. Goal and done-when

**Done when [roadmap phase table]:** the checksum is enforced.

| # | Testable statement [proposed] | Proof |
|---|---|---|
| D1 | No file reaches the tools folder or `PATH` unless the whole download's size and SHA-256 equal the signed pin; on mismatch nothing is left behind and the exit is non-zero | tests: flipped byte, short, long, other asset |
| D2 | No flag, setting, environment variable or package file turns the check off; an entry without `sha256` or `size` is unusable | schema tests; a test over the flag set |
| D3 | A release installs only when **both** hold: a verified, unexpired catalog manifest, **and** a verified, unexpired, not rolled back offline-signed pins file (3.3) that holds exactly that entry and does not revoke it. No embedded pins ship | client tests |
| D4 | The hostile-archive suite writes nothing outside staging | tests on Linux, macOS, Windows |
| D5 | Real install and remove (and upgrade, if built) of one tool per shipped format on the three OSes | CI job `release-real` |
| D6 | A released phase 4-7 binary reading an index with `sources.release` behaves as before | the contract's future-index fixtures |

## 2. What users and contributors see

```
  yazi   install   release 1.2.3 (envmgr download, not from a package manager)
                   https://github.com/<owner>/<repo>/releases/download/v1.2.3/<asset>
                   sha256 3f9a...c1  12.4 MB -> <tools>/bin/yazi
```
```
envmgr packages install ... [--allow-releases]
envmgr setup ...            [--allow-releases]
envmgr packages release list                                      # installed by envmgr: version, source, state
envmgr packages release remove <name>... [--yes]
envmgr packages release upgrade [name...] [--yes] [--allow-releases]   # cuttable
envmgr packages release verify [name...]                          # re-hash installed files, show revocations
envmgr packages release path [<shell>] [--install]                # print (or add) the PATH line
```
- Plan and confirmation show URL, version, size, destination, and the full hash in `--json` and `--plan`. `--print` says "not a command; run `envmgr packages install <name>`": no download-and-run script.
- **Reviewed run** (a person answers envmgr's confirmation, phase 5): no extra flag.
- **Unreviewed run** (`--yes`, `--expect-plan`, unattended wizard): a release becomes a step **only with `--allow-releases`**; otherwise the entry is `needs a person` (3) with no step. **`--expect-plan` alone does not permit a download**: `--plan` prints an id that includes release steps; without the flag the new `Prepared` lacks them, the id differs, exit 2, and the message names the flag. For a repository file, phase 5's approval is required **as well**. For someone else's file or `--catalog`, unreviewed runs are refused as before.
- `--allow-releases` is never stored: not in approvals, groups or any file; each run states it.
- `secrets install` and the Secrets tab never download: they use the embedded catalog, which carries no release pins; they have no `--allow-releases`.
- Contributors add a `release` source by PR. Nobody uploads binaries to envmgr's repositories: envmgr redistributes nothing.

## 3. Design

### 3.1 Which source, when

- **Order [roadmap section 2]:** file override, `prefer`, OS default, pinned release, else manual. By default a release is used only when no usable manager has a source. When managers are missing and a release exists, the plan offers it and names the manager alternative.
- Contract 4.4: the token `release` in `prefer` has **no effect, ever**, so nothing copied, published or upgraded starts downloading. Opting up uses the reserved **top-level key `releases`**, never allowed in `Public`. Proposed shape: `releases: {prefer: true}` puts releases ahead of the OS default for that file. `via: release` is allowed in `Private` only (question 4). Old binaries reject both and so fail closed.
- No package file carries a URL, hash, version or other release field [contract 4.3, 4.4]. A file with `origin` is `Public`, so a copy cannot opt in until a person runs `packages adopt`, which shows the whole file; adopt must show the `releases` key and any release step.

### 3.2 Catalog format

`sources.release` in the source file, a list in the index (contract 4.5). First matching `when` wins.

```yaml
sources:
  release:
    - version: "1.2.3"              # digits-dot, optional suffix
      assets:
        - os: linux                 # required
          arch: amd64               # required
          libc: static              # linux only, required; version 1 accepts only "static"
          url: https://github.com/owner/repo/releases/download/v1.2.3/tool-linux-amd64.tar.gz
          sha256: <64 lowercase hex>   # required
          size: 12999999               # required, exact bytes
          format: tar.gz               # tar.gz | zip | binary
          files:                       # 1..8
            - {path: tool-1.2.3/tool, name: tool}   # path inside the archive; omitted for binary
```

Enforced by `catalog validate` and again by the client:
- **URL:** only `https://github.com/<owner>/<repo>/releases/download/<tag>/<asset>`, `<owner>/<repo>` equal to the package's `repository` (case-folded). No query, fragment, user info or port; no `..` or encoded separators; no `latest`.
- `name`: one of the package's `binaries`, contract pattern, not reserved (3.5). envmgr appends `.exe` on Windows; Windows files must be PE; no scripts.
- `path`: relative, `/`-separated, ASCII, no `..`. A **lookup key only**, never a destination.
- Contract 4.3: download and unpack only; no scripts, commands, arguments, environment, post-install, services, elevation or destination. Self-contained executables only: tool trees, installers (`.msi`, `.exe` setup, `.pkg`, `.deb`), `.dmg`, `.AppImage` stay manual; no `tar.xz`/`tar.zst`.
- **Linux: static builds only.** `platform.Machine` has no libc field and `--target os/arch[:distro[:version]]` cannot express one, so glibc and musl assets would be neither testable nor simulable. Supporting them later is a contract change (a `Machine` field, `--target` syntax such as `linux/amd64:ubuntu:26.04,libc=musl`, fixtures) plus a `requires` token.
- Old readers reject an index above 8 MiB: one version per package, six platform pairs at most, publish fails above 6 MiB. New limits on use get a `requires` token.

### 3.3 Who vouches for the bytes

**The hash is pinned, reviewed and signed. envmgr never fetches a hash at install time** (whoever can replace an asset can replace a checksum beside it).

**CI facts** for a new or changed pin, in a no-secret run started from `main` (phase 6 section 3.3: PR runs are no evidence):
1. download under the client's rules; compute size and SHA-256; they must equal the PR's;
2. cross-check upstream where it exists: the asset's API `digest` (docs: string or null) and a published checksum file; any disagreement fails;
3. verify and report upstream attestations or signatures where published [verify tooling];
4. check every `files` entry and executable type. CI runs a binary only in a separate no-secret job.

This proves users get the bytes that were reviewed, **not** that they are benign or built from the source.

**The offline-signed pins file.** The catalog's online key lives in GitHub, so it cannot vouch for download URLs. A second, **offline** key signs a self-contained document, committed on the catalog's `main` and published as `/v1/pins-<sequence>.json`; the manifest names it by path, size and hash (an ignorable field for old binaries). The signature input is the domain tag `envmgr-release-pins-v1` and a newline, then the payload bytes, so no manifest or other document can pose as it. Payload:
```json
{"type": "envmgr.release-pins", "format": 1, "catalog": "envmgr-community",
 "sequence": 12, "issued": "...", "expires": "...",
 "pins": [{"name": "...", "version": "...", "os": "...", "arch": "...", "libc": "static",
           "url": "...", "sha256": "...", "size": 1, "format": "tar.gz",
           "files": [{"path": "...", "name": "..."}]}],
 "revoked": [{"name": "...", "sha256": "...", "reason": "..."}]}
```

**Client:**
- verify with the compiled offline keys, then `type`, `format`, `catalog`;
- **sequence:** positive, never below the client's high-water mark (in `state.json`, apart from the cache; `catalog reset` keeps it) or the floor compiled into the release; the same sequence with another hash is refused;
- **expiry:** own `expires`, proposed 90 days after `issued`; a lifetime over 120 days is invalid; 24 h skew tolerated on `issued`;
- install only an index entry equal to a pin **field for field**;
- **revocations come only from this file** (no online `revoked` field). The set of the highest sequence accepted applies, and is kept. A missing, invalid, rolled back or expired file: **no release installs**, and `plan`, `list` and `verify` say that revocations cannot be checked since a date, while still showing those already known. Manager sources are unaffected;
- an older catalog pinned with `catalog use --revision` does not lower the pins sequence.

**Re-signing.** Phase 6's re-signing renews only the manifest. It carries the committed pins file unchanged and **cannot extend its expiry**; publish refuses a sequence lower than the live one. The signer must issue a new sequence before expiry **even with no changes**. A release needs both signatures unexpired. The expiry alarm also fires 14 days before the pins expire.

**Window left:** someone holding the catalog repo and online key can publish a newer manifest naming an older, validly signed pins file, hiding a later revocation or restoring a removed pin. Clients that have seen the later sequence refuse it; fresh clients, and clients that never saw it, accept it **until that older file expires** (at most 90 days). A shorter expiry narrows this and costs more signing (question 8).

**Signing routine** (the signer's own copy of the script, never run fresh from the repo):
- the proposed pins from the repo are untrusted input;
- the script diffs them against **the last signed file the signer kept locally**, never one the repo or host supplies; new sequence = local + 1; a repo file with a higher sequence than the local one stops it (someone else signed: investigate);
- it shows every added, changed and removed pin and revocation; removing a revocation needs its own confirmation;
- for new or changed pins the signer downloads and hashes the asset on their own machine;
- the new file is saved locally before it is committed. Losing the local copy: recover from the signer's backup, not from the repo.

**Embedded pins:** **ship none** [proposed]. A pin compiled into envmgr never expires. If ever added, they need an age limit (refused once the build's pin date is older than 90 days) and the revocations of any newer pins file seen; until then `secrets install` downloads nothing (question 6).

**Untrusted catalogs:** with `--catalog`, release sources are `blocked` [contract 4.6]. `envmgr_catalogci` does not lift this (phase 5). Release CI needs its own build tag, proposed `envmgr_releaseci`, with `CI=true`, test keys and a local server, never published, same lint as phase 5.

**Incidents:** a changed hash at an unchanged URL is never "updated" automatically: pull the pin or revoke, then investigate. Checking pins regularly is part of phase 6 WP R; without it, run it by hand. Version bumps are PRs by a person; the report shows old and new version, publish date, changed repository or asset naming, size jump, new files, and "newer than 72 h" (question 5). Changing `repository` on a package with a release is treated as a new package.

### 3.4 Download

- New package `internal/packages/release`, using the **approach** of `internal/update/release.go` (host allow list checked on each redirect, 5 redirects, capped copy while hashing). Not its client, which carries a token.
- First URL: the exact pinned one. Redirects HTTPS only, to `github.com` or `*.githubusercontent.com` (REST docs: handle 302). That suffix also serves user content: the hash is the control.
- No token, cookie, referrer or machine data; `GITHUB_TOKEN` is not used. Proxy and CA settings from the cleaned environment; TLS verification never off.
- Limit = pinned `size` exactly, hard cap 500 MiB; overall and stall time limits; free space checked.
- Into a new 0700 staging folder on the tools folder's file system, not executable. **Verify the whole file before opening it as an archive.** Delete on any failure or Ctrl-C. No cached reuse without re-hashing.

### 3.5 Extraction and installation

Extends the principle of `internal/update/extract.go` (take what is named, ignore the rest):
- only listed `path` entries, matched exactly after `\` to `/` and removal of a leading `./`; **destination is staging + `name`**;
- the entry must be a regular file; links, devices, directories, sparse entries fail; two entries matching one path fail;
- limits: 500 MiB per file, 1 GiB extracted, 20 000 entries, a cap on decompressed bytes while scanning tar; zip sizes enforced while copying;
- archive permissions, owners, times, setuid and attributes dropped; mode `0755`; executable header and architecture checked;
- **nothing downloaded is run** by envmgr: no self test (contract 4.1; `SelfTest` is deliberately not copied).

**Layout** (per user, never system-wide):
```
<tools>/store/<name>/<version>-<sha8>/<files>     tools = %LOCALAPPDATA%\envmgr\tools  or  ~/.local/share/envmgr/tools
<tools>/bin/<name>[.exe]                          symlink (Unix); copy with rename-aside (Windows)
<tools>/installed.json                            receipts, 0600, atomic, under packages.lock
```
Separate from `ENVMGR_HOME` (may be synced) and from envmgr's install folder.

**PATH:**
- only `<tools>/bin`, **appended**; never edited silently (`release path --install` shows and confirms; Windows uses `install.ps1`'s registry-safe method);
- refuse a `name` that already resolves elsewhere on the cleaned `PATH` (report `present`) and a reserved list in code: `envmgr`, shells and interpreters, `sudo`, `doas`, `su`, `ssh`, `scp`, `git`, `gpg`, `gpg-agent`, `pinentry*`, `age`, `gopass`, package managers, core commands; case-insensitive on Windows and macOS;
- never as root or in an elevated terminal: releases stay `needs a person` there **even with `--allow-elevated`** or a yes to `packages.elevated` (stricter than phase 5 section 3.5, which covers managers: an elevated run would leave administrator-created executables in a per-user folder); refuse a tools folder or parent that is a link or writable by others.

**Receipt:** name, version, URL, archive SHA-256, per-file hash and path, catalog id and revision, pins sequence, key ids, date. Order: verify, extract, move into `store`, switch `bin`, write receipt; a failure rolls back; leftovers are removed next run. Afterwards presence is receipt plus files (phase 5 step 0).

### 3.6 Upgrades, removal, revocation

- `install` never upgrades (phase 5); `list` and `plan` say "newer pin available".
- `upgrade` (cuttable): shows old and new, confirms; unreviewed needs `--allow-releases`. A lower version only with `--allow-downgrade`. Same version with another hash: refused.
- `release remove` is the only removal; **removing a name from a package file never uninstalls** [roadmap section 2]. It deletes only receipt paths resolving inside `<tools>`, without following links; a changed file is kept and reported unless `--force`. Nothing a manager installed is touched. It needs no signature and works offline.
- **Revocation:** `policy/revoked.yaml` feeds the pins file's `revoked`. `plan`, `list` and `verify` warn and give the remove command; envmgr never removes by itself.
- Nothing updates in the background; never from the tray, hook or a parent.

### 3.7 The release action

A release is **not** a `manager.Driver` (contract 3.2). It is `plan.Action{Kind: "release", Release: *plan.ReleaseAction}` with `Argv` empty. `Prepared.ID()` (what `--expect-plan` compares) covers entry name, `Action.Canonical()` and `Argv` per step; `Plan.ID()` covers the same canonical bytes.

**Canonical encoding:** compact UTF-8 JSON, keys in exactly this order, every field present (empty string or empty list when unused), files in pin order:
```
{"kind":"release","release":{"op":"install"|"upgrade","package":..,"version":..,"os":..,"arch":..,"libc":..,
 "url":..,"sha256":..,"size":..,"format":..,
 "files":[{"path":..,"name":..,"dest":<absolute final path in bin>}],
 "store":<absolute version folder>,"catalog":..,"replacesVersion":..,"replacesSha256":..}}
```
Catalog revision and pins sequence are **left out**: they change with re-signing without changing what is installed. They are checked at `Prepare` and again just before downloading. The contract's reflection test (a field `Canonical` omits fails) applies.

**Approvals** (phase 5 section 2): the entry for `kind: "release"` carries `name`, `kind`, `elevated: false` and `identity`, the SHA-256 of the canonical bytes, so any change of version, URL, hash, size, files or destination asks again (change R1).

## 4. Security: threats

| Threat | Control | Remaining |
|---|---|---|
| Wrong or corrupted download, mirror or CDN | pinned size and SHA-256 | |
| Upstream replaces an asset or tag | fails closed; incident | blocked until reviewed |
| Upstream compromised before pinning | review, upstream digest and attestations, cool-down, revocation | **not preventable** |
| Malicious PR with matching hash | URL tied to `repository`; evidence outside PR control; signer sees each pin | careless approval; hostile new package |
| Lookalike repository | repository beside homepage; distance flag; checklist | human error |
| Catalog repo and online key compromised | offline pins signature | withheld revocation up to pins expiry |
| Old pins file replayed; revocations stripped | sequence high-water mark and floor, expiry, revocations inside the signed file | fresh clients until expiry |
| Re-signing used to keep old pins alive | manifest re-signing cannot extend pins | |
| Signer tricked by repo content or script | local previous file, own script copy, own download | signer carelessness; theft of the offline key (fix needs an envmgr release) |
| Compromised envmgr release replaces keys | phase 6 section 3.8 | first install; old updaters |
| `--catalog` or profile environment | releases refused for local catalogs; cleaned environment; compiled hosts | |
| Unattended or replayed approval downloads | `--allow-releases`; approval identity; review rules | a person who passes the flag in a script |
| Redirect, token leak | per-hop allow list; no credentials | |
| Bombs, disk filling | exact size, caps | |
| Traversal, link escape, duplicates, special files | destination never from archive; regular files only | |
| Swap between verify and use | private staging, same open file | malware already running as the user |
| Shadowing a command | append only, reserved names, collisions | a new name typed later; user reorders `PATH` |
| DLL planting | only listed executables | tools needing DLLs unsupported |
| Partial install, concurrency | staging, rename, lock, receipt last | |
| Tampered receipt | paths must resolve inside `<tools>` | |
| No OS reputation check | likely no quarantine attribute or Mark-of-the-Web on files envmgr writes [verify]; say so in plan and docs | |
| A parent triggers a download | no remote operation; dependency test extended | |

## 5. Licensing and terms

envmgr downloads from upstream on the user's machine; no mirroring or redistribution. Entries record the upstream repository. GitHub's acceptable-use rules cover delivering malware (docs). Anonymous download limits [verify]. Not legal advice.

## 6. Owner setup by hand

1. Phase 6 section 3.8 done.
2. **Offline pins key** and a spare, on a machine or hardware token that never touches CI, separate from the catalog and envmgr release keys; public keys into an envmgr release; written custody, backup (of the keys **and** the last signed file), rotation and loss procedure.
3. The signer's own copy of the signing script, updated only after review.
4. A signing date before every 90-day expiry, even without changes; watch the alarm.
5. Catalog repo: `pins/` and `policy/revoked.yaml` owned; pin and `repository` changes reviewed with phase 6 section 3.3 evidence (path rules cannot see inside package files).
6. A second reviewer if at all possible; decide who revokes and how fast.

## 7. Test plan

- **Checksum:** flipped byte, short, one byte extra, empty, HTML error with 200, right hash wrong size and the reverse, bad hex, missing field, lying `Content-Length`, dropped connection; afterwards tools, `bin`, staging unchanged or empty.
- **Pins:** unsigned; online key only; manifest presented as pins and pins as manifest (domain and type); wrong catalog; sequence lower, equal with other content, below the floor; expired; lifetime too long; future `issued`; **new manifest naming an old pins file** (refused after the newer was seen); revocation known then file missing or expired (still shown, nothing installs); re-signed manifest with expired pins; `catalog reset` and `use --revision` keep the mark; entry differing in any one field; revoked pin; `--catalog`; embedded catalog never yields a release.
- **Signing script:** repo supplies a doctored "previous" file (ignored); repo sequence ahead (stops); revocation removal needs confirmation.
- **Review flags:** `--yes` without `--allow-releases` (3); **`--expect-plan` without it (2), with it runs only on an equal id**; repository file needs flag and approval; changed hash voids approval; third party refused; `setup` flags; `secrets install` and the tab fail the test if a release action ever appears. Canonical encoding golden and reflection test.
- **Network:** redirects to `http`, other or lookalike hosts, user info, IP, loop; slow body; profile proxy ignored; no token even with `GITHUB_TOKEN`.
- **Archives** (tar.gz, zip): `../`, absolute, drive, backslash, `tool:evil`, link then write through it, hardlink, device, duplicates, case twins, differing zip headers, bombs, 100 000 entries, trailing data, missing file, wrong arch, script as `.exe`. Fuzz: nothing outside staging.
- **PATH and lifecycle:** reserved and colliding names, root and elevated, unsafe tools folder, running executable on Windows, tampered receipt, modified file on remove, interrupted at each step, two processes.
- **Compatibility:** D6; index size. `releases` key and `via: release` rejected in `Public`; `prefer: [release]` still has no effect.
- Real downloads only in `release-real` on throwaway runners, never on a developer machine; unit tests use a local TLS server.

## 8. Work packages

| # | Task | Owns | Needs | Accept when | Cut? |
|---|---|---|---|---|---|
| A | Schema, validation, index | `internal/packages/catalog/release*` | phase 6 | D6 | no |
| G | Pins format, verification, state; signing script | `internal/packages/catalog/remote/pins*`; catalog `tools/sign-pins/` | A, owner step 2 | pins and script tests | no |
| C | Download and verify | `internal/packages/release/fetch*` | A | D1, D2, network | no |
| D | Extraction | `.../release/extract*` | none | D4 | no |
| E | Store, receipts, PATH, remove | `.../release/store*` | C, D | lifecycle | `path --install` |
| P | `releases` key, `via: release`, planner, `ReleaseAction` and `Canonical` | `internal/packages/{pkgfile,plan}` | A, G | goldens; R2 | no |
| F1 | Engine case, `install.Options.AllowReleases` (`ErrNeedsReview` rules unchanged), approval identity, `install --allow-releases`, release build tag | `internal/packages/install/**`, `commands/envmgr/packages/install*` | E, P | review-flag tests | no |
| F2 | `setup --allow-releases`, `Inputs.AllowReleases` (set only by the flag; never remembered), preview and results | `internal/setup/**`, `commands/envmgr/setup/**` | F1 | wizard tests | no (else the wizard reports releases as needing a person) |
| F3 | `secrets install` and tab: no flag, `AllowReleases` always false, a release action is an error | `internal/packages/gopassinstall/**` | F1 | guard test | no |
| F4 | `release list/remove/verify/path`; `upgrade` | `commands/envmgr/packages/release*` | F1 | tests | `upgrade` |
| H | Catalog pin checks, revocation, publish of the pins file, alarm | catalog repo | A, C, G | 3.3 | scheduled retest |
| I | Real CI, first pins | workflows, catalog | all above | D5 | |
| J | Docs: `.claude/docs/releases-install.md`, instructions (pin; revoke; sign), indexes, README, CHANGELOG, roadmap | | all | limits written | |

Independent security review of C, D, E, G and F1 before the first pin is published.

## 9. Contract status

**Already in phases 4/5** (no work here): `Plan.ID()` and `Prepared.ID()` over canonical actions, with a release required to include URL, hash, size, files and destinations; the `ActionKind` extension point and releases not being a `Driver`; the exception to "never fetched" for asset URLs; what `release` may contain; `--catalog` never supplies releases; `release` in `prefer` inert for ever, the reserved `releases` key never in `Public`; receipt as idempotence step 0; `release remove` as the only removal; release approvals needing a full identity; a separate test switch for release CI.

**Still to change (made by this phase, owned by P, F1, F2).** Releases also refuse elevated runs (3.5), a narrower rule that changes nothing for managers:

| # | Section | Change and reason |
|---|---|---|
| R1 | phase 5 section 2, approval record | Add `identity` for `kind: release` (3.7). The listed fields cannot express a release; an older envmgr meeting the new key reads no approvals, which fails closed |
| R2 | phase 4 4.4 and 3.4 | Define `releases: {prefer: true}` and `via: release` (`Private` only); `adopt` shows them |
| R3 | phase 5 sections 2, 3.1, 4; phase 3 `Inputs` | `--allow-releases`, `Options.AllowReleases`, `Inputs.AllowReleases`; `--expect-plan` without it never downloads |

## 10. Facts checked / [verify]

Checked: `internal/update` code; `docs/releases.md` (unsigned releases). Docs: nullable asset `digest`; downloads may answer 200 or 302; immutable releases.

**[verify]:** quarantine and Mark-of-the-Web; safety of the standard `debug/*` parsers on hostile input; current redirect hosts; download limits; attestation verification without a heavy dependency; how many wanted tools publish static Linux builds.

## 11. Not included

Other archive formats; tool trees; installers; system-wide installs; glibc or musl builds; user version pins (open decision 5); side-by-side versions; background updates; other hosts; embedded pins; scripts [roadmap]; building from source; mirrors; release fields in package files [contract].

## 12. Open questions for the owner

0. **Postpone phase 8 and decide after phase 6 data?** [reviewer recommendation and mine: yes]
1. **Offline-signed pins file?** [recommend yes; do not ship phase 8 without it. Cost: signing by hand for every pin change and at least every 90 days]
2. **GitHub releases only, from the package's repository?** [recommend yes]
3. **`--allow-releases` for unreviewed runs, `--expect-plan` included?** [recommend yes]
4. **`via: release` and the `releases` key in private files?** [recommend yes]
5. **72 h cool-down with a security-fix override?** [recommend yes]
6. **gopass pin for Debian and Ubuntu?** [recommend not now. It would have to come from the signed pins, while `secrets install` uses the embedded catalog, which ships none; that needs its own design]
7. **Static Linux builds only?** [recommend yes]
8. **Pins expiry: 90 days?** [recommend 90; 30 narrows the hiding window and triples the signing]
