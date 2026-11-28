"""Step C: download each manager's own full index once and compact it.

Writes $PKGMAP_CACHE/index_<manager>.json = {id: {"homepage": [...], ...}} for
debian, ubuntu, arch, aur, brew, cask, scoop. nixpkgs comes from fetch_nix.sh
(run under Linux). Fedora, winget, Chocolatey and Flathub have no single file
we use; lookup.py queries them per id.
"""
import gzip
import io
import json
import lzma
import os
import re
import sys
import tarfile

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402

DEB = {
    "debian": ("https://deb.debian.org/debian/dists/trixie/{c}/binary-amd64/Packages.xz",
               ["main", "contrib", "non-free"]),
    "ubuntu": ("https://archive.ubuntu.com/ubuntu/dists/resolute/{c}/binary-amd64/Packages.xz",
               ["main", "restricted", "universe", "multiverse"]),
}
ARCH = ["https://geo.mirror.pkgbuild.com/core/os/x86_64/core.db",
        "https://geo.mirror.pkgbuild.com/extra/os/x86_64/extra.db"]
AUR = "https://aur.archlinux.org/packages-meta-v1.json.gz"
BREW = {"brew": "https://formulae.brew.sh/api/formula.json",
        "cask": "https://formulae.brew.sh/api/cask.json"}
SCOOP_BUCKETS = {"main": "ScoopInstaller/Main", "extras": "ScoopInstaller/Extras",
                 "versions": "ScoopInstaller/Versions"}


def deb_index(url_t, comps):
    idx = {}
    for c in comps:
        status, raw = common.fetch(url_t.format(c=c), "index", binary=True)
        if status != 200:
            sys.exit(f"failed {url_t.format(c=c)}: {status}")
        text = lzma.decompress(raw).decode("utf-8", "replace")
        for block in text.split("\n\n"):
            f = {}
            for line in block.split("\n"):
                m = re.match(r"^([A-Za-z-]+): (.*)$", line)
                if m:
                    f[m.group(1)] = m.group(2)
            if "Package" not in f:
                continue
            provides = [p.strip().split(" ")[0] for p in f.get("Provides", "").split(",") if p.strip()]
            idx[f["Package"]] = {"homepage": [f.get("Homepage", "")], "source": f.get("Source", f["Package"]).split(" ")[0],
                                 "provides": provides, "component": c}
    return idx


def arch_index():
    idx = {}
    for url in ARCH:
        status, raw = common.fetch(url, "index", binary=True)
        with tarfile.open(fileobj=io.BytesIO(raw), mode="r:*") as tf:
            for m in tf.getmembers():
                if not m.name.endswith("/desc"):
                    continue
                desc = tf.extractfile(m).read().decode("utf-8", "replace")
                fields, key = {}, None
                for line in desc.split("\n"):
                    if line.startswith("%") and line.endswith("%"):
                        key = line.strip("%")
                        fields[key] = []
                    elif line and key:
                        fields[key].append(line)
                name = fields.get("NAME", [""])[0]
                idx[name] = {"homepage": fields.get("URL", [""])[:1], "source": fields.get("BASE", [name])[0],
                             "provides": [re.split(r"[<>=]", p)[0] for p in fields.get("PROVIDES", [])],
                             "repo": url.rsplit("/", 1)[1].split(".")[0]}
    return idx


def aur_index():
    status, raw = common.fetch(AUR, "index", binary=True)
    try:
        data = json.loads(gzip.decompress(raw))
    except OSError:
        data = json.loads(raw)
    return {p["Name"]: {"homepage": [p.get("URL") or ""], "source": p.get("PackageBase", p["Name"]),
                        "votes": p.get("NumVotes", 0), "outofdate": bool(p.get("OutOfDate"))} for p in data}


def brew_index(kind):
    status, body = common.fetch(BREW[kind], "index")
    data = json.loads(body)
    idx = {}
    for f in data:
        name = f["name"] if kind == "brew" else f["token"]
        idx[name] = {"homepage": [f.get("homepage") or ""], "deprecated": bool(f.get("deprecated")),
                     "disabled": bool(f.get("disabled")),
                     "aliases": f.get("aliases", []) + f.get("oldnames", f.get("old_tokens", [])) if kind == "brew"
                     else f.get("old_tokens", [])}
    return idx


def scoop_index():
    idx = {}
    for bucket, repo in SCOOP_BUCKETS.items():
        status, body = common.fetch(f"https://api.github.com/repos/{repo}/git/trees/HEAD?recursive=1", "index")
        tree = json.loads(body)
        if tree.get("truncated"):
            print(f"warning: {repo} tree truncated")
        for t in tree.get("tree", []):
            m = re.match(r"^bucket/([^/]+)\.json$", t["path"])
            if m:
                idx[f"{bucket}/{m.group(1)}"] = {"homepage": None, "repo": repo}
    return idx


def main():
    out = common.cache_dir()
    jobs = {"debian": lambda: deb_index(*DEB["debian"]), "ubuntu": lambda: deb_index(*DEB["ubuntu"]),
            "arch": arch_index, "aur": aur_index, "brew": lambda: brew_index("brew"),
            "cask": lambda: brew_index("cask"), "scoop": scoop_index}
    for name, job in jobs.items():
        idx = job()
        common.write_json(os.path.join(out, f"index_{name}.json"), idx)
        print(f"{name}: {len(idx)} entries")


if __name__ == "__main__":
    main()
