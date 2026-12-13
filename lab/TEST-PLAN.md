# Full test plan for the lab

What to test with the [test lab](README.md), in order, and what each case must do. Start, stop and troubleshooting are in the README.

**Scripts.** [`tests/run.sh`](tests/README.md) runs the `A` and `B` cases against a stack of its own.

**Runner.** `A` = scriptable from a shell (a person or an agent). `B` = needs a browser. `O` = the owner runs it (needs a person, or a project rule keeps agents out).

**Where.** `user$` = shell in the user machine (`compose exec user bash`), `server$` = shell in the server (`compose exec server bash`), `host` = the repository root on your machine.

**Pass rule.** A case passes when the expected result is seen, not when the command merely exits 0. Write down the command, exit code and first wrong line for every failure; do not fix during the run.

## 0. Baseline

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 0.1 | A | host: `go test -buildvcs=false ./...` and `go vet ./...` | all pass (symlink tests may skip on Windows) |
| 0.2 | A | host: `compose down -v`, then `compose up --build -d` | `setup`, `server`, `user` healthy; no restarts |
| 0.3 | A | `lab-check` on `user` and on `server` | every line `ok` |
| 0.4 | A | `user$ envmgr version; envmgr agent status` | version `lab`; bound to `server:7777` |

Run sections 1 to 7 in order. Section 8 breaks things on purpose (lockouts, revoke), so it comes last.

## 1. Profiles and shells (user)

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 1.1 | A | `envmgr set dev MY_API_URL https://dev.lab`; `envmgr set test1 MY_API_URL https://t1.lab`; `envmgr list` | both listed |
| 1.2 | A | `export MY_API_URL=orig; eval "$(envmgr use dev)"; eval "$(envmgr use test1)"; eval "$(envmgr deactivate)"`, printing the variable after each | dev value, test1 value, `orig` |
| 1.3 | A | same as 1.2 in `zsh` and in `fish` (`envmgr use dev --shell fish \| source`) | same results |
| 1.4 | A | values with spaces, `'`, `"`, `$(id)`, a newline and `ç`; activate in each of the three shells | value byte-identical, nothing executed |
| 1.5 | A | `envmgr run dev -- printenv MY_API_URL`; `envmgr run dev -- sh -c 'exit 7'` | value; exit code 7; current shell unchanged |
| 1.6 | A | `envmgr profile show dev`, then `--reveal` | masked, then clear |
| 1.7 | A | `envmgr use nope`; `envmgr set dev ENVMGR_X 1`; `envmgr set ../x A 1` | exit 1, empty stdout, clear message |
| 1.8 | A | `envmgr unset dev MY_API_URL`; `envmgr profile delete test1` | gone from `show` / `list` |
| 1.9 | A | `ENVMGR_HOME` set to an empty temp dir, `envmgr list` | empty; the real profiles untouched |

## 2. Hosts entries (user)

The lab edits `$ENVMGR_HOSTS_FILE`, so nothing here changes name resolution.

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 2.1 | A | copy the file; `envmgr hosts add 10.0.0.5 api.lab.test --dry-run` | diff shown, file unchanged |
| 2.2 | A | same without `--dry-run`; `hosts list --all`; diff against the copy | only the envmgr block differs |
| 2.3 | A | `hosts group disable default`, then `enable`; `hosts remove api.lab.test` | entry commented, restored, removed |
| 2.4 | A | `profile hosts add dev 127.0.0.1 dev.lab.test`; `use dev --hosts`; `hosts applied`; `deactivate --hosts` | applied, reported `dev`, removed |
| 2.5 | A | `hosts backup`; change; `hosts restore --list`; `hosts restore` | previous content back |
| 2.6 | A | `hosts add 10.0.0.1 localhost` | refused |

## 3. Config server

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 3.1 | A | `envmgr config login demo-app/dev < /lab/share/config-api-key`; same for `demo-app/stg`; `profile add cfg --from-config demo-app/dev`, `cfgs` for `stg` | keys stored; both profiles verified |
| 3.2 | A | `use cfg`, `printenv`, `use cfgs`, `deactivate`; compare with `lab/demo-config/` | default merged with the environment's file; nested keys as `A__B` |
| 3.3 | A | `envmgr set cfg MY_API_URL local-override`; `use cfg` | the local value wins |
| 3.4 | B | config web (`http://localhost:8090`, password from `lab-info`): change a value of `demo-app/dev`; `user$` `use cfg` again | new value |
| 3.5 | A | host: stop `config-server-api`; `use cfg`; `run cfg`; start it again | cached values with a warning; live values after |
| 3.6 | A | `ENVMGR_CONFIG_API_KEY=wrong envmgr use cfg` | exit 1, empty stdout, no stale values served |
| 3.7 | A | `profile add x --from-config demo-app/dev --server http://config-server-api:8080` | refused: https required |
| 3.8 | A | `config login demo-app/prod` with the same key, then `profile add` for it | exit 1, HTTP 403, no key in the message; the profile is still saved (delete it) |
| 3.9 | A | `config logout demo-app/dev`; `use cfg` | fails with a hint to log in |
| 3.10 | A | `grep -r "$(cat /lab/share/config-api-key)" ~/.config/envmgr` | no match |

