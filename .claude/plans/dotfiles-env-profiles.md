# Plan: environment-variable profiles for the owner's dotfiles

Status (2026-12-01): steps 3 and 4 are built in the dotfiles (pushed in the owner's commit of 2026-12-01), except removing `switch_gcp_credentials`, which waits until `ep` has been used on a real machine. `ep` takes one context name and no flags. Tested with dummy contexts and a temporary `ENVMGR_HOME`: `profiles.ps1` and the PowerShell functions on Windows PowerShell 5.1; `profiles.sh` on Git Bash and Arch bash; the zsh functions and the Starship module on Arch (WSL). Not tested: PowerShell 7, macOS (bash 3.2), the full shell startup files, and how kubectl and gcloud behave (step 3 under "How to verify"). Steps 1, 2 and 5 are the owner's. Both the dotfiles repository and this one are public: no account names, project ids, cluster names, hosts or values go into either.

## Goal

Replace hand-switching of cloud and cluster context with `envmgr` profiles: one command changes the context of the current shell, and deactivating restores what was there.

## What the dotfiles do today

| Setting | Where | Note |
|---|---|---|
| `GCP_DIR=~/.gcp`, `switch_gcp_credentials` | `zsh/environment-variables.zsh`, `zsh/functions/gcp.zsh` | Meant to pick `GOOGLE_APPLICATION_CREDENTIALS`. The menu loop never selects or exits; the selecting code is commented out |
| `KUBECONFIG` | `zsh/environment-variables.zsh` | Only when unset: joins `~/.kube/merged.yaml`, `~/.kube/config` and `~/.kube/configs/*`, so a new shell sees every cluster |
| `SOPS_AGE_KEY_FILE` | `.zshenv` | Only when unset |
| Secrets as variables | `.zshenv`, `.zshrc`, `powershell/profile.ps1` | `secrets/env.sops.env`, decrypted with sops (not opened for this plan) |
| Starship | `starship/starship.toml` | Already shows the gcloud and Kubernetes context when these variables are set |

## envmgr limits that shape the design

1. **One active profile per shell.** `use b` restores what `a` set. So a profile is a whole context (`work`, `personal`, `homelab`), not one per tool.
2. **Values are literal.** `~` and `$HOME` are not expanded. Paths differ per machine, so profiles are created on each machine.
3. **No profile file or import.** Profiles live in `ENVMGR_HOME`. The repeatable form is a script in the dotfiles that runs `envmgr set`.
4. **Secret references read gopass only**, not sops. The sops file stays as it is.
5. **A variable a profile does not set falls back to the shell's earlier value.** For `KUBECONFIG` that is the all-clusters list, so every context profile must set the same variables.

## Design

Context names below are placeholders until the owner lists the real ones.

| Variable | Why | Value per context |
|---|---|---|
| `KUBECONFIG` | kubectl, helm and k9s see only this context's clusters | one file, `~/.kube/contexts/<context>.yaml` |
| `CLOUDSDK_ACTIVE_CONFIG_NAME` | picks the `gcloud` CLI account and project | a named gcloud configuration |
| `GOOGLE_APPLICATION_CREDENTIALS` | picks the key for libraries and Terraform; the `gcloud` CLI does not use it to sign in | `~/.gcp/<context>/<file>.json` |

A context with no cluster or no GCP account still sets each variable, pointing at a file or configuration that holds nothing, so it never falls back to another context. Check how each tool behaves with that before relying on it.

Add other variables (for example `GH_CONFIG_DIR`, `AWS_PROFILE`) only for tools that really switch between accounts.

**Where the new kubeconfig folder goes:** `~/.kube/contexts/`, not `~/.kube/configs/`, because the zsh default already joins everything in `configs/`.

**Public repository:** the script holds the logic only. Context names and file names come from an untracked file, `~/.envmgr-contexts`, one line per context. No key or token is ever written into a profile.

**Clash with sops:** `.zshenv` runs for every new zsh and sets the sops variables again, overriding inherited ones. No profile may use a name that is also in the sops file. The owner checks with `secrets_list`.

## Steps

### 1. Discovery (owner, on each machine)

List the contexts, without sharing key contents:

- `ls ~/.gcp`
- `gcloud config configurations list`
- `kubectl config get-contexts`
- `secrets_list` (names only)

Output: the context names, and which GCP configuration, key file and clusters belong to each.

### 2. Prepare per-context files (owner, once per machine)

- One gcloud configuration per context (`gcloud config configurations create <context>`, then sign in).
- One kubeconfig per context in `~/.kube/contexts/`. `kubectl config view --minify --flatten --context <name>` prints a single context; the output holds credentials, so keep the file private (mode 600) and outside any repository. Keep the original files.

### 3. Scripts in the dotfiles

`scripts/envmgr/profiles.sh` and `profiles.ps1`:

- read `~/.envmgr-contexts` (format: `name|gcloud-config|credentials-path|kubeconfig-path`);
- refuse a line with a missing field, and stop if a named file does not exist;
- run `envmgr set` for the three variables of each context, with paths expanded by the script;
- offer `--dry-run`, which prints the commands;
- never delete a profile or a variable.

Add a commented example `scripts/envmgr/contexts.example` with placeholder names.

### 4. Shell integration in the dotfiles

- zsh: a short function, `ep <context>` running `eval "$(envmgr use <context> --shell zsh)"`, and `epd` for `deactivate`. PowerShell: the same two functions piping to `Invoke-Expression`.
- Starship: show `ENVMGR_PROFILE` with an `env_var` module.
- Remove `switch_gcp_credentials` once `ep` works. Keep `create_gcp_dir_if_not_exists`.

### 5. Prompt hook (only for the tray or `envmgr select`)

`use` needs no hook. If shells should follow one machine-wide selection, add the manual line by hand, guarded, after Starship:

```zsh
(( $+commands[envmgr] )) && eval "$(envmgr hook zsh)"
```

**Do not run `envmgr hook --install` on these machines.** `~/.zshrc` and the PowerShell profile are links into the dotfiles; the command follows the link and writes this machine's absolute envmgr path into a public, shared file.

`powershell/profile.ps1` is linked for PowerShell 7 only. Windows PowerShell 5.1 would need its own profile.

## How to verify

1. Build the profiles with a temporary `ENVMGR_HOME` first, from example contexts.
2. `envmgr list` shows one profile per context; `envmgr profile show <name>` lists the three variables.
3. `ep a`, then `kubectl config get-contexts` and `gcloud config get-value account` show only context `a`; same for `b`.
4. `epd` restores the previous `KUBECONFIG`.
5. A new nested zsh keeps the active context.
6. `git status` and gitleaks in the dotfiles show no name, path with an account in it, or credential.

## Possible envmgr improvements (not required)

- Expanding `~` in values, or a declarative non-secret profile file with import. Either would replace the scripts in step 3.
- `hook --install` warning when the target is a link into a registered dotfiles repository.

## Open decisions (owner)

1. The context names.
2. Whether a new shell should keep seeing all clusters by default (today), or start in a default context.
3. Whether the tray should drive shells (step 5), or `ep` per shell is enough.
