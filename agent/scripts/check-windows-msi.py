#!/usr/bin/env python3
"""The MSI, really installed on a Windows test computer (DESIGN section 102.8). Run from Linux.

  python3 -I agent/scripts/check-windows-msi.py --ssh-config <file> --host <alias> --sign-key <sign.pem> A B C

A B C are folders of built releases, oldest first (dist/agent/<version> with its manifest.json and .sig), built with a
THROWAWAY key whose private half is --sign-key: a release key is never taken to the test computer. Take b.1, b.2 and the
finished version. THIS CHANGES THE MACHINE: it installs for all users, upgrades without SERVER, tries the older ones again
(must be refused), repairs, uninstalls with msiexec /x and looks that nothing is left, with Microsoft Defender watching,
and with a foxsync of the account's own against a local Worker that must stay as it was (scripts/windows/msi.py). It
refuses to start where anything of a foxsync MSI is, or the account has a foxsync. Other accounts' foxsync is only listed, never opened.
The committed code of this branch goes to the computer first. --dry-run prints what would be expected, without connecting.
Exit status 0 only when everything passed, 1 when a check failed, 2 when the run itself did not work.
"""
import argparse, hashlib, json, os, shutil, subprocess, sys, tempfile, time

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packaging"))
from versions import numbers  # noqa: E402

REMOTE = r"C:\foxsync-test\check"
FILES = REMOTE + r"\msi"
UPGRADE_CODE = "{6E81F985-8E6B-47E2-BDF0-3B04B89776D6}"
SERVER = "http://127.0.0.1:8799"  # the local Worker on the test computer (lifecycle.py)


def die(msg):
    print("check-windows-msi: " + msg, file=sys.stderr)
    sys.exit(2)


def release(folder, tmp):
    """What the test computer should see after installing this folder's MSI."""
    with open(os.path.join(folder, "installers.json"), encoding="utf-8") as f:
        listed = json.load(f)
    version = listed["version"]
    name = f"foxsync-{version}.msi"
    path = os.path.join(folder, name)
    with open(path, "rb") as f:
        if hashlib.sha256(f.read()).hexdigest() != listed["files"][name]["sha256"]:
            die(f"{path} is not the file installers.json names")
    out = os.path.join(tmp, "x-" + version)
    subprocess.run(["msiextract", "-C", out, path], check=True, capture_output=True)
    exe = next(os.path.join(d, "foxsyncw.exe") for d, _, names in os.walk(out) if "foxsyncw.exe" in names)
    with open(exe, "rb") as f:
        sha = hashlib.sha256(f.read()).hexdigest()
    n = numbers(version)
    return path, {"file": name, "version": version, "triple": n["TRIPLE"], "build": n["ORDER"],
                  "product": "{%s}" % n["PRODUCTCODE"], "exe_sha256": sha}


def key(r):
    return tuple(int(x) for x in r["triple"].split(".")) + (int(r["build"]),)


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--ssh-config")
    ap.add_argument("--host")
    ap.add_argument("--sign-key")
    ap.add_argument("folders", nargs="+", metavar="release")
    ap.add_argument("--over", help="release folder of an older foxsync (manifest.json, .sig, the Windows programs): "
                                   "the account has that one, connected, BEFORE the first MSI install")
    ap.add_argument("--real-key", action="store_true", help="--over is a released version, signed with the release key: it is "
                                                         "not updated (nothing here can sign for it)")
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--minutes", type=int, default=30)
    a = ap.parse_args()
    if not a.dry_run and not (a.ssh_config and a.host and a.sign_key):
        die("--ssh-config, --host and --sign-key are needed")
    with tempfile.TemporaryDirectory() as tmp:
        found = [release(f, tmp) for f in a.folders]
        releases = [r for _, r in found]
        for old, new in zip(releases, releases[1:]):
            if not key(old) < key(new):
                die(f"{new['version']} is not newer than {old['version']}")
        if len(releases) < 2:
            die("at least two releases, oldest first")
        expected = {"server": SERVER, "upgrade_code": UPGRADE_CODE, "releases": releases}
        if a.over:
            with open(os.path.join(a.over, "manifest.json"), encoding="utf-8") as f:
                expected["own"] = json.load(f)["version"]
            expected["real"] = a.real_key
        if a.dry_run:
            print(json.dumps(expected, indent=1))
            return 0
        with open(os.path.join(tmp, "expected.json"), "w") as f:
            json.dump(expected, f)
        newest = a.folders[-1]
        for name in ("sign.pem",):
            shutil.copy(a.sign_key, os.path.join(tmp, name))
        files = [p for p, _ in found] + [os.path.join(tmp, n) for n in ("expected.json", "sign.pem")] + [
            os.path.join(newest, n) for n in ("manifest.json", "manifest.json.sig", "foxsync-windows-amd64.exe",
                                               "foxsyncw-windows-amd64.exe")]
        return run(a, files, tmp)


