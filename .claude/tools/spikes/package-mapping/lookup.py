"""Look an install id up in a manager's own index (ground-truth side).

info(manager, id) -> None when the id does not exist there, else a dict with
"homepage" (list of URLs) and manager-specific extras. Full indexes come from
fetch_indexes.py / fetch_nix.sh; Fedora, winget, Chocolatey, Scoop manifests
and Flathub are queried per id (cached).
"""
import json
import os
import re
import subprocess
import sys
import urllib.parse

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402

_idx = {}


def _index(name):
    if name not in _idx:
        if name == "nix":
            d = {}
            with open(os.path.join(common.cache_dir(), "nix_index.tsv"), encoding="utf-8") as f:
                for line in f:
                    attr, pname, hp = (line.rstrip("\n").split("\t") + ["", ""])[:3]
                    d[attr] = {"homepage": hp.split(" ") if hp else [], "pname": pname}
            _idx[name] = d
        else:
            _idx[name] = common.read_json(os.path.join(common.cache_dir(), f"index_{name}.json"))
    return _idx[name]


def index(name):
    return _index(name)


def fedora(pid):
    status, d = common.fetch_json("https://mdapi.fedoraproject.org/f45/pkg/" + urllib.parse.quote(pid), "fedora")
    if status != 200 or not d or "basename" not in d:
        return None
    return {"homepage": [d.get("url") or ""], "source": d.get("basename"),
            "provides": [p["name"] for p in d.get("provides", [])]}


def choco(pid):
    # Chocolatey ids are case-insensitive (Repology reports e.g. "Wget").
    q = "Packages()?$filter=" + urllib.parse.quote(f"tolower(Id) eq '{pid.lower()}' and IsLatestVersion")
    status, body = common.fetch("https://community.chocolatey.org/api/v2/" + q, "choco")
    if status != 200 or "<entry>" not in body:
        return None
    def field(n):
        m = re.search(rf"<d:{n}>(.*?)</d:{n}>", body, re.S)
        return m.group(1).strip() if m else ""
    m = re.search(r"Packages\(Id='([^']+)'", body)
    return {"homepage": [field("ProjectUrl"), field("ProjectSourceUrl")], "title": field("Title"),
            "real_id": m.group(1) if m else pid}


def scoop(pid):
    if pid not in _index("scoop"):
        return None
    bucket, name = pid.split("/", 1)
    repo = _index("scoop")[pid]["repo"]
    status, d = common.fetch_json(f"https://raw.githubusercontent.com/{repo}/HEAD/bucket/{name}.json", "scoop")
    if status != 200 or not d:
        return {"homepage": []}
    return {"homepage": [d.get("homepage") or ""], "description": d.get("description", "")}


def winget(pid):
    p = common.cache_path("winget-show:" + pid, "winget")
    if os.path.exists(p):
        with open(p, encoding="utf-8") as f:
            out = f.read()
    else:
        r = subprocess.run(["winget", "show", "--id", pid, "--exact", "--source", "winget",
                            "--disable-interactivity"], capture_output=True, text=True, encoding="utf-8",
                           errors="replace", timeout=180)
        out = r.stdout
        with open(p, "w", encoding="utf-8") as f:
            f.write(out)
    m = re.search(r"^Found .*\[([^\]]+)\]", out, re.M)
    if not m:
        return None
    hp = re.findall(r"^(?:Homepage|Publisher Url): (\S+)", out, re.M)
    return {"homepage": hp, "real_id": m.group(1)}


def winget_search_first(name):
    """Id of the first row `winget search <name>` prints (read-only, winget source)."""
    p = common.cache_path("winget-search:" + name, "winget")
    if os.path.exists(p):
        with open(p, encoding="utf-8") as f:
            out = f.read()
    else:
        r = subprocess.run(["winget", "search", name, "--source", "winget", "--disable-interactivity",
                            "--count", "15"], capture_output=True, text=True, encoding="utf-8",
                           errors="replace", timeout=180)
        out = r.stdout
        with open(p, "w", encoding="utf-8") as f:
            f.write(out)
    lines = [ln for ln in out.splitlines() if ln.strip()]
    hdr = next((i for i, ln in enumerate(lines) if ln.startswith("Name") and " Id " in ln), None)
    if hdr is None or hdr + 2 >= len(lines):
        return None
    h = lines[hdr]
    s, e = h.index(" Id ") + 1, h.index(" Version")
    return lines[hdr + 2][s:e].strip() or None


def flatpak(pid):
    status, d = common.fetch_json("https://flathub.org/api/v2/appstream/" + urllib.parse.quote(pid), "flathub")
    if status != 200 or not d:
        return None
    urls = d.get("urls") or {}
    return {"homepage": [u for u in [urls.get("homepage"), urls.get("vcs_browser")] if u], "name": d.get("name")}


def info(manager, pid):
    if manager in ("debian", "ubuntu", "arch", "aur", "brew", "cask", "nix"):
        e = _index(manager).get(pid)
        if e is None and manager in ("brew", "cask"):
            for k, v in _index(manager).items():
                if pid in v.get("aliases", []):
                    return dict(v, real_id=k)
        return e
    return {"fedora": fedora, "choco": choco, "scoop": scoop, "winget": winget, "flatpak": flatpak}[manager](pid)


if __name__ == "__main__":
    print(json.dumps(info(sys.argv[1], sys.argv[2]), indent=1))
