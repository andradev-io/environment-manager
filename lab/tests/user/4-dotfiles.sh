# Section 4: dotfiles, packages (reports only), hook, follow, wizard report. In a temporary HOME.
export HOME=$(mktemp -d)
export ENVMGR_HOME=$HOME/envmgr
repo=$HOME/repo.git
git clone -q --bare /home/dev/lab/dotfiles.git "$repo"

t_link() {
  echo mine >"$HOME/.bash_aliases"
  envmgr dotfiles clone "$repo" "$HOME/dotfiles" --link --yes
  envmgr dotfiles status --check
  [ -L "$HOME/.bash_aliases" ]
  eq "$(cat "$HOME"/.bash_aliases.envmgr-bak-*)" mine
}
t_unlink() {
  envmgr dotfiles unlink --dry-run
  [ -L "$HOME/.bash_aliases" ]
  envmgr dotfiles unlink
  eq "$(cat "$HOME/.bash_aliases")" mine
  envmgr dotfiles link
  [ -L "$HOME/.bash_aliases" ]
}
t_pull() {
  work=$(mktemp -d)
  git clone -q "$repo" "$work"
  echo "alias pulled=true" >>"$work/bash_aliases"
  git -C "$work" -c user.name=lab -c user.email=lab@example.invalid commit -qam change
  git -C "$work" push -q
  envmgr dotfiles pull --yes
  has "$(cat "$HOME/.bash_aliases")" pulled
}
t_reports() {
  has "$(envmgr packages search ripgrep)" ripgrep
  has "$(envmgr packages plan)" jq
  envmgr packages check
  envmgr packages plan --target linux/amd64:ubuntu:26.04 >/dev/null
}
t_plan_only() {
  before=$(dpkg -l | md5sum)
  envmgr packages install --group base --plan
  eq "$(dpkg -l | md5sum)" "$before"
}
t_hook() {
  envmgr set dev MY_API_URL https://dev.lab
  envmgr set test1 MY_API_URL https://t1.lab
  echo '# original' >"$HOME/.bashrc"
  envmgr hook bash --install
  envmgr hook bash --install
  eq "$(grep -c 'envmgr hook' "$HOME/.bashrc")" "$(grep -c 'envmgr hook' <(envmgr hook bash --install --dry-run 2>&1; cat "$HOME/.bashrc"))"
  envmgr select dev
  out=$(printf '%s\n' 'echo "got=$MY_API_URL"' exit | bash --rcfile "$HOME/.bashrc" -i 2>&1)
  has "$out" "got=https://dev.lab"
}
t_pin() {
  envmgr select dev
  eval "$(envmgr use test1 --shell bash)"
  eval "$(envmgr sync --shell bash)"
  eq "$MY_API_URL" https://t1.lab
  eval "$(envmgr follow --shell bash)"
  eq "$MY_API_URL" https://dev.lab
  envmgr select --none
  eval "$(envmgr sync --shell bash)"
  eq "${MY_API_URL:-unset}" unset
}
t_unhook() {
  envmgr hook bash --uninstall
  eq "$(sed '/^$/d' "$HOME/.bashrc")" "# original"
}
files() { find "$HOME" -not -path '*/.cache*' "$@" | sort; }
t_setup_plan() {
  before=$(files -not -path '*gopass*' -not -path "$HOME/.config" -not -path "$HOME/.local*")
  envmgr setup --plan >/dev/null
  eq "$(files -not -path '*gopass*' -not -path "$HOME/.config" -not -path "$HOME/.local*")" "$before"
}
t_setup_plan_gopass() {
  rm -rf "$HOME/.config/gopass" "$HOME/.local/share/gopass"
  envmgr setup --plan >/dev/null
  [ ! -e "$HOME/.config/gopass" ] && [ ! -e "$HOME/.local/share/gopass" ]
}

t 4.1 t_link "dotfiles clone --link backs up and links"
t 4.2 t_unlink "unlink restores, link again"
t 4.3 t_pull "pull brings a new commit"
t 4.4 t_reports "packages search, plan, check"
t 4.5 t_plan_only "install --plan installs nothing"
if [ "${LAB_TEST_PACKAGES:-0}" = 1 ]; then
  t_install() {
    envmgr packages install --group base --yes
    command -v jq rg
  }
  t 4.6 t_install "packages install"
else
  skip 4.6 "packages install: real installs are for CI and throwaway runs (--packages)"
fi
t 4.7 t_hook "hook installs once and a new shell follows the selection"
t 4.8 t_pin "a pinned shell ignores the selection until follow"
t 4.9 t_unhook "hook uninstall restores the profile file"
t 4.10 t_setup_plan "setup --plan writes nothing of its own"
t 4.10g t_setup_plan_gopass "setup --plan leaves no gopass folders behind"
skip 4.11 "guided setup wizard: needs a person"
skip 4.12 "TUI: needs a person"
