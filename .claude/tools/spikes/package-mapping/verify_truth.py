"""Step C review aid: check the hand-entered truth against each manager's index.

Prints, per (package, manager):
  MISSING  a truth id that the manager's index does not have
  NOHP     a truth id whose homepage does not match the canonical URLs (look at it)
  EXTRA    an index entry not in truth that has the plain name, the binary
           name, or (full indexes only) a homepage matching the canonical URLs
Nothing here decides correctness: it lists what a person should look at.
"""
import os
import re
import subprocess
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402
import lookup  # noqa: E402

FULL = ["debian", "ubuntu", "arch", "aur", "nix", "brew", "cask"]
NOISE = re.compile(r"(-doc|-docs|-dev|-devel|-dbg|-dbgsym|-data|-common|-tests?|-examples|-git|-bin|-nightly)$|^lib|"
                   r"Packages\.|^vscode-extensions\.|^vimPlugins\.|^tmuxPlugins\.|^kdePackages\..*-|^emacsPackages\.")


_keys = {}


def url_keys(mgr):
    if mgr not in _keys:
        _keys[mgr] = {k: {common.url_key(u) for u in (v.get("homepage") or []) if u}
                      for k, v in lookup.index(mgr).items()}
    return _keys[mgr]


def winget_search(name):
    p = common.cache_path("winget-search:" + name, "winget")
    if os.path.exists(p):
        with open(p, encoding="utf-8") as f:
            return f.read()
    r = subprocess.run(["winget", "search", name, "--source", "winget", "--disable-interactivity", "--count", "15"],
                       capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=180)
    with open(p, "w", encoding="utf-8") as f:
        f.write(r.stdout)
    return r.stdout


def main():
    data = common.load_packages()
    only = set(sys.argv[1:])
    for pkg in data["packages"]:
        if only and pkg["name"] not in only:
            continue
        canon = pkg["canonical"]
        names = {pkg["name"], pkg.get("binary") or pkg["name"]}
        for mgr, ids in pkg["truth"].items():
            for pid in ids:
                inf = lookup.info(mgr, pid)
                if inf is None:
                    print(f"MISSING {pkg['name']:9} {mgr:7} {pid}")
                elif not common.urls_match(inf.get("homepage") or [], canon):
                    print(f"NOHP    {pkg['name']:9} {mgr:7} {pid:28} {inf.get('homepage')}")
            extra = set()
            if mgr in FULL:
                ck = {common.url_key(u) for u in canon}
                for k, keys in url_keys(mgr).items():
                    if k in ids or NOISE.search(k):
                        continue
                    if k in names or keys & ck:
                        extra.add(k)
            elif mgr == "scoop":
                for k in lookup.index("scoop"):
                    if k.split("/", 1)[1] in names and k not in ids:
                        extra.add(k)
            elif mgr in ("fedora", "choco"):
                for n in names:
                    if n not in ids and lookup.info(mgr, n):
                        extra.add(n)
            for k in sorted(extra)[:12]:
                inf = lookup.info(mgr, k) or {}
                print(f"EXTRA   {pkg['name']:9} {mgr:7} {k:28} {(inf.get('homepage') or [''])[:1]}")
        if "winget" in pkg["truth"]:
            out = winget_search(pkg["name"])
            ids = re.findall(r"\s([A-Za-z0-9][\w.+-]*\.[\w.+-]+)\s+\S+\s", out)
            print(f"WGSRCH  {pkg['name']:9} {' '.join(ids[:12])}")


if __name__ == "__main__":
    main()
