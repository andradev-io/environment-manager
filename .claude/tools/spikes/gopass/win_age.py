"""gopass on Windows with the built-in age backend: output, exit codes, names,
environment pitfalls and never-prompt behaviour.

    python -B .claude/tools/spikes/gopass/win_age.py

Not covered: a real terminal (fuzzy search, autosync, interactive prompts), the
clipboard, a real GUI pinentry, GPG.
"""
import os
import re

import win_sandbox as w

PASS = "spike-age-passphrase"
OK = {"GOPASS_AGE_PASSWORD": PASS}
SHOW = ["show", "--nosync", "--nofuzzysearch", "--alsoclip=false", "-o", "--"]


def show(path, extra=OK, **kw):
    return w.run(*SHOW, path, extra=extra, label_env=extra is not OK, **kw)


def insert(name, body):
    r = w.call(["insert", "-m", "-f", "--", name], extra=OK, stdin=body.encode("utf-8"))
    if r.rc != 0:
        print(f"insert {name!r} failed rc={r.rc} {w.clean(r.err, 200)!r}")


def config(key, value):
    w.call(["config", key, value])


w.guard()
w.run("--version")
r = w.call(["age", "identities", "keygen"], extra=OK)
recipient = re.search(rb"age1[0-9a-z]+", r.out).group().decode()
print("keygen rc:", r.rc)
print("init rc:", w.call(["init", "--crypto", "age", "--storage", "fs", recipient], extra=OK, timeout=60).rc)

insert("work/api/dev", "fake-pw-1\nusername: alice\nurl: https://x.invalid\n")
insert("work/yaml", "fake-pw-2\n---\nport: 5432\nnested:\n  a: 1\ncert: |\n  line1\n  line2\n")
insert("work/crlf", "fake-pw-crlf\r\nusername: carol\r\n")
insert("work/nopw", "\nonly: key\n")
insert("work/spaces", "pw with  spaces  \n")
insert("work/with space", "fake-pw-space\n")
insert("work/ünï/κλειδί", "fake-pw-unicode\n")
insert("work/utf8", "fäke-pw-€\n")
insert("-dash", "fake-pw-dash\n")
insert("work/ref", "gopass://work/api/dev\n")
insert("work/both", "fake-pw-both\n")
insert("work/both/child", "fake-pw-child\n")

print("== password and fields")
show("work/api/dev")
w.run("show", "work/api/dev", "username", extra=OK, label_env=False)
w.run("show", "work/api/dev", "nokey", extra=OK, label_env=False)
w.run("show", "work/yaml", "cert", extra=OK, label_env=False)
show("work/crlf")
w.run("show", "work/crlf", "username", extra=OK, label_env=False)
show("work/spaces")
show("work/utf8")
show("work/with space")
show("work/ünï/κλειδί")
show("-dash")
show("work/ref")
print("== failures")
show("work/nopw")
show("work/missing")
show("dev")
print("== folders and listing")
show("work/api")
show("work/both")
w.run("ls", "--flat")
print("== Windows paths: backslashes, letter case, trailing dot and space")
show("work\\api\\dev")
show("WORK/API/DEV")
show("work/api/dev.")
show("work/api/dev ")

print("== environment and config pitfalls")
for extra in ({"GOPASS_DEBUG": "1"}, {"GOPASS_DEBUG": "1", "GOPASS_DEBUG_LOG_SECRETS": "1"}):
    r = w.call(SHOW + ["work/api/dev"], extra=dict(OK, **extra))
    print(f"{' '.join(extra)}: rc={r.rc} stderr lines with the secret: "
          f"{sum(b'fake-pw-1' in line for line in r.err.splitlines())}")
config("core.follow-references", "true")
show("work/ref")
config("core.follow-references", "false")
config("show.safecontent", "true")
show("work/api/dev")
config("show.safecontent", "false")
show("work/api/dev", extra=dict(OK, GOPASS_HOMEDIR=str(w.SB / "nowhere")))
show("work/api/dev", extra=dict(OK, PASSWORD_STORE_DIR=str(w.SB / "nowhere")))
leaks = sum(b"fake-pw" in line for err in w.ALL_STDERR for line in err.splitlines())
print(f"stderr lines with a fake secret over all calls (includes the debug runs above): {leaks}")

print("== never prompting")
S = SHOW + ["work/api/dev"]
gnupg = w.HOME / ".gnupg"
gnupg.mkdir()
log = w.SB / "pinentry.log"
fake = w.SB / "fake-gui-pinentry.cmd"
# Stands in for a pinentry dialog that nobody answers.
fake.write_text(f'@echo off\r\necho started>>"{log}"\r\nping -n 90 127.0.0.1 >nul\r\n', encoding="ascii")
system = os.environ["SystemRoot"]
bare_path = os.pathsep.join([os.path.join(system, "System32"), system, os.path.dirname(w.GOPASS)])
conf = gnupg / "gpg-agent.conf"


def prompt_case(title, extra, pinentry):
    log.unlink(missing_ok=True)
    if pinentry:
        conf.write_text(f"pinentry-program {pinentry}\n", encoding="ascii")
    else:
        conf.unlink(missing_ok=True)
    print(f"-- {title}")
    w.run(*S, extra=dict({"PATH": bare_path}, **extra), timeout=20, label_env=False)
    print(f"   fake pinentry started: {'yes' if log.exists() else 'no'}")


sentinel = "envmgr-never-prompt-" + os.urandom(8).hex()
prompt_case("correct GOPASS_AGE_PASSWORD", OK, None)
prompt_case("nothing set, no pinentry anywhere, no console", {}, None)
prompt_case("nothing set, unanswered pinentry configured", {}, fake)
prompt_case("wrong sentinel password, pinentry configured", {"GOPASS_AGE_PASSWORD": sentinel}, fake)
prompt_case("empty GOPASS_AGE_PASSWORD, pinentry configured", {"GOPASS_AGE_PASSWORD": ""}, fake)
prompt_case("GOPASS_AGE_STDIN_PASSPHRASE=1, pinentry configured", {"GOPASS_AGE_STDIN_PASSPHRASE": "1"}, fake)

print("== age agent")
print("age.agent-enabled default:", w.clean(w.call(["config", "age.agent-enabled"]).out, 50).strip())
config("age.agent-enabled", "true")
prompt_case("agent enabled, correct password", OK, fake)
prompt_case("agent enabled, sentinel right after a good read", {"GOPASS_AGE_PASSWORD": sentinel}, fake)
prompt_case("agent enabled, nothing set right after a good read", {}, fake)
print("agent status:", w.clean(w.call(["age", "agent", "status"], timeout=10).out, 200).strip())
print("agent lock rc:", w.call(["age", "agent", "lock"], timeout=10).rc)
prompt_case("agent locked, sentinel", {"GOPASS_AGE_PASSWORD": sentinel}, fake)
prompt_case("agent locked, nothing set", {}, fake)
print("agent stop rc:", w.call(["age", "agent", "stop"], timeout=10).rc)
