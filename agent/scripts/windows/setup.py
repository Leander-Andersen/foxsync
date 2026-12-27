"""`foxsync setup` on a real Windows account with Microsoft Defender watching. Run by check-windows.py --setup.

  python -I setup.py <folder>     the files of a signed release (manifest.json, .sig, both programs), with sign.pem
                                  when they were signed with a throwaway key made for this run

The window-less program is put into a folder under the name a download would have, marked as downloaded, and run with
`setup --server <local Worker> --yes`: install, repair, another server, uninstall. Defender is never changed: when it is
off, or has exclusions, the run fails, because it would prove nothing. Uses this account's real Task Scheduler, registry
and folders like lifecycle.py, which holds the shared parts, and removes what it made.
"""
import importlib.util, json, os, shutil, sys, time

_spec = importlib.util.spec_from_file_location("lifecycle", os.path.join(os.path.dirname(os.path.abspath(__file__)), "lifecycle.py"))
L = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(L)
check, note = L.check, L.note
FROM = sys.argv[1]
WATCH = 300   # seconds, as for an update
APPS = r"Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync"
NAMES = ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe")


def publish(state, version, key_is_ours):
    puts = []
    for n in NAMES:
        puts += ["agent/%s/%s" % (version, n), FROM + "\\" + n, "application/octet-stream"]
    for base in ("agent/%s/" % version, "agent/"):
        puts += [base + "manifest.json", FROM + r"\manifest.json", "application/json",
                 base + "manifest.json.sig", FROM + r"\manifest.json.sig", "text/plain"]
    rc, o = L.sh([L.NODE, L.REPO + r"\agent\scripts\r2put.mjs", L.WORKER, state, *puts], cwd=L.WORKER)
    assert rc == 0, o


def scan(path, since):
    """Defender's scan of one file of this run; what it finds is in its event log."""
    rc, o = L.ps("Start-MpScan -ScanType CustomScan -ScanPath '%s'" % path, 600)
    check("Defender scans " + os.path.basename(path), rc == 0 and os.path.exists(path) and not L.found(since), o + str(L.found(since)))


def setup(program, *args):
    rc, o = L.sh([program, "setup", *args], timeout=300)
    print("    " + o.strip().replace("\n", "\n    "), flush=True)
    return rc, o


