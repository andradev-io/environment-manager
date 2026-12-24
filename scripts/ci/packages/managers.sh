# shellcheck shell=bash
# Per-manager parts of the install checks: what the CI script itself does to
# a throwaway machine (refresh, a package installed "without envmgr" for I4),
# how it takes a package-list snapshot, and which raw query outputs it
# records for the manager package's [verify] items. Sourced by run-job.sh
# after ci_guard. envmgr itself never runs these commands.

# mgr_init MANAGER sets the variables the suite uses:
#   MGR          the pkgfile key (apt, dnf, pacman, nix, brew, choco, scoop, winget, flatpak)
#   MGR_OS       the prefer key of the package file (linux, darwin, windows)
#   MGR_BUILD    which envmgr build to run (envmgr or envmgr-probe)
#   MGR_FLAGS    extra install flags (array)
#   MGR_GHOST    the package-file value of an id that does not exist
mgr_init() {
  MGR=$1
  MGR_FLAGS=()
  MGR_BUILD=envmgr
  MGR_GHOST=envmgr-ci-ghost-pkg
  case "$MGR" in
    apt)
      MGR_OS=linux
      # apt, dnf and pacman run the REAL preflight (apt-cache pkgnames, dnf
      # repoquery, pacman -Si) before any install. These jobs proved it with
      # the probe build, which treats every preflight as proven; since they
      # are proven (2026-11-29) the normal build runs the same preflight and
      # the probe build differs from it only by its warning.
      MGR_BUILD=envmgr-probe
      ;;
    dnf | pacman)
      MGR_OS=linux
      MGR_BUILD=envmgr-probe
      MGR_FLAGS=(--accept-repo-keys)
      ;;
    nix) MGR_OS=linux ;;
    flatpak)
      MGR_OS=linux
      MGR_GHOST=org.envmgr.CiGhost
      ;;
    brew)
      MGR_OS=darwin
      if [ "$(uname -s)" = Linux ]; then MGR_OS=linux; fi
      ;;
    choco)
      MGR_OS=windows
      MGR_FLAGS=(--allow-elevated --accept-agreements)
      ;;
    scoop)
      MGR_OS=windows
      MGR_FLAGS=(--allow-elevated)
      MGR_GHOST='{id: envmgr-ci-ghost-pkg, bucket: main}'
      ;;
    winget)
      MGR_OS=windows
      MGR_FLAGS=(--allow-elevated --accept-agreements)
      MGR_GHOST=Envmgr.CiGhostPackage
      ;;
    *)
      echo "envmgr-ci: unknown manager $MGR" >&2
      exit 2
      ;;
  esac
  case "$MGR_OS" in
    windows) mgr_windows_path ;;
  esac
  if [ "$MGR" = nix ]; then
    PATH=$HOME/.nix-profile/bin:/nix/var/nix/profiles/default/bin:$PATH
  fi
  if [ "$MGR" = brew ] && [ "$MGR_OS" = linux ]; then
    PATH=/home/linuxbrew/.linuxbrew/bin:$PATH
  fi
  export PATH
}

# mgr_bins NAME prints the binaries to look for after NAME is installed
# (the catalog's names for this manager).
mgr_bins() {
  case "$1:$MGR" in
    fd:apt) echo "fdfind fd" ;;
    bat:apt) echo "batcat bat" ;;
    jq:*) echo jq ;;
    ripgrep:*) echo rg ;;
    fd:*) echo fd ;;
    bat:*) echo bat ;;
    wget:*) echo wget ;;
    unzip:*) echo unzip ;;
    *) echo "$1" ;;
  esac
}

# mgr_windows_path adds what installers add to the machine and user PATH
# (a running process does not see it), the scoop shims and winget's links.
mgr_windows_path() {
  local p
  p=$(mgr_ps "[Environment]::GetEnvironmentVariable('Path','Machine') + ';' + [Environment]::GetEnvironmentVariable('Path','User')") || p=
  if [ -n "$p" ]; then
    PATH=$PATH:$(cygpath -u -p "$p")
  fi
  PATH=$PATH:$(cygpath -u "$USERPROFILE")/scoop/shims
  PATH=$PATH:$(cygpath -u "$LOCALAPPDATA")/Microsoft/WinGet/Links
  PATH=$PATH:/c/ProgramData/chocolatey/bin
  if [ "$MGR" = winget ]; then
    # winget's unzip (GnuWin32.UnZip): its installer adds nothing to PATH
    PATH=$PATH:"/c/Program Files (x86)/GnuWin32/bin"
  fi
  export PATH
}

