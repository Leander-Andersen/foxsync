#!/usr/bin/env python3
"""The Windows checks as one command, run from Linux (DESIGN section 71).

  python3 -I agent/scripts/check-windows.py --ssh-config <file> --host <alias>

Bundles the current branch (committed changes only), copies it to a Windows test computer reachable by that SSH host
alias, runs go vet, go build, all Go tests, the Worker tests and one real sync with Firefox and one with Waterfox there,
and prints a short result. With --lifecycle it instead installs foxsync on that computer's account with install.ps1,
exercises the scheduled task, an update while the program runs, a rollback and the uninstall, and removes it again
(scripts/windows/lifecycle.py; it uses that account's real registry and Task Scheduler). With --update-from <ref> it
installs that older version the same way, lets it update itself, and fails when Microsoft Defender finds anything
(scripts/windows/update.py): run it before every release. With --setup it runs `foxsync setup --yes` from
foxsyncw.exe under the name of a downloaded setup program, repairs, and uninstalls, again with Defender watching
(scripts/windows/setup.py), with the setup window, the registered foxsync:// link and the computer-wide starter. The files are built here as release.sh builds them and signed with a throwaway key made for
the run; --setup <folder> takes a signed release (dist/agent) instead, as it is. The run is a scheduled task on that computer, so it goes on when the connection drops.
Exit status 0 only when everything passed, 1 when a check failed, 2 when the run itself did not work.

The test computer: Windows with OpenSSH (PowerShell as its shell), Firefox and Waterfox, and the tools that
scripts/windows/install-tools.ps1 installs. Use a machine or account that holds nothing of value: the checks write
only under C:\\foxsync-test.
"""
import argparse, base64, hashlib, json, os, subprocess, sys, tempfile, time

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", ".."))
REMOTE = r"C:\foxsync-test\check"

ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
ap.add_argument("--ssh-config", required=True, help="ssh configuration file that defines the host alias")
ap.add_argument("--host", required=True, help="host alias of the Windows test computer")
ap.add_argument("--minutes", type=int, default=20, help="give up waiting after this long (default 20)")
ap.add_argument("--lifecycle", action="store_true", help="test install, service, update and uninstall instead")
ap.add_argument("--update-from", metavar="REF", help="test instead that this older version updates itself with Microsoft Defender watching; "
                "a commit, or the folder of a signed release (dist/agent, where manifest.json is)")
ap.add_argument("--setup", nargs="?", const="", metavar="DIR", help="test instead foxsync setup with Microsoft Defender watching; "
                "DIR: the folder of a signed release, without it the files are built here")
ap.add_argument("--update-to", metavar="REF", default="HEAD", help="the version it updates to (default HEAD)")
a = ap.parse_args()
T0 = time.time()


def die(msg):
    print("check-windows: " + msg, file=sys.stderr)
    sys.exit(2)


def local(*cmd):
    p = subprocess.run(cmd, cwd=ROOT, capture_output=True, text=True)
    if p.returncode:
        die("%s failed: %s" % (cmd[0], p.stderr.strip()[-500:]))
    return p.stdout.strip()


def build_release(d, version="0.13.0"):
    """A release as release.sh makes it (the Windows files only), signed with a key that exists for this run alone."""
    agent = os.path.join(ROOT, "agent")
    env = dict(os.environ, CGO_ENABLED="0", GOOS="windows", GOARCH="amd64",
               PATH=os.path.expanduser("~/.local/go/bin") + os.pathsep + os.environ["PATH"])
    local("openssl", "genpkey", "-algorithm", "ed25519", "-out", d + "/sign.pem")
    local("openssl", "pkey", "-in", d + "/sign.pem", "-pubout", "-out", d + "/pub.pem")
    with open(d + "/overlay.json", "w") as f:
        json.dump({"Replace": {os.path.join(agent, "internal", "release", "pubkey.pem"): d + "/pub.pem"}}, f)
    syso = os.path.join(agent, "cmd", "foxsync", "rsrc_windows_amd64.syso")
    if os.path.exists(syso):
        die(syso + " is there already")
    commit = local("git", "rev-parse", "--short=12", "HEAD")
    files = {}
    try:
        gen = dict(env, GOOS="", GOARCH="")
        subprocess.run(["go", "run", "./cmd/foxsync/gen", version], cwd=agent, env=gen, check=True)
        for name, gui in (("foxsync-windows-amd64.exe", ""), ("foxsyncw-windows-amd64.exe", " -H=windowsgui")):
            subprocess.run(["go", "build", "-overlay", d + "/overlay.json", "-trimpath", "-ldflags",
                            "-s -w -X main.version=%s -X main.commit=%s%s" % (version, commit, gui), "-o", d + "/" + name,
                            "./cmd/foxsync"], cwd=agent, env=env, check=True)
            with open(d + "/" + name, "rb") as f:
                b = f.read()
            files[name] = {"sha256": hashlib.sha256(b).hexdigest(), "size": len(b)}
    finally:
        if os.path.exists(syso):
            os.remove(syso)
    with open(d + "/manifest.json", "w", newline="\n") as f:
        json.dump({"version": version, "files": files, "published_at": "2026-12-27T00:00:00Z"}, f, separators=(",", ":"))
    local("openssl", "pkeyutl", "-sign", "-rawin", "-inkey", d + "/sign.pem", "-in", d + "/manifest.json", "-out", d + "/sig.bin")
    with open(d + "/sig.bin", "rb") as f, open(d + "/manifest.json.sig", "w", newline="\n") as out:
        out.write(base64.b64encode(f.read()).decode() + "\n")


