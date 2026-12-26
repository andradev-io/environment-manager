# Test lab

The whole of envmgr on one machine: an envmgr server with the web panel, a user machine with envmgr, and a config server. For trying envmgr by hand; not a deployment. All commands run from the repository root; `docker compose` and `podman compose` take the same arguments.

Separate from it, [`shells/`](shells/README.md) is one container with many shells for testing shell behaviour (`envmgr shell`, `use`, the hook).

The full test plan for this stack is in [`TEST-PLAN.md`](TEST-PLAN.md), and the scripts that run it in [`tests/`](tests/README.md).

## Start

```sh
docker compose up --build -d
docker compose ps          # setup, server and user become healthy
```

On Windows with podman in a WSL distro, if `podman compose` picks Docker's `docker-compose.exe` and it cannot reach podman, run it inside the distro (needs `podman-compose` there):

```sh
wsl -d <distro> -u root --cd /mnt/<drive>/<path to the repo> -- podman-compose up --build -d
```

## Demo video

`lab/demo/record.sh` records the site's videos from a stack of its own (`.claude/instructions/edit-site.md`), four of them into `docs/showcase/media`:

| Video | Files (video, poster) |
|---|---|
| Walkthrough, English | `demo.mp4`, `demo-poster.jpg` |
| Walkthrough, Portuguese (Brazil) | `demo.pt.mp4`, `demo-poster.pt.jpg` |
| Config server integration, English | `demo-config-server.mp4`, `demo-config-server-poster.jpg` |
| Config server integration, Portuguese (Brazil) | `demo-config-server.pt.mp4`, `demo-config-server-poster.pt.jpg` |

```sh
lab/demo/record.sh                                  # all four (about 15 minutes)
lab/demo/record.sh --lang pt --video config-server  # one: --lang en|pt|all, --video main|config-server|all
lab/demo/compose-video.sh pt main                   # join again the scenes already recorded (needs FONT)
```

Captions, machine labels and the typed `# comment` lines are in `lab/demo/lang/<lang>.sh`; command output and the app stay English. Each video starts from an empty stack (compose project `envmgr-lab-demo`, ports 7782 and 8092), so runs cannot go in parallel. Scene files, logs and `chapters.txt` (where each scene starts) are in `lab/demo/out/<lang>/<video>/`. `--keep` leaves the last stack running. Watch each video before committing it: the admin account scene must never show the QR code or the recovery codes.

Voice-over: `lab/demo/narrate.sh` reads `docs/showcase/demo-narration.md`, speaks each timestamped paragraph and lays it on the matching video, writing `lab/demo/narrated/` (not committed). The site's videos are these narrated ones: after recording and narrating, copy them over the silent files in `docs/showcase/media/`. It runs in a container and needs network: `edge-tts`, an unofficial client, sends the script text to Microsoft's speech service. A paragraph longer than its slot is spoken up to 15% faster; `OVERRUN` in the output means shorten it. `VOICE=<name>` picks another voice.

## Check

```sh
docker compose exec user lab-check      # agent bound, config login, --from-config, run, use, deactivate
docker compose exec server lab-check    # laptop online, push, inventory, panel served
docker compose exec server lab-info     # passwords, TOTP code, API key (--qr for an authenticator app)
```

Every line of a `lab-check` starts with `ok`; the first `FAIL` names the step and exits 1.

## Try the flows

On the user machine (`docker compose exec user bash`):

```sh
envmgr config login demo-app/dev < /lab/share/config-api-key    # or paste the key from lab-info at the prompt
envmgr profile add dev --from-config demo-app/dev               # demo-app also has stg
eval "$(envmgr use dev)"; echo "$MY_API_URL"; eval "$(envmgr deactivate)"

envmgr set local MY_API_URL http://localhost:3000
envmgr profile hosts add local 127.0.0.1 api.lab.test
envmgr hosts apply local; cat "$ENVMGR_HOSTS_FILE"

envmgr dotfiles clone ~/lab/dotfiles.git --link
envmgr packages plan
envmgr packages install --group base      # review and answer y: jq and ripgrep
envmgr hook bash --install                # then open a new shell
envmgr                                    # the TUI
envmgr setup                              # the wizard
gopass setup && envmgr secrets status     # secret references (x86_64 image)
```

On the server (`docker compose exec server bash`):

```sh
envmgr parent agents
envmgr parent profiles laptop
envmgr parent show laptop dev
envmgr parent hosts laptop add 10.0.0.9 db.lab.test
envmgr parent inventory laptop
envmgr parent token create --help
```

In the browser:

- Panel: https://127.0.0.1:7780. Accept the self-signed certificate and sign in with the password and code from `lab-info`.
- Config server: http://localhost:8090, user `admin`. Change a value of `demo-app`, then `eval "$(envmgr use dev)"` again on the user machine.

Join by hand:

```sh
docker compose exec server envmgr parent revoke laptop
docker compose exec server lab-invite
docker compose exec user lab-join
```

## gopass and dotfiles from variables

`user/lab-provision` sets up both on the user machine when their variables are set; unset ones are left alone, and what already exists is kept. Put them in `.env` next to `compose.yaml` (ignored by git and by the image build) or in the shell, then `docker compose up -d`. It runs on each start; run it by hand with `docker compose exec user lab-provision`.

```sh
LAB_DOTFILES=https://github.com/<you>/dotfiles.git   # envmgr dotfiles clone + link
LAB_GOPASS_EMAIL=lab@example.invalid                 # a new store with a new key
LAB_GOPASS_PASSPHRASE=                               # empty: unprotected gpg key
```