# mgr_ps SCRIPT runs a PowerShell script passed encoded, so that no quote is
# rewritten on the way from Git Bash to powershell.exe.
mgr_ps() {
  local enc
  enc=$(printf '%s' "$1" | iconv -f UTF-8 -t UTF-16LE | base64 -w0)
  powershell -NoProfile -NonInteractive -ExecutionPolicy Bypass -EncodedCommand "$enc" | tr -d '\r'
}

# mgr_prepare: what the CI script (not envmgr) does first.
mgr_prepare() {
  case "$MGR" in
    dnf)
      # envmgr's dnf preflight reads the cache only (--cacheonly); it never
      # refreshes dnf metadata itself.
      dnf -y makecache
      ;;
    pacman)
      # The plan: the CI script updates the image first; envmgr never runs -Syu.
      pacman -Syu --noconfirm
      ;;
    brew)
      # Runner images ship some fixture formulae; remove brew's copies so the
      # install is exercised (a binary from elsewhere still makes it present).
      local f
      for f in jq ripgrep fd bat unzip; do
        if brew list --formula "$f" >/dev/null 2>&1; then
          echo "envmgr-ci: removing runner's brew $f so that it is install-tested" >&2
          brew uninstall --ignore-dependencies "$f" || true
        fi
      done
      ;;
  esac
}

# mgr_snapshot FILE writes the installed package list.
mgr_snapshot() {
  case "$MGR" in
    apt) dpkg-query -W '--showformat=${Package}:${Architecture} ${Version} ${db:Status-Status}\n' | LC_ALL=C sort >"$1" ;;
    dnf) rpm -qa --queryformat '%{NAME}-%{EPOCH}:%{VERSION}-%{RELEASE}.%{ARCH} %{INSTALLTIME}\n' | LC_ALL=C sort >"$1" ;;
    pacman) pacman -Q | LC_ALL=C sort >"$1" ;;
    nix)
      {
        readlink -f "$HOME/.nix-profile" || true
        nix --extra-experimental-features 'nix-command flakes' profile list --json || true
      } >"$1" 2>/dev/null
      ;;
    brew) { brew list --formula --versions; brew list --cask --versions; } 2>/dev/null | LC_ALL=C sort >"$1" ;;
    flatpak) { flatpak list --user --app --columns=application,version; flatpak list --system --app --columns=application,version; } 2>/dev/null >"$1" ;;
    choco) choco list --limit-output 2>/dev/null | tr -d '\r' | LC_ALL=C sort >"$1" ;;
    scoop)
      local root
      root=$(cygpath -u "$USERPROFILE")/scoop/apps
      { [ -d "$root" ] && find "$root" -mindepth 2 -maxdepth 2 -type d ! -name current; } 2>/dev/null | LC_ALL=C sort >"$1" || true
      ;;
    winget)
      # The uninstall registry (what Windows itself lists) and winget's
      # portable packages; `winget list` output varies with its source cache.
      mgr_ps "Get-ItemProperty 'HKLM:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*','HKLM:\\Software\\WOW6432Node\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*','HKCU:\\Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\*' -ErrorAction SilentlyContinue | ForEach-Object { \"\$(\$_.DisplayName)|\$(\$_.DisplayVersion)\" } | Sort-Object" >"$1" || true
      ls -1 "$(cygpath -u "$LOCALAPPDATA")/Microsoft/WinGet/Packages" 2>/dev/null >>"$1" || true
      ;;
  esac
}

# mgr_log FILE writes the count of install records in the manager's own log,
# where it has one that only installs write to.
mgr_log() {
  local n=0 line
  case "$MGR" in
    apt)
      if [ -f /var/log/dpkg.log ]; then
        while IFS= read -r line; do
          case "$line" in *" install "* | *" upgrade "*) n=$((n + 1)) ;; esac
        done </var/log/dpkg.log
      fi
      ;;
    pacman)
      if [ -f /var/log/pacman.log ]; then
        while IFS= read -r line; do
          case "$line" in *"[ALPM] installed "* | *"[ALPM] reinstalled "* | *"[ALPM] upgraded "*) n=$((n + 1)) ;; esac
        done </var/log/pacman.log
      fi
      ;;
    *) n=- ;;
  esac
  echo "$n" >"$1"
}