## 4. Dotfiles, packages, hook, wizard, TUI (user)

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 4.1 | A | write a file at `~/.bash_aliases`; `dotfiles clone ~/lab/dotfiles.git --link`; `dotfiles status --check` | linked; the old file kept as `.envmgr-bak-*` |
| 4.2 | A | `dotfiles unlink --dry-run`, `unlink`, `link` | backup restored, then linked again |
| 4.3 | A | push a commit to `~/lab/dotfiles.git`; `dotfiles pull` | the change arrives |
| 4.4 | A | `packages search ripgrep`; `packages plan`; `packages check`; `plan --target linux/amd64:ubuntu:26.04` | reports only; nothing installed |
| 4.5 | A | `packages install --group base --plan` | commands and a plan id; nothing runs |
| 4.6 | O | `packages install --group base`, review, `y`; run it again | installs; second run says present |
| 4.7 | A | `hook bash --install` twice; open a new shell; `select dev`; press Enter; `current --status` | one marked block; shell follows `dev` |
| 4.8 | A | `use test1` (recreate it), `select dev`, then `eval "$(envmgr follow)"` | pinned shell ignores the selection until `follow` |
| 4.9 | A | `select --none`; `hook bash --uninstall` | deactivated; profile file as before |
| 4.10 | A | `envmgr setup --plan`; compare `~` and the envmgr home before and after | report only, nothing written |
| 4.11 | O | `envmgr setup` guided, then run it again | each change asked; second run does nothing |
| 4.12 | O | `envmgr` (TUI): create, edit, delete a profile; activate with `eval "$(envmgr tui)"`; Secrets tab | screens render; the shell gets the profile |

4.6 is `O` because the project rules allow real package installs only on CI runners and in containers made by `scripts/ci/packages/container.sh`, and the lab is neither.

## 5. Secrets (owner)

`O`: project rules keep agents from running gopass outside their sandbox. All of it stays in the lab container, x86_64 only.

| ID | Steps | Expected |
| --- | --- | --- |
| 5.1 | `envmgr secrets status` on the fresh machine | exit 1, "no store" |
| 5.2 | `envmgr secrets setup`; `gopass insert lab/api-key`; `secrets status` | store ready |
| 5.3 | `secrets ref dev API_KEY lab/api-key`; `profile show dev`; `use dev` | reference shown, never the value; variable set |
| 5.4 | `secrets check dev --decrypt`; remove the secret; check again | ok, then `MISSING` and exit 1 |
| 5.5 | `use dev` with the secret missing | exit 1, empty stdout |
| 5.6 | `grep -r` for the value in `~/.config/envmgr` | no match |

## 6. Parent and child

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 6.1 | A | `server$ envmgr parent agents`, `invites` | `laptop` online, `rw` |
| 6.2 | A | `parent set laptop p1 A 1`; `show` with and without `--reveal`; `unset`; `delete` | each visible on `user$` `profile show` |
| 6.3 | A | `parent push laptop <server profile>`; `parent pull laptop dev` | copies match |
| 6.4 | A | `parent hosts laptop add 10.0.0.9 db.lab.test`, `list`, `group disable`, `apply-profile dev`, `unapply`, `remove` | only the managed block of the user's file changes |
| 6.5 | A | `parent inventory laptop --json`; search it for a known value | names, system, hosts block; no values |
| 6.6 | A | second child in `user`: `parent invite --name child2 --read-only --addr-public server:7777`; `ENVMGR_HOME=~/lab/child2 envmgr join <code>` | two machines; `parent set child2 ...` refused |
| 6.7 | A | join code for `child3` with `--expires 1m`, used after it expired; a used code again; `parent cancel` then use | all refused the same way (keep under 5 failures, or wait for the lockout) |
| 6.8 | A | `join` again on a bound machine without `--force` | refused |
| 6.9 | A | host: restart `server`; wait | `laptop` online again without re-joining |
| 6.10 | A | host: restart `user`; `lab-check` | ok; no second enrollment |

## 7. Web panel and API

Keep `child2` from 6.6 for tags and fan-out. Sign in values: `server$ lab-info`.