| Variable | Meaning |
| --- | --- |
| `LAB_DOTFILES` | dotfiles repository: URL or path inside the container |
| `LAB_DOTFILES_DIR` | where it is cloned (default `~/dotfiles`) |
| `LAB_GOPASS_EMAIL` | create a new store with a new key for this address |
| `LAB_GOPASS_NAME` | name on the key and the store's commits (default `lab`) |
| `LAB_GOPASS_STORE` | clone this store instead of creating one |
| `LAB_GOPASS_CRYPTO` | `gpg` (default) or `age`, for a new store |
| `LAB_GOPASS_PASSPHRASE` | protects the new key; required for `age` |
| `LAB_GOPASS_KEY_FILE` | gpg private key to import first, to read a cloned store (`docker compose cp key.asc user:/home/dev/`) |

- A private repository over SSH needs your key in the user machine's `~/.ssh` first; the lab has none.
- A passphrase given this way is visible in `docker inspect`, and a key copied in stays in the `user-home` volume until `down -v`. Use throwaway ones.
- gopass is x86_64 only.

## Stop, reset, update

```sh
docker compose down               # keeps the data
docker compose down -v            # the next start is from scratch
docker compose up --build -d      # after a code change
```

## Troubleshooting

- `address already in use`: set `LAB_PANEL_PORT` or `LAB_CONFIG_PORT` (`lab-info` still prints the default ports), then `up -d` again.
- A service is not healthy: `docker compose logs <service>`.
- `config login` cannot store the key: `docker compose restart user` (restarts D-Bus and the keyring).
- The panel rejects a correct code: each code works once; wait 30 seconds.
- The config server answers 504 after `config-server-api` was restarted: restart `config-server-web` too (it keeps the old address).
- Passwords no longer match after deleting only some volumes: `down -v`.

## What it is made of

| Service | What it is | Reachable |
| --- | --- | --- |
| `setup` | Deploy script (`server/lab-setup`): passwords, TLS certificate, demo configs, then a read-only API key. Stays running. | |
| `server` | `envmgr parent serve --web`; creates the panel admin on the first start and leaves a join code for the user machine | panel on 7780 |
| `user` | Debian "laptop" (user `dev`, sudo without password): envmgr, gopass (x86_64 only), git, bash, zsh, fish, gnome-keyring; joins on the first start (`LAB_AUTO_JOIN=0` turns that off) | `exec user bash` |
| `config-server-api`, `config-server-web` | `ghcr.io/andradev-io/config-server-*` 0.2.0 (`CONFIG_SERVER_VERSION` overrides), local auth | web UI on 8090 |
| `config-tls` | Caddy serving the web UI as `https://config.lab.test` | inside the lab |

envmgr is built from the checkout, panel included, not installed from a release.

- **TLS proxy.** envmgr accepts plain `http` for a config server only on localhost, so the lab makes a CA, which the user machine trusts. The CA key is deleted after signing the one certificate.
- **Panel admin.** `parent admin init` reads the password only from a terminal, so `server/lab-admin-init` drives it with `expect`. It creates the account `admin` (`--username admin`), the name the browser tests sign in with. QR code and recovery codes: `/lab/admin/admin-init.log` in the server.
- **Join codes** are single-use and expire. The server writes a new one (valid 24 hours) on each start while `laptop` is not enrolled; `lab-invite` writes one on demand. The user machine restarts its agent only when the binding changes, so a revoked machine does not run into the server's lockout.
- **API keys** on the user machine go to a real Secret Service (gnome-keyring), so `config login` behaves as on a desktop.
- **Hosts file.** The user machine uses `ENVMGR_HOSTS_FILE=/home/dev/lab/hosts`: a container's `/etc/hosts` is a mount point, which envmgr cannot replace on Linux. Entries there do not change name resolution.
- **No one-shot services.** `podman-compose` cannot start a service that depends on a container that has exited, so `setup` stays running and is waited on by health check.
- **Secrets** are throwaway values generated into volumes, never in the repository. The user machine reads the `share` volume (join code, API key, CA certificate), not the `admin` volume (passwords, TLS key).

## What has been run

2026-12-12, `podman-compose` 1.6.0 and podman 6.1.4 in WSL (linux/amd64): a start from empty volumes; `lab-check` on both machines, also after restarting them; dotfiles clone and link; `packages plan` and an interactive `packages install`; profile hosts apply; parent hosts add; hook install; revoke, `lab-invite`, `lab-join`; login to the panel and to the config server API.

`lab-provision`: the dotfiles part ran twice and with a bad source; its gopass part has not been run.

Not run: `docker compose` (same file), arm64, `gopass setup` and secret references, clicking through either web UI, `lab-info --qr` with a phone.

Every video opens with a 6 second title screen made by `compose-video.sh` (its texts are in `lab/demo/lang/`), which is also the poster. `lab/demo/narrate/samples.py` speaks one paragraph with several voices to compare them.

Your own voice: `lab/demo/narrate.sh --page` writes `lab/demo/voice/record.html`. Open it in Edge or Chrome, pick the folder `lab/demo/voice` in it and record one take per paragraph, then run `narrate.sh <video.mp4>`. Takes are not committed; silence is trimmed and loudness evened, a take over its slot is sped up to 15%, and a video with only some paragraphs recorded is skipped. Run `--page` again after editing the script.

Voice cloning (experimental): `lab/demo/voiceclone/` speaks a text in the voice of `lab/demo/voice/reference.<ext>` with Chatterbox Multilingual, on this machine. Build it with `podman build -t envmgr-demo-voice:local lab/demo/voiceclone`, run it with `podman run --rm -v "$PWD:/repo" -v envmgr-demo-voice-models:/models envmgr-demo-voice:local pt`; the output is in `lab/demo/narrated/clone/`. The image is about 7 GB and the first run downloads the model. It is not wired into `narrate.sh` yet.
