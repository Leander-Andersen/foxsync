"""A real update from an older version with Microsoft Defender watching. Run by check-windows.py --update-from <commit>.

  python -I update.py <old> <new>     (the same release twice: only installs it, without an update)

Each is a commit (built here with a throwaway key) or a folder with the files of a signed release (used as they are;
Defender also judges the very file, so only this says something about a release).

Installs the old version the way a user does, lets its background sync update itself from a local Worker, waits, and
reads what Defender found since the start. Defender is never changed: when it is off, or has exclusions that cover the
program folder, the run fails, because it would prove nothing. Uses this account's real Task Scheduler, registry and
folders like lifecycle.py, which holds the shared parts, and removes what it made.
"""
import importlib.util, json, os, sys, time, urllib.request

_spec = importlib.util.spec_from_file_location("lifecycle", os.path.join(os.path.dirname(os.path.abspath(__file__)), "lifecycle.py"))
L = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(L)
check, note = L.check, L.note
OLD, NEW = sys.argv[1], sys.argv[2]
WATCH = 300   # seconds after the update; the detection this test exists for came within 30


def defender():
    rc, out = L.ps("$s = Get-MpComputerStatus; $p = Get-MpPreference; @{ on = ($s.AMServiceEnabled -and $s.RealTimeProtectionEnabled "
                   "-and $s.BehaviorMonitorEnabled); mode = [string]$s.AMRunningMode; signatures = $s.AntivirusSignatureVersion; "
                   "cloud = $p.MAPSReporting; exclusions = @(@($p.ExclusionPath) + @($p.ExclusionProcess) + @($p.ExclusionExtension) "
                   "| Where-Object { $_ }) } | ConvertTo-Json -Compress")
    return json.loads(out)


FINDINGS = "1006,1007,1008,1015,1016,1017,1018,1019,1116,1117,1118,1119"
CLOUD_RULE = "2010"   # the cloud judged something new on this computer and sent a rule for it


def found(since, ids=FINDINGS):
    """What Defender detected or did since then, from its event log."""
    rc, out = L.ps("Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Windows Defender/Operational'; "
                   "StartTime = [DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime; "
                   "Id = %s } -ErrorAction SilentlyContinue | "
                   "Sort-Object TimeCreated | ForEach-Object { '{0} {1} {2}' -f $_.TimeCreated.ToUniversalTime().ToString('HH:mm:ss'), "
                   "$_.Id, ($_.Message -replace '\\s+', ' ') }" % (since, ids))
    return [l for l in out.splitlines() if l.strip()]


def source(name, commit):
    """That commit's code in a folder of this run."""
    d = L.RUN + "\\src-" + name
    rc, o = L.sh([r"C:\Program Files\Git\cmd\git.exe", "-c", "core.autocrlf=false", "-c", "core.longpaths=true", "clone", "-q",
                  "--no-checkout", L.REPO, d])
    assert rc == 0, o
    rc, o = L.sh([r"C:\Program Files\Git\cmd\git.exe", "-C", d, "-c", "core.autocrlf=false", "checkout", "-q", "--detach", commit])
    assert rc == 0, o
    return d + r"\agent"