### 7a. Panel (B)

| ID | Steps | Expected |
| --- | --- | --- |
| 7.1 | sign in with password and code; reload; open a bookmark in a new tab | stays signed in |
| 7.2 | sign in with a recovery code from `/lab/admin/admin-init.log`, then the same code again | works once |
| 7.3 | machine list, machine detail, profiles, Hosts tab | matches sections 6.1 to 6.5; values masked |
| 7.4 | reveal a value with a fresh TOTP code; reveal with a wrong code | value once; refused |
| 7.5 | set a variable, delete a profile | visible on `user`; the notice names the variable only |
| 7.6 | add and remove a hosts entry; apply and unapply a profile's hosts (asks TOTP) | user's hosts file follows |
| 7.7 | tag both machines; fan out a set; repeat with `child2` offline | offline and read-only machines reported, not silently skipped |
| 7.8 | create a template, push it to a tag, reopen it | pushed; values never shown again |
| 7.9 | remove the `hosts` grant of a spare machine (asks TOTP) | hosts actions refused; no way to add it back |
| 7.10 | audit page after 7.4 to 7.9 | every write with its caller; no values |
| 7.11 | `server$` `parent show laptop <profile with a reference>` and the panel | locked, cannot reveal (needs section 5) |
| 7.12 | browser console and network tab during 7.3 to 7.8 | no errors; no value in a URL |

### 7b. API tokens and webhooks (A)

Commands and signature check: `.claude/instructions/admin-tokens-webhooks.md`. Base URL inside `server`: `https://127.0.0.1:7780` with `curl -k`.

The lab has no webhook receiver. Use a loopback one in `server` (plain HTTP is allowed only to loopback):

```sh
perl -MIO::Socket::INET -e '$s=IO::Socket::INET->new(LocalAddr=>"127.0.0.1:9999",Listen=>5,ReuseAddr=>1) or die; while($c=$s->accept){ $n=0; while(<$c>){ print; $n=$1 if /^content-length:\s*(\d+)/i; last if /^\r?\n$/ } read($c,$b,$n); print "$b\n"; print $c "HTTP/1.1 204 No Content\r\n\r\n"; close $c }'
```

| ID | Steps | Expected |
| --- | --- | --- |
| 7.13 | `parent token create --name ro --scope read --expires 1d`; GET `/api/v1/machines` | token once on stdout; 200 |
| 7.14 | a write with the `read` token; reveal with any token | 403 |
| 7.15 | a `profiles:write` token: set a variable | 200; audit names the token |
| 7.16 | same request twice with one `Idempotency-Key`; then another body with that key | replayed; 409 |
| 7.17 | `parent token revoke ro`; use it | 401 |
| 7.18 | `parent webhook add --name w --url http://127.0.0.1:9999/hook --event profile.changed --event machine.offline`; change a profile; stop `user` | signed deliveries, names and no values; HMAC verifies |
| 7.19 | stop the receiver, change a profile, start it | delivery retried, then delivered; `webhook deliveries` shows both |
| 7.20 | `webhook add` with `http://server:9999/x` | refused |

## 8. Destructive and negative (last)

| ID | Run | Steps | Expected |
| --- | --- | --- | --- |
| 8.1 | A | `envmgr parent revoke laptop`; watch `user` logs | agent stops within seconds and does not retry in a loop |
| 8.2 | A | `server$ lab-invite`; `user$ lab-join` | online again |
| 8.3 | A | `user$ envmgr agent leave` | parent's calls report offline; then revoke, invite, join |
| 8.4 | B | 6 wrong panel passwords | 429 with a wait; correct login works after it |
| 8.5 | A | 11 bad bearer tokens | 429 |
| 8.6 | A | host: `compose down`, `compose up -d` | profiles, binding, admin and tokens kept; sessions gone |
| 8.7 | A | `compose down -v`, `up -d`, both `lab-check` | clean start again |

## Not covered by the lab

Test these elsewhere; a green run here says nothing about them.

- Windows: PowerShell and cmd activation, the tray icon, symlink rights, elevation, Credential Manager, winget/scoop/choco.
- macOS: everything, including Keychain and launchd.
- `parent service` / `agent service`: the containers have no service manager.
- `envmgr update`, install scripts, release assets: the lab builds from source.
- arm64; real system `/etc/hosts` (in containers envmgr cannot replace a mounted `/etc/hosts`).
- The join over a real network, clock skew, and load.

## Results

Copy the IDs into a note with `pass`, `fail` or `skipped` and the reason. A skipped case is not a pass. Done when sections 0 to 8 have a result for every ID and each failure has its command and output.
