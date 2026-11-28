"""Step A/B: map each plain package name to a Repology project.

S1: GET /api/v1/project/<name>.
S2 (only when S1 is empty): /tools/project-by, asking which project holds a
package literally named <name> in a few pivot repositories.

Writes $PKGMAP_CACHE/repology.json: {name: {"project", "strategy", "packages"}}.
Requests are cached and spaced >= 1.5 s (Repology allows 1 request/second).
"""
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import common  # noqa: E402

API = "https://repology.org/api/v1/project/"
PIVOTS = [("arch", "binname"), ("homebrew", "srcname"), ("nix_unstable", "srcname"),
          ("debian_13", "binname"), ("fedora_45", "binname")]


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def project_by(repo, name_type, name):
    """Return the project name a repository package belongs to, or None."""
    q = urllib.parse.urlencode({"repo": repo, "name_type": name_type,
                                "target_page": "api_v1_project", "name": name})
    url = "https://repology.org/tools/project-by?" + q
    p = common.cache_path(url, "repology")
    if os.path.exists(p):
        with open(p, encoding="utf-8") as f:
            v = f.read().strip()
        return v or None
    time.sleep(1.5)
    opener = urllib.request.build_opener(NoRedirect)
    req = urllib.request.Request(url, headers={"User-Agent": common.UA})
    target = ""
    try:
        opener.open(req, timeout=60)
    except urllib.error.HTTPError as e:
        loc = e.headers.get("Location", "")
        if e.code in (301, 302, 303, 307, 308) and "/api/v1/project/" in loc:
            target = urllib.parse.unquote(loc.rsplit("/api/v1/project/", 1)[1]).strip("/")
    with open(p, "w", encoding="utf-8") as f:
        f.write(target)
    return target or None


def get_project(name):
    status, data = common.fetch_json(API + urllib.parse.quote(name, safe=""), "repology")
    return data if status == 200 and data else []


def main():
    out = {}
    for pkg in common.load_packages()["packages"]:
        name = pkg["name"]
        pk = get_project(name)
        entry = {"project": name if pk else None, "strategy": "S1" if pk else None, "packages": pk}
        if not pk:
            for repo, nt in PIVOTS:
                proj = project_by(repo, nt, name)
                if proj:
                    entry = {"project": proj, "strategy": f"S2:{repo}", "packages": get_project(proj)}
                    break
        out[name] = entry
        print(f"{name:10} -> {entry['project']} ({entry['strategy']}, {len(entry['packages'])} pkgs)")
    common.write_json(os.path.join(common.cache_dir(), "repology.json"), out)


if __name__ == "__main__":
    main()
