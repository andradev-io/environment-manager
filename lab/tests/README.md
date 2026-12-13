# Lab test suite

The [test plan](../TEST-PLAN.md) as scripts: bash for the command line, Playwright for the web panel and the config server UI. Case names carry the plan's IDs.

```sh
bash lab/tests/run.sh                 # fresh stack, all stages, removed at the end
bash lab/tests/run.sh shell           # one stage: shell, browser, destructive
bash lab/tests/run.sh browser --keep  # leave the stack; --reuse runs against it again
```

With podman in a WSL distro, run it inside the distro:

```sh
wsl -d <distro> -u root --cd /mnt/<drive>/<path to the repo> -- bash lab/tests/run.sh
```

The suite uses a compose project of its own (`envmgr-lab-test`, panel 7781, config UI 8091) and ignores your `.env`, so a lab you use by hand is not touched. It needs `docker compose` or `podman-compose` (`COMPOSE` overrides) and, on the first run, the Playwright image (about 2.6 GB). `--go` also runs `go vet` and `go test` with the machine's Go.

## Result

One line per case: `ok`, `not ok` (with the last lines of output), `skip`, or `known`. The exit code is 0 when there is no `not ok`. Logs are in `results/`; Playwright's report, screenshots and traces in `results/browser/`. Traces hold the lab's throwaway passwords.

`known` is a case that fails because of a finding that is not fixed. It starts failing the run once it passes, so the marker gets removed (`xfail` in shell, `test.fail` in Playwright).

No case is marked `known` at the moment.

## Not run unless asked

| Flag | Cases | Why |
| --- | --- | --- |
| `--gopass` | 5.x | runs a real gopass (in the container, with fake values) |
| `--packages` | 4.6 | real package installs are for CI and throwaway runs (project rule) |

Cases that need a person (guided `setup`, the TUI, a locked profile in the panel) are reported as `skip` or left to the plan.

## Layout

| Path | What |
| --- | --- |
| `run.sh` | stack, stages, summary; cases that stop or restart services |
| `lib.sh` | `t`, `xfail`, `skip` and the assertions |
| `user/*.sh` | cases that run inside the user machine |
| `host/*.sh` | cases across machines: parent and child, API and webhooks, destructive |
| `browser/` | Playwright project; `helpers.ts` holds sign-in and one-time codes, `specs/` run in name order with one worker |

## Adding a case

Write a function, assert with `eq`, `has`, `hasnt`, `refuses` or `within`, and register it with `t <id> <function> "<description>"`. A case runs in its own subshell with `set -e`; files and containers are shared, so put back what you change. In Playwright, every code for a TOTP check comes from `freshCode()`: the hub takes each 30-second step once.