def main():
    with open(FROM + r"\manifest.json", encoding="utf-8") as f:
        man = json.load(f)
    version, ours = man["version"], os.path.exists(FROM + r"\sign.pem")
    before_path, began, worker = L.reg("Environment", "Path"), int(time.time()), None
    d = L.defender()
    note("Defender: %s" % json.dumps(d))
    if not check("Defender is on, without exclusions", d["on"] and d["mode"] == "Normal" and not d["exclusions"], d):
        return
    if not L.account_is_free():
        return
    try:
        if ours:
            os.makedirs(L.RUN)
            shutil.copy(FROM + r"\sign.pem", L.RUN + r"\sign.pem")
            rc, o = L.sh([L.OPENSSL, "pkey", "-in", L.RUN + r"\sign.pem", "-pubout", "-out", L.RUN + r"\pub.pem"])
            assert rc == 0, o
        else:
            L.new_key()
        worker, state, _ = L.start_worker(test_key=ours)
        if not check("local Worker up", L.until(90, L.up) is not None):
            return
        publish(state, version, ours)
        downloads = L.RUN + r"\Downloads"
        os.makedirs(downloads)
        program = downloads + r"\foxsync-setup-sync.example.org.exe"
        shutil.copy(FROM + r"\foxsyncw-windows-amd64.exe", program)
        with open(program + ":Zone.Identifier", "w") as f:   # as a browser marks a download
            f.write("[ZoneTransfer]\r\nZoneId=3\r\n")
        note("release %s, %s; sha256 %s" % (version, "built for this run" if ours else "signed files", L.sha(program)))
        scan(program, began)

        print("== setup", flush=True)
        rc, o = setup(program, "--server", L.SERVER, "--yes")
        check("setup succeeds", rc == 0 and ("foxsync %s is installed." % version) in o, o)
        check("both programs are the release's files", os.path.exists(L.EXE) and os.path.exists(L.GUI)
              and L.sha(L.EXE) == man["files"][NAMES[0]]["sha256"] and L.sha(L.GUI) == man["files"][NAMES[1]]["sha256"])
        path = L.reg("Environment", "Path")
        check("PATH has the folder", path is not None and L.DIR.lower() in path[0].lower(), path)
        check("PATH keeps its registry type", before_path is None or path[1] == before_path[1], (before_path, path))
        check("Start Menu shortcut", os.path.exists(L.LNK))
        rc, o = L.ps("$s = (New-Object -ComObject WScript.Shell).CreateShortcut('%s'); $s.TargetPath + '|' + $s.Arguments" % L.LNK)
        check("the shortcut starts foxsyncw.exe gui", o.strip().lower() == (L.GUI + "|gui").lower(), o)
        check("Run key starts foxsyncw.exe tray", "foxsyncw.exe\" tray" in str(L.reg(L.RUNKEY, "foxsync tray")), L.reg(L.RUNKEY, "foxsync tray"))
        check("Windows Settings > Apps lists foxsync", (L.reg(APPS, "DisplayVersion") or [None])[0] == version, L.reg(APPS, "DisplayVersion"))
        xml = L.task_xml()
        check("scheduled task registered for foxsyncw.exe daemon", xml is not None and "foxsyncw.exe" in xml and "daemon" in xml, xml)
        check("the page is served by the installed program", bool(L.until(20, lambda: [p for p in L.running() if " ui" in p[2]])), L.running())
        check("the server address is remembered", L.SERVER in open(L.DATA + r"\config.json", encoding="utf-8").read())
        rc, o = L.start_task(L.task_name())   # this account has no desktop session, which the installed task needs
        check("the background sync runs", bool(L.until(30, L.daemons)), o + str(L.running()))

        print("== repair", flush=True)
        os.replace(L.GUI, L.RUN + r"\taken-away.exe")
        os.remove(L.LNK)
        rc, o = setup(program, "--server", L.SERVER, "--yes")
        check("a second setup repairs", rc == 0 and os.path.exists(L.GUI) and L.sha(L.GUI) == man["files"][NAMES[1]]["sha256"]
              and os.path.exists(L.LNK), o)

        print("== a connected computer", flush=True)
        L.enrol()
        with open(L.DATA + r"\config.json", "rb") as f:
            config = f.read()
        rc, o = setup(program, "--server", "https://other.example.org", "--yes")
        with open(L.DATA + r"\config.json", "rb") as f:
            check("setup for another server changes nothing", rc != 0 and "Nothing was changed" in o and f.read() == config, o)
        rc, o = setup(program, "--yes")
        check("setup again for its own server", rc == 0, o)

        print("== watching", flush=True)
        t = time.time()
        while time.time() - t < WATCH and not L.found(began):
            time.sleep(5)
        time.sleep(30 if L.found(began) else 0)
        hits = L.found(began)
        for h in hits:
            print("    " + h[:900], flush=True)
        check("Defender found nothing in %d s after setup" % (time.time() - t), not hits, "%d events" % len(hits))
        rules = L.found(began, L.CLOUD_RULE)
        check("Defender's cloud sent no new rule either", not rules, " / ".join(r[:60] for r in rules))
        check("the setup file and both programs are still there", all(os.path.exists(p) for p in (program, L.EXE, L.GUI)))
        check("the background sync still runs", len(L.daemons()) == 1, L.running())
        scan(program, began)

        print("== uninstall", flush=True)
        since = int(time.time())
        rc, o = L.sh([L.EXE, "uninstall", "--forget", "--yes"])
        note("uninstall --forget: " + " | ".join(o.split("\n")))
        check("uninstall works", rc == 0, o)
        L.until(30, lambda: not L.running())
        check("no program runs; task, login entry, Apps entry and shortcut are gone", not L.running() and not L.task_xml()
              and not L.reg(L.RUNKEY, "foxsync tray") and not L.reg(APPS, "DisplayName") and not os.path.exists(L.LNK), L.running())
        check("the folder is out of the PATH", L.DIR.lower() not in str(L.reg("Environment", "Path")).lower(), L.reg("Environment", "Path"))
        time.sleep(30)
        check("Defender found nothing during the uninstall", not L.found(since), " / ".join(h[:200] for h in L.found(since)))
    finally:
        L.cleanup(worker, before_path)
        for f in (FROM + r"\sign.pem", L.RUN + r"\sign.pem"):   # the throwaway key does not stay on the computer
            if os.path.exists(f):
                os.remove(f)
        shutil.rmtree(L.RUN + r"\Downloads", ignore_errors=True)
        shutil.rmtree(FROM, ignore_errors=True)


L.finish("setup, ", main)