def run(a, files, tmp):
    def ssh(*cmd, limit=600):
        p = subprocess.run([*cmd], capture_output=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL,
                           timeout=limit)
        if p.returncode:
            die(cmd[0] + ": " + (p.stderr or p.stdout).strip()[-800:])
        return p.stdout

    remote = lambda script: ssh("ssh", "-F", a.ssh_config, a.host, script)
    copy = lambda names, to: ssh("scp", "-q", "-F", a.ssh_config, *names, "%s:%s/" % (a.host, to.replace("\\", "/")))
    detach = "powershell -NoProfile -ExecutionPolicy Bypass -File %s\\detach.ps1 -Name msi" % REMOTE
    # one run at a time, and never beside the other checks: they share the machine
    busy = remote("New-Item -ItemType Directory -Force %s | Out-Null; @(Get-ScheduledTask -TaskName 'foxsync-test-*' "
                  "-ErrorAction SilentlyContinue | Where-Object State -eq Running).Count" % REMOTE).strip()
    if busy != "0":
        die("another check is running on that computer")
    remote("Remove-Item -Recurse -Force %s -ErrorAction SilentlyContinue; New-Item -ItemType Directory -Force %s | Out-Null" % (FILES, FILES))
    branch = ssh("git", "-C", ROOT, "rev-parse", "--abbrev-ref", "HEAD").strip()
    bundle = os.path.join(tmp, "check.bundle")
    ssh("git", "-C", ROOT, "bundle", "create", bundle, branch)
    copy([bundle] + [os.path.join(HERE, "windows", f) for f in ("detach.ps1", "run.py")], REMOTE)
    copy(files, FILES)
    if a.over:
        remote("New-Item -ItemType Directory -Force %s\\own | Out-Null" % FILES)
        copy([os.path.join(a.over, n) for n in ("manifest.json", "manifest.json.sig", "foxsync-windows-amd64.exe",
                                                 "foxsyncw-windows-amd64.exe")], FILES + r"\own")
    remote("Set-Content %s\\start-msi.ps1 \"& 'C:\\Program Files\\Python313\\python.exe' -I '%s\\run.py' '%s\\check.bundle' '%s' "
           "--msi %s; exit `$LASTEXITCODE\"; %s -Script %s\\start-msi.ps1" % (REMOTE, REMOTE, REMOTE, branch, FILES, detach, REMOTE))
    print("check-windows-msi: started on the test computer %s" % time.strftime("%H:%M"), flush=True)
    t = time.time()
    while True:
        out = remote("%s -Wait -Tail 300 -TimeoutSec 540" % detach)
        if "== msi ended with exit" in out:
            break
        if time.time() - t > a.minutes * 60:
            die("not finished after %d minutes; the task foxsync-test-msi is still running there" % a.minutes)
    body, _, end = out.rpartition("== msi ended with exit ")
    print(body.strip())
    code = end.split()[0]
    return int(code) if code in ("0", "1") else 2


if __name__ == "__main__":
    sys.exit(main())