def release(folder):
    """(version, {name: path}) of a signed release's folder."""
    with open(folder + r"\manifest.json", encoding="utf-8") as f:
        v = json.load(f)["version"]
    return v, {n: folder + "\\" + n for n in ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe")}


def publish_release(v, files, folder, state):
    puts = []
    for n, p in files.items():
        puts += ["agent/%s/%s" % (v, n), p, "application/octet-stream"]
    man = folder + r"\manifest.json"
    puts += ["agent/%s/manifest.json" % v, man, "application/json", "agent/%s/manifest.json.sig" % v, man + ".sig", "text/plain"]
    rc, o = L.sh([L.NODE, L.REPO + r"\agent\scripts\r2put.mjs", L.WORKER, state, *puts], cwd=L.WORKER)
    assert rc == 0, o
    time.sleep(31)   # the Worker keeps the list of releases for 30 s


APPS = r"Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync"


def apps(name):
    return (L.reg(APPS, name) or [None])[0]


def page_uninstall():
    """What the page does after Windows Settings > Apps > Uninstall opened it: its own server removes foxsync."""
    rc, o = L.sh([L.EXE, "uninstall", "--window"])
    check("the uninstall page opens", rc == 0 and "&go=/uninstall" in o, o)
    with open(L.DIR + r"\ui-session.json", encoding="utf-8") as f:
        base, token = json.load(f)["url"].split("/#t=")

    def call(method, path, body=None):
        req = urllib.request.Request(base + "/local-api/" + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                     headers={"Authorization": "Bearer " + token, "Content-Type": "application/json", "Origin": base})
        with urllib.request.urlopen(req, timeout=30) as r:
            return json.load(r)
    job = call("POST", "uninstall", {"forget": True})["job"]
    j = L.until(90, lambda: next((x for x in [call("GET", "jobs/" + job)] if x["state"] != "running"), None))
    call("POST", "shutdown", {})
    L.until(20, lambda: not os.path.exists(L.DIR) and not os.path.exists(L.DATA))
    r = (j or {}).get("result") or {"done": [], "notes": ["no result: %s" % j]}
    return (0 if j and j["state"] == "done" else 1), "\n".join(r["done"] + ["note: " + n for n in r["notes"]])


def uninstall(v):
    """foxsync uninstall, as Windows Settings > Apps knows it: settings stay, then --forget takes them too."""
    if not check("Windows Settings > Apps lists foxsync", apps("DisplayVersion") == v, apps("DisplayVersion")):
        return
    since = int(time.time())
    check("its Uninstall opens foxsync's page", str(apps("UninstallString")).endswith('foxsyncw.exe" uninstall --window'))
    check("its icon is there", os.path.exists(str(apps("DisplayIcon"))))
    for forget in (False, True):
        how = "uninstall --forget" if forget else "uninstall"
        rc, o = page_uninstall() if forget else L.sh([L.EXE, "uninstall", "--yes"])
        note("foxsync %s: %s" % (how, " | ".join(o.split("\n"))))
        check(how + " works", rc == 0 and "note:" not in o, o)
        left = [n for n in (os.listdir(L.DIR) if os.path.exists(L.DIR) else []) if n.lower().startswith("foxsync")]
        check(how + ": no program is left or runs", not left and not L.running(), (left, L.running()))
        check(how + ": task, login entry, Apps entry and shortcut are gone", not L.task_xml(L.task_name()) and not L.reg(L.RUNKEY, "foxsync tray")
              and not apps("DisplayName") and not os.path.exists(L.LNK))
        check(how + ": the folder is out of the PATH", L.DIR.lower() not in str(L.reg("Environment", "Path")).lower(), L.reg("Environment", "Path"))
        if forget:
            check("uninstall --forget: settings and keys are gone", not os.path.exists(L.DIR) and not os.path.exists(L.DATA), (os.path.exists(L.DIR), os.path.exists(L.DATA)))
        else:
            check("uninstall: settings stay", os.path.exists(L.DATA) or os.path.exists(L.DIR))
            rc, o = L.install()
            rc, o2 = L.sh([L.EXE, "sync"])
            check("a new install after it goes on: still enrolled", L.version() == v and (rc == 0 or "no profiles are synced yet" in o2), o + o2)
    t = time.time()
    while time.time() - t < 90 and not found(since):
        time.sleep(5)
    check("Defender found nothing during the uninstalls", not found(since), " / ".join(h[:200] for h in found(since)))


def main():
    real = os.path.isdir(OLD)
    before_path, began, worker = L.reg("Environment", "Path"), int(time.time()), None
    d = defender()
    note("Defender: %s" % json.dumps(d))
    if not check("Defender is on, without exclusions", d["on"] and d["mode"] == "Normal" and not d["exclusions"], d):
        return
    if not L.account_is_free():
        return
    try:
        L.new_key()
        if real:
            (v1, old), (v2, new) = release(OLD), release(NEW)
        else:
            v1, v2 = "0.90.0", "0.90.1"
            old, new = L.build(v1, source("old", OLD)), L.build(v2, source("new", NEW))
        note("%s -> %s (%s)" % (v1, v2, "release files" if real else "built here"))
        worker, state, _ = L.start_worker(test_key=not real)
        if not check("local Worker up", L.until(90, L.up) is not None):
            return
        if real:
            L.signup()
            L.api("PUT", "/app/api/admin/update-channel", {"channel": "beta"})
            publish_release(v1, old, OLD, state)
        else:
            L.publish(v1, old, state)
        rc, o = L.install()
        if not check("the old version is installed", L.version() == v1 and os.path.exists(L.GUI), o):
            return
        L.enrol()
        task = next((t for t in (L.task_name(), "foxsync") if L.task_xml(t)), None)
        if not check("the old version has its task", task is not None):
            return
        note("task of the old version: " + ("one per account" if task != "foxsync" else "foxsync"))
        check("Defender found nothing while installing", not found(began), found(began))
        if v1 == v2:
            started = int(time.time())
            L.start_task(task)
            check("the task starts the background sync", bool(L.until(20, L.daemons)), L.running())
            t = time.time()
        else:
            # the background sync looks for a new version when it starts
            publish_release(v2, new, NEW, state) if real else L.publish(v2, new, state)
            started = int(time.time())
            L.start_task(task)
            first = L.until(20, L.daemons)
            check("the task starts the background sync", bool(first), L.running())
            updated = L.until(120, lambda: L.version() == v2)
            t = time.time()
            check("the background sync updated itself", bool(updated), L.version())
            check("the new background sync runs", bool(L.until(60, lambda: [p for p in L.daemons() if p[0] not in [q[0] for q in first]])), L.running())
        while time.time() - t < WATCH and not found(began):
            time.sleep(5)
        time.sleep(30 if found(began) else 0)   # Defender removes things some seconds after it reports
        hits = found(began)
        for h in hits:
            print("    " + h[:900], flush=True)
        check("Defender found nothing in the next %d s" % (time.time() - t), not hits, "%d events" % len(hits))
        rules = found(started, CLOUD_RULE)
        check("Defender's cloud sent no new rule either", not rules, " / ".join(r[:60] for r in rules))
        check("both programs are still there", os.path.exists(L.EXE) and os.path.exists(L.GUI), os.listdir(L.DIR) if os.path.exists(L.DIR) else "no folder")
        check("the background sync still runs", len(L.daemons()) == 1, L.running())
        check("the task is still there", any(L.task_xml(t) for t in (L.task_name(), "foxsync")))
        # something took the task and the login entry (as Defender did once): the user's own `foxsync update` is enough
        since = int(time.time())
        for name in (L.task_name(), "foxsync"):
            L.sh(["schtasks", "/Delete", "/TN", name, "/F"])
        L.sh(["reg", "delete", r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run", "/v", "foxsync tray", "/f"])
        rc, o = L.sh([L.EXE, "update"])
        note("foxsync update: " + " | ".join(o.split("\n")))
        check("foxsync update puts the task back", rc == 0 and bool(L.task_xml(L.task_name())), o)
        check("foxsync update puts the login entry back", "foxsyncw" in str(L.reg(r"Software\Microsoft\Windows\CurrentVersion\Run", "foxsync tray")), o)
        t = time.time()
        while time.time() - t < 90 and not found(since):
            time.sleep(5)
        check("Defender found nothing after the repair", not found(since), " / ".join(h[:200] for h in found(since)))
        # a new install of the new version, over what an uninstall leaves
        since = int(time.time())
        L.sh([L.EXE, "uninstall-service"])
        L.sh([L.EXE, "uninstall-desktop"])
        L.until(30, lambda: not L.daemons())
        for f in (L.EXE, L.GUI):
            if os.path.exists(f):
                os.remove(f)
        rc, o = L.install()
        check("the new version installs again", L.version() == v2 and os.path.exists(L.GUI), o)
        rc, o = L.sh([L.EXE, "install-service"])
        L.start_task(L.task_name())   # this account has no desktop session, which the installed task needs
        check("the background sync runs after the new install", rc == 0 and bool(L.until(60, L.daemons)), o)
        t = time.time()
        while time.time() - t < WATCH / 2 and not found(since):
            time.sleep(5)
        time.sleep(30 if found(since) else 0)
        check("Defender found nothing in %d s after the new install" % (time.time() - t), not found(since), " / ".join(h[:200] for h in found(since)))
        check("both programs and the task are there", os.path.exists(L.EXE) and os.path.exists(L.GUI) and bool(L.task_xml(L.task_name())))
        uninstall(v2)
        log = L.DIR + r"\daemon.log"
        if os.path.exists(log):
            for l in open(log, encoding="utf-8", errors="replace").read().splitlines()[-25:]:
                print("    " + l[:220], flush=True)
    finally:
        L.cleanup(worker, before_path)


L.finish("update, ", main)
