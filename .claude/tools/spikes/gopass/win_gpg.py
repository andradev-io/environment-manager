"""gopass on Windows with Gpg4win: never-prompt behaviour, a busy gpg-agent,
and what survives when a call is killed. Needs Gpg4win and Go.

    python -B .claude/tools/spikes/gopass/win_gpg.py

gpg-agent is pointed at a fake pinentry before any key exists, so no real
passphrase window can appear. Not covered: the real Gpg4win pinentry window and
a real terminal.
"""
import os
import subprocess
import time
from pathlib import Path

import win_sandbox as w

GPGDIR = Path(os.environ["ProgramFiles"]) / "GnuPG" / "bin"
PASS = "spike-gpg-passphrase"
NEVER = {"GOPASS_GPG_OPTS": "--pinentry-mode=error"}
SHOW = ["show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "-o", "--", "a/b"]

FAKE_PINENTRY = r'''package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Speaks enough of the pinentry protocol. With a file "answer" next to the
// program it types that passphrase; without it, it waits like an ignored dialog.
func main() {
	self, _ := os.Executable()
	dir := filepath.Dir(self)
	note := func(s string) {
		f, _ := os.OpenFile(filepath.Join(dir, "pinentry.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, s)
		f.Close()
	}
	note("started")
	fmt.Println("OK ready")
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		switch cmd := strings.ToUpper(strings.SplitN(in.Text(), " ", 2)[0]); cmd {
		case "GETPIN", "CONFIRM", "MESSAGE":
			note(cmd)
			answer, err := os.ReadFile(filepath.Join(dir, "answer"))
			if err != nil {
				time.Sleep(3 * time.Minute)
				return
			}
			fmt.Printf("D %s\nOK\n", strings.TrimSpace(string(answer)))
		case "BYE":
			fmt.Println("OK")
			return
		default:
			fmt.Println("OK")
		}
	}
}
'''

fake_dir = w.SB / "fakepin"
fake_dir.mkdir()
(fake_dir / "main.go").write_text(FAKE_PINENTRY, encoding="utf-8")
fake_exe = fake_dir / "fake-pinentry.exe"
build_env = dict(os.environ, GOFLAGS="", GOTOOLCHAIN="local", GO111MODULE="off")
subprocess.run(["go", "build", "-o", str(fake_exe), "main.go"], cwd=fake_dir, env=build_env, check=True, timeout=180)
log, answer = fake_dir / "pinentry.log", fake_dir / "answer"

inherited = w.ENV.get("PATH") or w.ENV.get("Path")
without_gpg = w.path_without_gpg()
w.ENV.pop("Path", None)
w.ENV["PATH"] = str(GPGDIR) + os.pathsep + inherited
homes = [w.SB / "gnupg"]


def tool(name, *args, home=None, timeout=60, stdin=None):
    env = dict(w.ENV, GNUPGHOME=str(home or homes[0]))
    return subprocess.run([str(GPGDIR / name), *args], env=env, cwd=w.SB, capture_output=True, timeout=timeout,
                          input=stdin, stdin=subprocess.DEVNULL if stdin is None else None,
                          creationflags=subprocess.CREATE_NO_WINDOW)


def sandbox_processes():
    """Processes started from or pointed at this sandbox: {pid: name}."""
    query = ("Get-CimInstance Win32_Process | Where-Object { ($_.CommandLine -like '*%s*' -or "
             "$_.ExecutablePath -like '*%s*') -and $_.Name -notmatch 'powershell|python' } | "
             "ForEach-Object { '{0} {1}' -f $_.ProcessId, $_.Name }") % (w.SB, w.SB)
    r = subprocess.run(["powershell", "-NoProfile", "-Command", query], capture_output=True, text=True, timeout=60)
    return {line.split()[0]: line.split()[1].lower() for line in r.stdout.splitlines() if line.strip()}


def survivors():
    names = sorted(sandbox_processes().values())
    return ", ".join(names) if names else "none"


def stop_all():
    for home in homes:
        tool("gpgconf.exe", "--kill", "all", home=home, timeout=30)
    time.sleep(1)
    for pid in sandbox_processes():
        subprocess.run(["taskkill", "/F", "/PID", pid], capture_output=True)


def stop_pinentry():
    for pid, name in sandbox_processes().items():
        if name.startswith("fake-pinentry"):
            subprocess.run(["taskkill", "/F", "/PID", pid], capture_output=True)
    time.sleep(2)


def forget():
    """Restart the agent so it has no cached passphrase and no pending dialog."""
    stop_pinentry()
    tool("gpgconf.exe", "--kill", "gpg-agent", timeout=30)
    log.unlink(missing_ok=True)
    answer.unlink(missing_ok=True)


def case(title, extra=None, timeout=20, args=SHOW):
    log.unlink(missing_ok=True)
    print(f"-- {title}")
    r = w.run(*args, extra=extra, timeout=timeout)
    asked = log.exists() and "GETPIN" in log.read_text()
    print(f"   passphrase requested from pinentry: {'yes' if asked else 'no'}")
    return r


def newkey(name, passphrase, home=None):
    made = tool("gpg.exe", "--batch", "--pinentry-mode", "loopback", "--passphrase", passphrase, "--quick-gen-key",
                f"{name} <{name}@example.invalid>", "default", "default", "never", home=home, timeout=120)
    listing = tool("gpg.exe", "--list-keys", "--with-colons", f"{name}@example.invalid", home=home).stdout.decode()
    fpr = next((line.split(":")[9] for line in listing.splitlines() if line.startswith("fpr")), "")
    if not fpr:
        raise SystemExit(f"key generation failed rc={made.returncode}: {w.clean(made.stderr, 1500)}")
    return fpr


# Abort before gpg creates anything unless every folder and socket is the sandbox's.
w.guard()
dirs = dict(line.split(":", 1) for line in tool("gpgconf.exe", "--list-dirs").stdout.decode().splitlines() if ":" in line)
for key in ("homedir", "socketdir", "agent-socket"):
    if w.SB.name not in dirs.get(key, ""):
        raise SystemExit(f"ABORT: gpg {key} is outside the sandbox")
print("guard ok: gpg home and sockets are inside the sandbox")
conf = f"pinentry-program {fake_exe}\n"
(homes[0] / "gpg-agent.conf").write_text(conf, encoding="utf-8")

try:
    print(tool("gpg.exe", "--version").stdout.decode().splitlines()[0])
    fpr = newkey("spike", PASS)
    r = w.call(["init", "--crypto", "gpgcli", "--storage", "fs", fpr], timeout=60)
    print("init rc:", r.rc)
    answer.write_text(PASS, encoding="ascii")
    r = w.call(["insert", "-m", "-f", "--", "a/b"], stdin=b"fake-gpg-secret\n", timeout=60)
    print("insert rc:", r.rc)

    print("== gopass without GnuPG on PATH (a terminal opened before the install)")
    answer.write_text(PASS, encoding="ascii")
    w.run(*SHOW, extra={"PATH": without_gpg}, timeout=30, label_env=False)
    forget()

    print("== agent not running yet: does the auto-started agent hold gopass's pipes open?")
    forget()
    case("never-prompt, agent has to be started", NEVER, timeout=30)
    print(f"   still running: {survivors()}")

    print("== passphrase needed, not cached")
    forget()
    case("nothing set, unanswered dialog", timeout=20)
    forget()
    case("nothing set, unanswered dialog, wait for gopass to give up", timeout=90)
    forget()
    case("GOPASS_GPG_OPTS=--batch", {"GOPASS_GPG_OPTS": "--batch"})
    forget()
    case("never-prompt", NEVER)
    forget()
    case("never-prompt through PASSWORD_STORE_GPG_OPTS", {"PASSWORD_STORE_GPG_OPTS": "--pinentry-mode=error"})
    forget()
    (homes[0] / "gpg.conf").write_text("pinentry-mode loopback\n", encoding="ascii")
    case("never-prompt although gpg.conf says loopback", NEVER)
    (homes[0] / "gpg.conf").unlink()

    print("== dialog answered, then cached")
    forget()
    answer.write_text(PASS, encoding="ascii")
    case("nothing set, dialog answered")
    answer.unlink()
    case("never-prompt, passphrase cached by the agent", NEVER)
    tool("gpgconf.exe", "--reload", "gpg-agent")
    case("never-prompt after the agent forgot it", NEVER)

    print("== busy agent: one dialog already waiting")
    forget()
    waiting = subprocess.Popen([w.GOPASS, *SHOW], env=w.ENV, cwd=w.SB, creationflags=subprocess.CREATE_NO_WINDOW,
                               stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(5)
    case("never-prompt while another call waits", NEVER, timeout=15)
    subprocess.run(["taskkill", "/T", "/F", "/PID", str(waiting.pid)], capture_output=True)
    waiting.wait(timeout=10)

    print("== what survives a killed call (agent started by the killed call)")
    forget()
    case("unanswered dialog, killed with its process tree after 10 s", timeout=10)
    time.sleep(2)
    print(f"   still running: {survivors()}")
    case("never-prompt right after the tree kill", NEVER, timeout=15)
    stop_pinentry()
    case("never-prompt after also ending the pinentry process", NEVER, timeout=15)
    print(f"   still running: {survivors()}")

    forget()
    log.unlink(missing_ok=True)
    print("-- unanswered dialog, only gopass.exe killed after 10 s")
    only = subprocess.Popen([w.GOPASS, *SHOW], env=w.ENV, cwd=w.SB, creationflags=subprocess.CREATE_NO_WINDOW,
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    time.sleep(10)
    only.kill()
    start = time.monotonic()
    try:
        only.communicate(timeout=15)
        print(f"   pipes closed after {time.monotonic() - start:.1f}s")
    except subprocess.TimeoutExpired:
        print("   pipes still held 15 s after killing gopass.exe")
    print(f"   still running: {survivors()}")
    case("never-prompt right after killing only gopass.exe", NEVER, timeout=15)

    print("== killed call while the agent was already running (the usual case)")
    forget()
    tool("gpgconf.exe", "--launch", "gpg-agent")
    case("unanswered dialog, killed with its process tree after 10 s", timeout=10)
    time.sleep(2)
    print(f"   still running: {survivors()}")
    case("never-prompt right after that tree kill", NEVER, timeout=15)
    stop_pinentry()
    case("never-prompt after also ending the pinentry process", NEVER, timeout=15)

    print("== secret key absent")
    forget()
    other = w.SB / "gnupg2"
    other.mkdir()
    homes.append(other)
    (other / "gpg-agent.conf").write_text(conf, encoding="utf-8")
    public = tool("gpg.exe", "--armor", "--export", fpr).stdout
    tool("gpg.exe", "--batch", "--import", home=other, stdin=public)
    case("never-prompt, keyring has only the public key", dict(NEVER, GNUPGHOME=str(other)))

    print("== unprotected key")
    forget()
    fpr2 = newkey("open", "")
    r = w.call(["init", "--crypto", "gpgcli", "--storage", "fs", "--store", "o", "--path", str(w.SB / "openstore"), fpr2],
               timeout=60)
    w.call(["insert", "-m", "-f", "--", "o/x"], stdin=b"fake-open-secret\n", timeout=60)
    case("never-prompt, no passphrase on the key", NEVER, args=SHOW[:-1] + ["o/x"])
    case("missing entry", NEVER, args=SHOW[:-1] + ["o/missing"])

    leaks = sum(b"fake-gpg-secret" in line or b"fake-open-secret" in line
                for err in w.ALL_STDERR for line in err.splitlines())
    print(f"stderr lines containing a fake secret: {leaks}")
finally:
    stop_all()
    print(f"sandbox processes left after cleanup: {survivors()}")