def remote(script, check=True):
    """Runs one PowerShell command line on the test computer. A dropped connection is tried once more."""
    for attempt in (1, 2):
        p = subprocess.run(["ssh", "-F", a.ssh_config, a.host, script], capture_output=True, encoding="utf-8",
                           errors="replace", stdin=subprocess.DEVNULL)
        if p.returncode != 255 or attempt == 2:
            break
        print("check-windows: connection lost, trying again in 2 minutes", file=sys.stderr)
        time.sleep(120)
    if p.returncode == 255 or (check and p.returncode):
        die("ssh: " + (p.stderr or p.stdout).strip()[-800:])
    return p.stdout


def copy(files, sub=""):
    for attempt in (1, 2):
        p = subprocess.run(["scp", "-q", "-F", a.ssh_config, *files, "%s:%s%s/" % (a.host, REMOTE.replace("\\", "/"), sub)],
                           capture_output=True, text=True)
        if not p.returncode:
            return
        time.sleep(120 if attempt == 1 else 0)
    die("scp: " + p.stderr.strip()[-500:])


branch = local("git", "rev-parse", "--abbrev-ref", "HEAD")
if branch == "HEAD":
    die("check out a branch first")
if local("git", "status", "--porcelain", "--untracked-files=no"):
    print("note: uncommitted changes are not part of this run")

detach = "powershell -NoProfile -ExecutionPolicy Bypass -File %s\\detach.ps1 -Name check" % REMOTE
with tempfile.TemporaryDirectory() as tmp:
    bundle = os.path.join(tmp, "check.bundle")
    local("git", "bundle", "create", bundle, branch)
    # one run at a time: the runs share the copy of the code and the ports
    busy = remote("New-Item -ItemType Directory -Force %s | Out-Null; "
                  "(Get-ScheduledTask -TaskName foxsync-test-check -ErrorAction SilentlyContinue).State" % REMOTE).strip()
    if busy == "Running":
        die("another check is running on that computer")
    copy([bundle] + [os.path.join(HERE, "windows", f) for f in ("detach.ps1", "run.py", "e2e.py", "lifecycle.py", "update.py", "setup.py", "dllprobe.py")])
    if a.update_from and os.path.isdir(a.update_from):
        for name, d in (("old", a.update_from), ("new", a.update_to)):
            v = json.load(open(os.path.join(d, "manifest.json")))["version"]
            remote("New-Item -ItemType Directory -Force %s\\%s | Out-Null" % (REMOTE, name))
            copy([os.path.join(d, "manifest.json"), os.path.join(d, "manifest.json.sig")] +
                 [os.path.join(d, v, f) for f in ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe")], "/" + name)
    if a.setup is not None:
        names = ["manifest.json", "manifest.json.sig", "foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"]
        remote("Remove-Item -Recurse -Force %s\\setup -ErrorAction SilentlyContinue; New-Item -ItemType Directory -Force %s\\setup | Out-Null" % (REMOTE, REMOTE))
        if a.setup:
            v = json.load(open(os.path.join(a.setup, "manifest.json")))["version"]
            copy([os.path.join(a.setup, n) for n in names[:2]] + [os.path.join(a.setup, v, n) for n in names[2:]], "/setup")
        else:
            built = os.path.join(tmp, "built")
            os.makedirs(built)
            build_release(built)
            copy([os.path.join(built, n) for n in names + ["sign.pem"]], "/setup")

# run.py is started by a small script so that detach.ps1 can stay general
mode = "--lifecycle" if a.lifecycle else r"--setup %s\setup" % REMOTE if a.setup is not None else ""
if a.update_from and os.path.isdir(a.update_from):
    if not os.path.isdir(a.update_to):
        die("--update-to must be the folder of a signed release too")
    mode = r"--update %s\old %s\new" % (REMOTE, REMOTE)
elif a.update_from:
    commits = [local("git", "rev-parse", r + "^{commit}") for r in (a.update_from, a.update_to)]
    for c in commits:
        local("git", "merge-base", "--is-ancestor", c, "HEAD")   # the bundle holds this branch only
    mode = "--update " + " ".join(commits)
start = ("Set-Content %s\\start.ps1 \"& 'C:\\Program Files\\Python313\\python.exe' -I '%s\\run.py' '%s\\check.bundle' '%s' %s; "
         "exit `$LASTEXITCODE\"; %s -Script %s\\start.ps1") % (REMOTE, REMOTE, REMOTE, branch, mode, detach, REMOTE)
remote(start)
while True:
    # blocks on the test computer until the run ends or the limit passes
    out = remote("%s -Wait -Tail 400 -TimeoutSec 540" % detach)
    if "== check ended with exit" in out:
        break
    if time.time() - T0 > a.minutes * 60:
        die("not finished after %d minutes; the task foxsync-test-check is still running there" % a.minutes)

body, _, end = out.rpartition("== check ended with exit ")
print(body.strip())
print("total %.0fs" % (time.time() - T0))
code = end.split()[0]
sys.exit(0 if code == "0" else 1 if "FAILED" in body or "== lifecycle:" in body else 2)
