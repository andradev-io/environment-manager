"""Sandbox for running gopass on Windows. Imported by the win_*.py spike scripts.

Every gopass process gets its own environment: profile, app data, gopass and
GnuPG folders all point into a new temp directory, so the user's real stores,
keys and gpg-agent are not used. GOPASS_HOMEDIR also moves the age agent socket
(gopass 1.17.3, pkg/appdir). The clipboard cannot be redirected, so no spike
may enable clipboard features. Only generated keys and fake secrets are used.
"""
import atexit
import os
import secrets
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

GOPASS = shutil.which("gopass")
if not GOPASS:
    sys.exit("gopass not found on PATH")

# Short names: gpg puts its agent socket under LOCALAPPDATA, and Windows limits socket paths.
SB = Path(tempfile.gettempdir()) / f"gp{secrets.token_hex(2)}"
SB.mkdir()  # fails if it exists, so nothing is ever reused
HOME = SB  # gpg derives the socket folder from the user profile, so keep this path short
ROAMING, LOCAL = SB / "r", SB / "l"
for d in (ROAMING, LOCAL, SB / "gnupg", SB / "tmp"):
    d.mkdir(parents=True)

_DROP = ("GOPASS_", "PASSWORD_STORE_", "GNUPG", "GPG_", "XDG_", "GIT_")
ENV = {k: v for k, v in os.environ.items() if not k.upper().startswith(_DROP)}
ENV.update(
    GOPASS_HOMEDIR=str(HOME), USERPROFILE=str(HOME), HOME=str(HOME),
    HOMEDRIVE=HOME.drive, HOMEPATH=str(HOME)[len(HOME.drive):],
    APPDATA=str(ROAMING), LOCALAPPDATA=str(LOCAL),
    XDG_CONFIG_HOME=str(HOME / ".config"), XDG_DATA_HOME=str(HOME / ".local" / "share"),
    XDG_CACHE_HOME=str(HOME / ".cache"), GNUPGHOME=str(SB / "gnupg"),
    TEMP=str(SB / "tmp"), TMP=str(SB / "tmp"),
    GIT_CONFIG_NOSYSTEM="1", GOPASS_NO_NOTIFY="1", GOPASS_NO_REMINDER="1",
)

ALL_STDERR = []


class Result:
    def __init__(self, rc, out, err, secs):
        self.rc, self.out, self.err, self.secs = rc, out, err, secs


def call(args, extra=None, stdin=None, timeout=30):
    """Run gopass with no console window; on timeout kill its whole process tree."""
    env = dict(ENV, **(extra or {}))
    start = time.monotonic()
    p = subprocess.Popen(
        [GOPASS, *args], env=env, cwd=SB, creationflags=subprocess.CREATE_NO_WINDOW,
        stdin=subprocess.DEVNULL if stdin is None else subprocess.PIPE,
        stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    try:
        out, err = p.communicate(stdin, timeout=timeout)
        rc = p.returncode
    except subprocess.TimeoutExpired:
        subprocess.run(["taskkill", "/T", "/F", "/PID", str(p.pid)], capture_output=True)
        try:
            out, err = p.communicate(timeout=10)
        except subprocess.TimeoutExpired:
            out, err = b"", b"(pipes still held after killing the process tree)"
        rc = "TIMEOUT"
    ALL_STDERR.append(err)
    return Result(rc, out, err, time.monotonic() - start)


def run(*args, extra=None, timeout=30, label_env=True):
    """call() and print the result the way the Linux scripts do."""
    r = call(list(args), extra=extra, timeout=timeout)
    shown = " ".join(f"{k}={v}" for k, v in (extra or {}).items()) if label_env else ""
    print(f"$ {shown + ' ' if shown else ''}gopass {' '.join(args)}")
    print(f"   rc={r.rc} time={r.secs:.1f}s stdout={clean(r.out, 700)!r}")
    if r.err.strip():
        print(f"   stderr={' '.join(clean(r.err, 300).split())}")
    return r


def clean(data, limit):
    text = data.decode("utf-8", "replace").replace(str(SB), "<sandbox>").replace(SB.as_posix(), "<sandbox>")
    return text[:limit]


def path_without_gpg():
    """PATH minus every folder holding a gpg (Gpg4win, or Git's when run from Git Bash)."""
    entries = (ENV.get("PATH") or ENV.get("Path") or "").split(os.pathsep)
    return os.pathsep.join(
        e for e in entries
        if e and not any(os.path.isfile(os.path.join(e, exe)) for exe in ("gpg.exe", "gpg2.exe")))


def guard():
    """Abort unless a setting gopass writes lands in the sandbox's config file.

    The reported store path cannot be used: it is printed as "~/...", whatever
    "~" currently means.
    """
    r = call(["config", "core.autopush", "false"])
    config = HOME / ".config" / "gopass" / "config"
    if r.rc != 0 or not config.is_file() or "autopush" not in config.read_text(encoding="utf-8"):
        sys.exit(f"ABORT: gopass did not write its config inside the sandbox (rc={r.rc})")
    print("guard ok: gopass writes its config inside the sandbox")


def cleanup():
    call(["age", "agent", "stop"], timeout=10)
    for attempt in range(5):
        shutil.rmtree(SB, ignore_errors=True)
        if not SB.exists():
            return
        time.sleep(1)
    print(f"WARNING: could not remove {SB}")


atexit.register(cleanup)
sys.stdout.reconfigure(encoding="utf-8", errors="replace")
