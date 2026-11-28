"""Shared helpers for the package-mapping spike (stdlib only).

Every network read goes through fetch(): it caches the raw body under the
cache directory (PKGMAP_CACHE, never inside the repo), sends a descriptive
User-Agent and waits between requests to the same host.
"""
import gzip
import hashlib
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
UA = "envmgr-mapping-spike (+https://github.com/andradev-io/environment-manager)"

# Seconds between two requests to the same host. Repology asks for at most
# 1 request/second; everything else gets the same courtesy or more.
MIN_INTERVAL = {
    "repology.org": 1.5,
    "community.chocolatey.org": 2.0,
    "aur.archlinux.org": 1.5,
    "archlinux.org": 1.0,
    "mdapi.fedoraproject.org": 1.0,
    "raw.githubusercontent.com": 0.5,
    "flathub.org": 1.0,
}
DEFAULT_INTERVAL = 1.0
_last = {}


def cache_dir():
    d = os.environ.get("PKGMAP_CACHE")
    if not d:
        sys.exit("set PKGMAP_CACHE to a directory outside the repo (raw responses are cached there)")
    os.makedirs(d, exist_ok=True)
    return d


def cache_path(url, sub="http"):
    h = hashlib.sha256(url.encode()).hexdigest()[:24]
    safe = re.sub(r"[^A-Za-z0-9._-]+", "_", url.split("://", 1)[-1])[:80]
    d = os.path.join(cache_dir(), sub)
    os.makedirs(d, exist_ok=True)
    return os.path.join(d, f"{safe}.{h}")


def fetch(url, sub="http", binary=False, refresh=False):
    """Return (status, body) for url, from cache when present.

    404 responses are cached too, so a rerun does not re-query a miss.
    """
    p = cache_path(url, sub)
    meta = p + ".status"
    if not refresh and os.path.exists(p) and os.path.exists(meta):
        with open(meta) as f:
            status = int(f.read().strip())
        with open(p, "rb") as f:
            data = f.read()
        return status, data if binary else data.decode("utf-8", "replace")
    host = urllib.parse.urlparse(url).hostname or ""
    wait = MIN_INTERVAL.get(host, DEFAULT_INTERVAL) - (time.time() - _last.get(host, 0))
    if wait > 0:
        time.sleep(wait)
    req = urllib.request.Request(url, headers={"User-Agent": UA, "Accept-Encoding": "gzip"})
    status, data = 0, b""
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=120) as r:
                status = r.status
                data = r.read()
                if r.headers.get("Content-Encoding") == "gzip":
                    data = gzip.decompress(data)
            break
        except urllib.error.HTTPError as e:
            status = e.code
            data = e.read() or b""
            if e.headers.get("Content-Encoding") == "gzip" and data:
                try:
                    data = gzip.decompress(data)
                except OSError:
                    pass
            if status in (429, 500, 502, 503, 504):
                time.sleep(10 * (attempt + 1))
                continue
            break
        except urllib.error.URLError:
            time.sleep(5 * (attempt + 1))
    _last[host] = time.time()
    if status in (200, 400, 404, 410):  # mdapi answers 400 for an unknown package
        with open(p, "wb") as f:
            f.write(data)
        with open(meta, "w") as f:
            f.write(str(status))
    return status, data if binary else data.decode("utf-8", "replace")


def fetch_json(url, sub="http"):
    status, body = fetch(url, sub)
    if status != 200:
        return status, None
    try:
        return status, json.loads(body)
    except json.JSONDecodeError:
        return status, None


def load_packages():
    with open(os.path.join(HERE, "packages.json"), encoding="utf-8") as f:
        return json.load(f)


def write_json(path, obj):
    with open(path, "w", encoding="utf-8", newline="\n") as f:
        json.dump(obj, f, indent=1, sort_keys=True, ensure_ascii=False)
        f.write("\n")


def read_json(path):
    with open(path, encoding="utf-8") as f:
        return json.load(f)


# ---- URL comparison used by the homepage heuristic -------------------------

_GH = re.compile(r"^(?:github\.com|gitlab\.com|codeberg\.org|invent\.kde\.org|gitlab\.freedesktop\.org|git\.sr\.ht)/([^/]+)/([^/#?]+)")


def norm_url(u):
    if not u:
        return ""
    u = u.strip().lower()
    u = re.sub(r"^[a-z+]+://", "", u)
    u = re.sub(r"^www\.", "", u)
    u = u.split("#", 1)[0].split("?", 1)[0]
    u = re.sub(r"\.git$", "", u.rstrip("/"))
    return u.rstrip("/")


_SHARED = ("kde.org", "gitbook.io", "readthedocs.io", "gitlab.io", "google.com", "microsoft.com",
           "mozilla.org", "mozilla.com", "apache.org", "freedesktop.org", "gnome.org", "hashicorp.com")
_LOCALE = re.compile(r"^[a-z]{2}(-[a-z]{2})?$")


def url_key(u):
    """Comparable key: forge owner/repo for code forges, project name on shared
    hosts (SourceForge, GNU, KDE, ...), else the registrable domain."""
    n = norm_url(u)
    m = _GH.match(n)
    if m:
        return ("forge", m.group(0).split("/")[0], m.group(1), m.group(2))
    host, _, path = n.partition("/")
    segs = [s for s in path.split("/") if s and not _LOCALE.match(s)]
    # github pages (owner.github.io/repo) -> forge key of that repo
    gm = re.match(r"^([^.]+)\.github\.io(?:/([^/]+))?", n)
    if gm:
        return ("forge", "github.com", gm.group(1), gm.group(2) or gm.group(1) + ".github.io")
    sf = re.match(r"^(?:sourceforge\.net/(?:projects|p)/([^/]+)|([^.]+)\.(?:sourceforge|sf)\.net)", n)
    if sf:
        return ("sf", sf.group(1) or sf.group(2))
    if host == "gnu.org" and len(segs) >= 2 and segs[0] == "software":
        return ("gnu", segs[1])
    if any(host == d or host.endswith("." + d) for d in _SHARED):
        return ("host", host, segs[0] if segs else "")
    parts = host.split(".")
    if len(parts) > 2 and parts[-2] in ("co", "com", "org", "net") and len(parts[-1]) == 2:
        host = ".".join(parts[-3:])
    elif len(parts) > 2:
        host = ".".join(parts[-2:])
    return ("host", host)


def urls_match(candidate_urls, canonical_urls):
    cands = {url_key(u) for u in candidate_urls if u}
    canon = {url_key(u) for u in canonical_urls if u}
    return bool(cands & canon)


# Package-registry pages say nothing about which upstream a package is.
_REGISTRY = re.compile(r"^(crates\.io|pypi\.org|pypi\.python\.org|npmjs\.com|pkg\.go\.dev|rubygems\.org|"
                       r"metacpan\.org|hackage\.haskell\.org|packagist\.org|nuget\.org)(/|$)")


def homepage_state(candidate_urls, canonical_urls):
    """'match', 'mismatch', or 'unknown' (no homepage, or only a registry page)."""
    urls = [u for u in candidate_urls if u]
    if urls_match(urls, canonical_urls):
        return "match"
    if not urls or all(_REGISTRY.match(norm_url(u)) for u in urls):
        return "unknown"
    return "mismatch"