# mgr_preinstall NAME installs NAME without envmgr (assertion I4).
mgr_preinstall() {
  case "$MGR:$1" in
    apt:wget)
      if ! ls /var/lib/apt/lists/*_Packages* >/dev/null 2>&1; then apt-get update; fi
      DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends wget
      ;;
    dnf:wget) dnf install -y wget2-wget ;;
    pacman:wget) pacman -S --noconfirm --needed wget ;;
    nix:wget)
      # The nixos/nix image already has wget in its default profile: that is
      # "installed without envmgr" too.
      command -v wget >/dev/null 2>&1 || nix --extra-experimental-features 'nix-command flakes' profile install nixpkgs#wget
      ;;
    brew:wget) brew list --formula wget >/dev/null 2>&1 || brew install wget ;;
    choco:wget) choco install wget -y --no-progress ;;
    scoop:wget) mgr_ps "scoop install wget" ;;
    winget:wget) winget install --id JernejSimoncic.Wget --exact --accept-package-agreements --accept-source-agreements --disable-interactivity ;;
    *)
      echo "envmgr-ci: no preinstall for $MGR $1" >&2
      return 1
      ;;
  esac
}

# mgr_record PHASE records raw query outputs (before/after the installs)
# for the manager package's [verify] assumptions (phase 5 plan, 3.2-3.4).
mgr_record() {
  local p=$1 nixc=(nix --extra-experimental-features 'nix-command flakes')
  case "$MGR" in
    apt)
      ci_record "$p-dpkg-query-installed-bash" dpkg-query -W '--showformat=${Package} ${db:Status-Status}\n' -- bash
      ci_record "$p-dpkg-query-jq" dpkg-query -W '--showformat=${Package} ${db:Status-Status}\n' -- jq
      ci_record "$p-dpkg-query-unknown" dpkg-query -W '--showformat=${Package} ${db:Status-Status}\n' -- envmgr-ci-ghost-pkg
      ci_record "$p-dpkg-query-wildcard-name" dpkg-query -W '--showformat=${Package} ${db:Status-Status}\n' -- 'lib*'
      ci_record "$p-apt-cache-pkgnames-jq" apt-cache pkgnames -- jq
      # awk and mail-transport-agent are virtual packages on Debian and Ubuntu.
      ci_record "$p-apt-cache-pkgnames-virtual-awk" apt-cache pkgnames -- awk
      ci_record "$p-apt-cache-pkgnames-virtual-mta" apt-cache pkgnames -- mail-transport-agent
      ci_record "$p-apt-cache-showpkg-virtual-awk" apt-cache showpkg awk
      ci_record "$p-apt-cache-pkgnames-regex-id" apt-cache pkgnames -- c.rl
      ci_record "$p-apt-cache-pkgnames-ghost" apt-cache pkgnames -- envmgr-ci-ghost-pkg
      # What apt-get itself would do with the regex-looking id (simulation
      # only, -s), with and without the Pattern-Only guard of plan 3.4.
      ci_record "$p-apt-get-simulate-regex-id" apt-get -s install c.rl
      ci_record "$p-apt-get-simulate-regex-id-pattern-only" apt-get -s -o APT::Cmd::Pattern-Only=true install c.rl
      ci_record "$p-apt-version" apt-get --version
      ;;
    dnf)
      ci_record "$p-dnf-version" dnf --version
      ci_record "$p-rpm-q-bash" rpm -q --queryformat '%{NAME}\n' -- bash
      ci_record "$p-rpm-q-jq" rpm -q --queryformat '%{NAME}\n' -- jq
      ci_record "$p-rpm-q-provides-wget" rpm -q --queryformat '%{NAME}\n' -- wget
      ci_record "$p-rpm-q-ghost" rpm -q --queryformat '%{NAME}\n' -- envmgr-ci-ghost-pkg
      ci_record "$p-dnf-repoquery-jq" dnf repoquery --quiet --cacheonly --queryformat '%{name}\n' -- jq
      ci_record "$p-dnf-repoquery-provides-wget" dnf repoquery --quiet --cacheonly --queryformat '%{name}\n' -- wget
      ci_record "$p-dnf-repoquery-group-development-tools" dnf repoquery --quiet --cacheonly --queryformat '%{name}\n' -- development-tools
      ci_record "$p-dnf-repoquery-glob" dnf repoquery --quiet --cacheonly --queryformat '%{name}\n' -- 'ripgre?'
      ci_record "$p-dnf-repoquery-ghost" dnf repoquery --quiet --cacheonly --queryformat '%{name}\n' -- envmgr-ci-ghost-pkg
      ci_record "$p-dnf-group-info-development-tools" dnf group info development-tools
      ;;
    pacman)
      ci_record "$p-pacman-version" pacman --version
      ci_record "$p-pacman-Q-bash" pacman -Q -- bash
      ci_record "$p-pacman-Q-jq" pacman -Q -- jq
      ci_record "$p-pacman-Q-provides-sh" pacman -Q -- sh
      ci_record "$p-pacman-Q-ghost" pacman -Q -- envmgr-ci-ghost-pkg
      ci_record "$p-pacman-Si-jq" pacman -Si -- jq
      ci_record "$p-pacman-Si-provides-sh" pacman -Si -- sh
      ci_record "$p-pacman-Si-ghost" pacman -Si -- envmgr-ci-ghost-pkg
      if [ -n "${PACMAN_GROUP:-}" ]; then
        ci_record "$p-pacman-Si-group-$PACMAN_GROUP" pacman -Si -- "$PACMAN_GROUP"
        ci_record "$p-pacman-Sg-group-$PACMAN_GROUP" pacman -Sg -- "$PACMAN_GROUP"
      fi
      ;;
    nix)
      ci_record "$p-nix-version" "${nixc[@]}" --version
      ci_record "$p-nix-profile-list-json" "${nixc[@]}" profile list --json
      ci_record "$p-nix-profile-list" "${nixc[@]}" profile list
      ci_record "$p-nix-profile-path" readlink -f "$HOME/.nix-profile"
      ;;
    brew)
      ci_record "$p-brew-version" brew --version
      ci_record "$p-brew-list-formula-jq" brew list --formula --versions jq
      ci_record "$p-brew-list-formula-ghost" brew list --formula --versions envmgr-ci-ghost-pkg
      ci_record "$p-brew-list-cask-ghost" brew list --cask --versions envmgr-ci-ghost-pkg
      ;;
    flatpak)
      ci_record "$p-flatpak-version" flatpak --version
      ci_record "$p-flatpak-info-user-app" flatpak info --user -- "$FLATPAK_APP"
      ci_record "$p-flatpak-info-ghost" flatpak info -- org.envmgr.CiGhost
      ;;
    choco)
      ci_record "$p-choco-version" choco --version
      ci_record "$p-choco-list-jq" choco list jq --exact --limit-output
      ci_record "$p-choco-list-ghost" choco list envmgr-ci-ghost-pkg --exact --limit-output
      ;;
    scoop)
      ci_record "$p-scoop-apps-layout" find "$(cygpath -u "$USERPROFILE")/scoop/apps" -maxdepth 2
      # How Windows describes each app's "current" link and its manifest.
      ci_record "$p-scoop-current-links" powershell.exe -NoProfile -NonInteractive -Command \
        'Get-ChildItem "$env:USERPROFILE\scoop\apps" -Directory | ForEach-Object { $c = Join-Path $_.FullName "current"; Get-Item -Force -LiteralPath $c -ErrorAction SilentlyContinue | Format-List FullName,Attributes,LinkType,Target | Out-String; "scoop-manifest.json: " + (Test-Path -LiteralPath (Join-Path $c "scoop-manifest.json")); Get-ChildItem -Force -LiteralPath $c -ErrorAction SilentlyContinue | Select-Object Name,Attributes | Format-Table -AutoSize | Out-String }'
      ;;
    winget)
      ci_record "$p-winget-version" winget --version
      ci_record "$p-winget-list-jq" winget list --id jqlang.jq --exact --disable-interactivity --accept-source-agreements
      ci_record "$p-winget-list-ghost" winget list --id Envmgr.CiGhostPackage --exact --disable-interactivity --accept-source-agreements
      ;;
  esac
}
