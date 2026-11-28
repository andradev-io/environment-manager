"""Two Windows questions:

1. When only gopass is killed on timeout (what Go's exec does by default), does
   the pinentry it started survive, and does it keep gopass's output pipes open?
2. Without Gpg4win, what does the gpg backend do, with and without the MSYS gpg
   that ships with Git for Windows?

    python -B .claude/tools/spikes/gopass/win_kill_and_gpg.py
"""
import os
import subprocess
import threading
import time
from pathlib import Path

import win_sandbox as w

PASS = "spike-age-passphrase"
OK = {"GOPASS_AGE_PASSWORD": PASS}


def pings():
    r = subprocess.run(["tasklist", "/FI", "IMAGENAME eq ping.exe", "/FO", "CSV", "/NH"], capture_output=True, text=True)
    return {line.split('","')[1] for line in r.stdout.splitlines() if line.lower().startswith('"ping')}


w.guard()
recipient = w.call(["age", "identities", "keygen"], extra=OK).out.split()
recipient = next(t for t in recipient if t.startswith(b"age1")).decode()
w.call(["init", "--crypto", "age", "--storage", "fs", recipient], extra=OK, timeout=60)
w.call(["insert", "-m", "-f", "--", "a/b"], extra=OK, stdin=b"fake-secret\n")

print("== kill only gopass while its pinentry waits")
(w.HOME / ".gnupg").mkdir()
fake = w.SB / "fake-gui-pinentry.cmd"
fake.write_text("@echo off\r\nping -n 45 127.0.0.1 >nul\r\n", encoding="ascii")
(w.HOME / ".gnupg" / "gpg-agent.conf").write_text(f"pinentry-program {fake}\n", encoding="ascii")
before = pings()
p = subprocess.Popen([w.GOPASS, "show", "--nosync", "-o", "--", "a/b"], env=w.ENV, cwd=w.SB,
                     creationflags=subprocess.CREATE_NO_WINDOW, stdin=subprocess.DEVNULL,
                     stdout=subprocess.PIPE, stderr=subprocess.PIPE)
time.sleep(5)
mine = pings() - before
p.kill()
p.wait(timeout=10)
closed = {}


def drain(name, stream):
    stream.read()
    closed[name] = True


start = time.monotonic()
threads = [threading.Thread(target=drain, args=(n, s), daemon=True) for n, s in (("stdout", p.stdout), ("stderr", p.stderr))]
for t in threads:
    t.start()
for t in threads:
    t.join(timeout=8)
alive = mine & pings()
print(f"   pinentry children started: {len(mine)}; still running after killing gopass only: {len(alive)}")
print(f"   stdout closed: {closed.get('stdout', False)}; stderr closed: {closed.get('stderr', False)} "
      f"(waited {time.monotonic() - start:.1f}s)")
for pid in alive:
    subprocess.run(["taskkill", "/F", "/PID", pid], capture_output=True)

print("== gpg backend with no gpg on PATH (as without Gpg4win)")
bare = w.path_without_gpg()
w.ENV.pop("Path", None)
w.ENV["PATH"] = bare
w.run("init", "--crypto", "gpgcli", "--storage", "fs", "--store", "g", "--path", str(w.SB / "gpgstore"),
      "nobody@example.invalid", timeout=40)

usr = Path(os.environ["ProgramFiles"]) / "Git" / "usr" / "bin"
if not (usr / "gpg.exe").is_file():
    raise SystemExit("no Git gpg found")


def msys(path):
    p = Path(path).resolve()
    return "/" + p.drive[0].lower() + p.as_posix()[2:]


gpg_env = dict(w.ENV, GNUPGHOME=msys(w.SB / "gnupg"), HOME=msys(w.HOME),
               PATH=str(usr) + os.pathsep + w.ENV.get("PATH", w.ENV.get("Path", "")))
gpg_env.pop("Path", None)


def tool(name, *args, timeout=60):
    return subprocess.run([str(usr / name), *args], env=gpg_env, cwd=w.SB, capture_output=True, timeout=timeout,
                          creationflags=subprocess.CREATE_NO_WINDOW, stdin=subprocess.DEVNULL)


# Abort before gpg creates anything unless its folder and sockets are the sandbox's.
dirs = dict(line.split(":", 1) for line in tool("gpgconf.exe", "--list-dirs").stdout.decode().splitlines() if ":" in line)
for key in ("homedir", "agent-socket"):
    if w.SB.name not in dirs.get(key, ""):
        raise SystemExit(f"ABORT: Git gpg {key} is outside the sandbox")
print("   Git gpg homedir and agent socket are inside the sandbox")
try:
    r = tool("gpg.exe", "--batch", "--pinentry-mode", "loopback", "--passphrase", "", "--quick-gen-key",
             "spike <spike@example.invalid>", "default", "default", "never")
    listing = tool("gpg.exe", "--list-keys", "--with-colons").stdout.decode()
    fpr = next((line.split(":")[9] for line in listing.splitlines() if line.startswith("fpr")), "")
    print(f"   Git gpg key generation rc={r.returncode}, key listed: {bool(fpr)}")
    extra = {"PATH": gpg_env["PATH"], "GNUPGHOME": gpg_env["GNUPGHOME"], "HOME": gpg_env["HOME"]}
    w.ENV.pop("Path", None)
    if fpr:
        w.run("init", "--crypto", "gpgcli", "--storage", "fs", "--store", "g2", "--path", str(w.SB / "gpgstore2"),
              fpr, extra=extra, timeout=60, label_env=False)
        r = w.call(["insert", "-m", "-f", "--", "g2/x"], extra=extra, stdin=b"fake-gpg-pw\n", timeout=40)
        print(f"   insert rc={r.rc} {w.clean(r.err, 200)!r}")
        w.run("show", "--nosync", "--nofuzzysearch", "-o", "--", "g2/x", extra=extra, timeout=40, label_env=False)
finally:
    tool("gpgconf.exe", "--kill", "all", timeout=20)
