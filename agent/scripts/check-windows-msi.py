#!/usr/bin/env python3
"""The MSI, really installed on a Windows test computer (DESIGN section 102.8). Run from Linux.

  python3 -I agent/scripts/check-windows-msi.py --ssh-config <file> --host <alias> --old <dist/agent/A> --new <dist/agent/B>

--old and --new are folders of built releases (release.sh or installers.sh), B newer than A; take a b.N build and its
release to try the harder pair. THIS CHANGES THE MACHINE: it installs for all users, upgrades without SERVER, tries the
older one again (must be refused), uninstalls with msiexec /x and looks that nothing is left, with Microsoft Defender
watching (scripts/windows/msi.py). It refuses to start where a foxsync MSI, or anything of one, is already there, and it
never runs, writes or removes the foxsync of the account that runs it; it only looks that this one is as before.
The account must be an administrator. --dry-run prepares and prints what would be sent, without connecting anywhere.
Exit status 0 only when everything passed, 1 when a check failed, 2 when the run itself did not work.
"""
import argparse, hashlib, json, os, shutil, subprocess, sys, tempfile, time

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packaging"))
from versions import numbers  # noqa: E402

REMOTE = r"C:\foxsync-test\msi"
UPGRADE_CODE = "{6E81F985-8E6B-47E2-BDF0-3B04B89776D6}"
SERVER = "https://msi-test.example.org"  # only written to the registry, never contacted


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
    ap.add_argument("--old", required=True)
    ap.add_argument("--new", required=True)
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--minutes", type=int, default=20)
    a = ap.parse_args()
    if not a.dry_run and not (a.ssh_config and a.host):
        die("--ssh-config and --host are needed")
    with tempfile.TemporaryDirectory() as tmp:
        (old_path, old), (new_path, new) = release(a.old, tmp), release(a.new, tmp)
        if not key(old) < key(new):
            die(f"{new['version']} is not newer than {old['version']}")
        expected = {"server": SERVER, "upgrade_code": UPGRADE_CODE, "old": old, "new": new}
        if a.dry_run:
            print(json.dumps(expected, indent=1))
            return 0
        with open(os.path.join(tmp, "expected.json"), "w") as f:
            json.dump(expected, f)
        return run(a, [old_path, new_path, os.path.join(tmp, "expected.json"),
                       os.path.join(HERE, "windows", "msi.py"), os.path.join(HERE, "windows", "detach.ps1")])


def run(a, files):
    def remote(script):
        p = subprocess.run(["ssh", "-F", a.ssh_config, a.host, script], capture_output=True, encoding="utf-8",
                           errors="replace", stdin=subprocess.DEVNULL)
        if p.returncode:
            die("ssh: " + (p.stderr or p.stdout).strip()[-800:])
        return p.stdout

    detach = "powershell -NoProfile -ExecutionPolicy Bypass -File %s\\detach.ps1 -Name msi" % REMOTE
    # one run at a time, and never beside the other checks: they share the machine
    busy = remote("New-Item -ItemType Directory -Force %s | Out-Null; @(Get-ScheduledTask -TaskName 'foxsync-test-*' "
                  "-ErrorAction SilentlyContinue | Where-Object State -eq Running).Count" % REMOTE).strip()
    if busy != "0":
        die("another check is running on that computer")
    p = subprocess.run(["scp", "-q", "-F", a.ssh_config, *files, "%s:%s/" % (a.host, REMOTE.replace("\\", "/"))],
                       capture_output=True, text=True)
    if p.returncode:
        die("scp: " + p.stderr.strip()[-500:])
    remote("Set-Content %s\\start.ps1 \"& 'C:\\Program Files\\Python313\\python.exe' -I '%s\\msi.py' '%s'; exit `$LASTEXITCODE\"; "
           "%s -Script %s\\start.ps1" % (REMOTE, REMOTE, REMOTE, detach, REMOTE))
    t = time.time()
    while True:
        out = remote("%s -Wait -Tail 200 -TimeoutSec 540" % detach)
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
