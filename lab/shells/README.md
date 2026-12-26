# Shell lab

envmgr, built from this checkout, in one container with many shells: bash, zsh, fish, pwsh, nushell, elvish, xonsh, tcsh, csh, dash, ksh93, mksh, busybox ash, yash, posh and rc. For testing shell behaviour (above all `envmgr shell <profile>`) automatically and by hand. linux/amd64, podman.

Separate from the lab in [`../README.md`](../README.md); nothing here uses `compose.yaml`.

## Run

Linux or inside a WSL distro, from the repository root:

```sh
bash lab/shells/run.sh              # build, run every tests/*.sh at once, print the summary
bash lab/shells/run.sh --attach     # try the shells by hand
```

From Windows: `wsl -d <distro> --cd <repo> -e bash lab/shells/run.sh`.

Options: `--no-build` (use the image as it is), `--no-cache` (rebuild all), `--timeout SECONDS` (whole run, default 300). The container is removed afterwards and has no network. The image is `localhost/envmgr-shelllab`.

The exit status is 1 when a check fails, a test file gives no result or does not end, or a shell cannot print its version. `results/` (ignored by git) holds, per test file, `<name>.tsv` (`STATUS<TAB>check<TAB>detail`), `<name>.log` and, after a failure, `<name>.screen.txt` (the last screen lines); plus `summary.txt` and `versions.txt`.

## Attach

One tmux window per shell, each with its own `HOME`, `ENVMGR_HOME`, hosts file and the demo profiles; window `help` lists commands to try.

| Keys | |
| --- | --- |
| `Ctrl-b n` / `p` | next / previous window |
| `Ctrl-b w` | list of windows |
| `Ctrl-b [` | scroll back (`q` leaves) |
| `Ctrl-b d` | leave; the container is removed |

A window whose shell has exited stays on screen (`Ctrl-b &` closes it).

## Demo profiles (fake values)

| Profile | Contents |
| --- | --- |
| `dev` | `MY_API_URL=http://dev.example.test:3000`, `API_KEY=fake-dev-key`, `GCP_PROJECT=demo-dev`, hosts `127.0.0.1 api.dev.example.test` |
| `external` | `MY_API_URL=https://external.example.test`, `API_KEY=fake-external-key` |
| `tricky` | `MY_API_URL`, `GREETING` with quotes, `$`, backquotes, `;`, `&`, `\|` and non-ASCII (`$LAB_TRICKY` in a test) |

## Writing a test

`tests/<name>.sh` is a bash script; all of them run at the same time, so a file must not depend on another. [`tests/bash.sh`](tests/bash.sh) is the example, [`tests/smoke.sh`](tests/smoke.sh) starts every shell.

```bash
#!/usr/bin/env bash
. "${LAB_DIR:-/opt/lab}/lib.sh"

sh_start_shell fish || { fail "fish starts"; exit 0; }
sh_send 'envmgr shell dev --shell fish'
sh_ready || { fail "child shell starts"; exit 0; }
check_env "variable set" MY_API_URL http://dev.example.test:3000
```

Sourcing `lib.sh` gives the file a private `HOME`, `XDG_*`, `ENVMGR_HOME`, `ENVMGR_HOSTS_FILE` and tmux server, the demo profiles, quiet startup files (plain prompts, no banners or first-run questions), `SHELL=/bin/bash` and the current directory `$HOME`. Change startup files or export variables **before** `sh_start`; the shell gets the environment of that moment. An `EXIT` trap cleans up and records a FAIL when the script itself exits non-zero.

| Function | Does |
| --- | --- |
| `pass NAME`, `fail NAME [DETAIL]`, `skip NAME REASON` | one result line; `fail` also saves the screen |
| `sh_start CMD [ARGS...]` | run a program in a new tmux session (replaces the current one), wait for the screen to settle |
| `sh_start_shell NAME [ARGS...]` | `sh_start` with that shell's command from `LAB_SHELLS`, then `sh_ready` |
| `sh_send LINE` | type the line and press Enter |
| `sh_type TEXT`, `sh_key KEY...` | type without Enter; tmux key names (`C-c`, `Enter`, `Up`) |
| `sh_sync [SECONDS]` | wait until the shell has run everything sent so far |
| `sh_ready [SECONDS]` | like `sh_sync` for a shell that is still starting, such as a child of `envmgr shell` (retypes the marker; default 60) |
| `sh_env VAR` | print what a child of the shell sees: the value, `<unset>`, or `<timeout>` (status 1); newlines as `\n` |
| `check_env NAME VAR WANT`, `check_unset NAME VAR` | `sh_env` turned into pass/fail |
| `sh_wait ERE [SECONDS]` | wait for a line of the screen or scrollback to match |
| `sh_capture` | screen and scrollback as plain text |
| `sh_wait_exit [SECONDS]`, `sh_dead`, `sh_stop` | exit status of the program; whether it ended; kill the session |

The default wait is `LAB_TIMEOUT_SHORT` (15 s).

Shells differ in quoting, expansion and redrawing, so the helpers do not rely on them:

- `sh_env` and `sh_sync` type the external commands `labenv ID VAR` and `labmark ID` ([`bin/`](bin/)), which need no quoting anywhere.
- The typed line never contains the text they wait for, so its echo cannot match. Do the same with `sh_wait`: a pattern that matches the typed command matches at once.
- Call `sh_env` for state instead of matching prompts; nu, pwsh and xonsh redraw them.
- `sh_env` sees exported variables only, which is what envmgr sets.
- After `sh_send 'exit'` the next helper types into the parent shell.

Which activation each shell supports is envmgr's choice, not the lab's: `envmgr shell` knows bash, zsh, fish, pwsh (`powershell`) and cmd; `use --shell` also emits code for the same list. Other shells can still run under `envmgr run <profile> -- <shell>`.

To run a single file while working on it, keep the image and mount nothing:

```sh
bash lab/shells/run.sh                      # rebuilds only the last layers after a test edit
podman run --rm --network none localhost/envmgr-shelllab bash -c '/opt/lab/tests/bash.sh'
```

## Adding a shell

1. Install it in [`Dockerfile`](Dockerfile): a Debian package in the last stage, or a release download in the `releases` stage pinned by version and SHA-256, from the project's official releases.
2. Add `name|start command|version command` to `LAB_SHELLS` in [`lib.sh`](lib.sh); the command words are split on spaces. `smoke.sh`, `versions.sh` and `--attach` pick it up.
3. If it shows a banner or asks questions on first start, write its startup file in `lab_sandbox`.
4. Run `run.sh`.

## Pins and what is left out

The Go and Debian base images are pinned by the digest of their amd64 manifest; pwsh, nushell and yash (built from source) by version and SHA-256. The other shells are the Debian trixie packages and follow that release's updates.

Not included: Oils (`osh`/`ysh`) has no Debian trixie package and no binaries or source archives in its GitHub releases; `es` is not installed; `cmd` and Windows PowerShell need Windows.
