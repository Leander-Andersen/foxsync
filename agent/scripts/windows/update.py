"""A real update from an older version with Microsoft Defender watching. Run by check-windows.py --update-from <commit>.

  python -I update.py <old commit> <new commit>

Installs the old version the way a user does, lets its background sync update itself from a local Worker, waits, and
reads what Defender found since the start. Defender is never changed: when it is off, or has exclusions that cover the
program folder, the run fails, because it would prove nothing. Uses this account's real Task Scheduler, registry and
folders like lifecycle.py, which holds the shared parts, and removes what it made.
"""
import importlib.util, json, os, sys, time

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


def found(since):
    """What Defender detected or did since then, from its event log (1006-1008, 1015-1019, 1116-1119)."""
    rc, out = L.ps("Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Windows Defender/Operational'; "
                   "StartTime = [DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime; "
                   "Id = 1006,1007,1008,1015,1016,1017,1018,1019,1116,1117,1118,1119 } -ErrorAction SilentlyContinue | "
                   "Sort-Object TimeCreated | ForEach-Object { '{0} {1} {2}' -f $_.TimeCreated.ToUniversalTime().ToString('HH:mm:ss'), "
                   "$_.Id, ($_.Message -replace '\\s+', ' ') }" % since)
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


def main():
    before_path, began, worker = L.reg("Environment", "Path"), int(time.time()), None
    d = defender()
    note("Defender: %s" % json.dumps(d))
    if not check("Defender is on, without exclusions", d["on"] and d["mode"] == "Normal" and not d["exclusions"], d):
        return
    if not L.account_is_free():
        return
    try:
        L.new_key()
        old, new = L.build("0.90.0", source("old", OLD)), L.build("0.90.1", source("new", NEW))
        worker, state, _ = L.start_worker()
        if not check("local Worker up", L.until(90, L.up) is not None):
            return
        L.publish("0.90.0", old, state)
        rc, o = L.install()
        if not check("the old version is installed", L.version() == "0.90.0" and os.path.exists(L.GUI), o):
            return
        L.enrol()
        task = next((t for t in (L.task_name(), "foxsync") if L.task_xml(t)), None)
        if not check("the old version has its task", task is not None):
            return
        note("task of the old version: " + ("one per account" if task != "foxsync" else "foxsync"))
        check("Defender found nothing before the update", not found(began), found(began))
        L.publish("0.90.1", new, state)   # the background sync looks for a new version when it starts
        L.start_task(task)
        first = L.until(20, L.daemons)
        check("the task starts the background sync", bool(first), L.running())
        updated = L.until(120, lambda: L.version() == "0.90.1")
        t = time.time()
        check("the background sync updated itself", bool(updated), L.version())
        check("the new background sync runs", bool(L.until(60, lambda: [p for p in L.daemons() if p[0] not in [q[0] for q in first]])), L.running())
        while time.time() - t < WATCH and not found(began):
            time.sleep(5)
        time.sleep(30 if found(began) else 0)   # Defender removes things some seconds after it reports
        hits = found(began)
        for h in hits:
            print("    " + h[:900], flush=True)
        check("Defender found nothing in %d s after the update" % (time.time() - t), not hits, "%d events" % len(hits))
        check("both programs are still there", os.path.exists(L.EXE) and os.path.exists(L.GUI), os.listdir(L.DIR) if os.path.exists(L.DIR) else "no folder")
        check("the background sync still runs", len(L.daemons()) == 1, L.running())
        check("the task is still there", any(L.task_xml(t) for t in (L.task_name(), "foxsync")))
        log = L.DIR + r"\daemon.log"
        if os.path.exists(log):
            for l in open(log, encoding="utf-8", errors="replace").read().splitlines()[-25:]:
                print("    " + l[:220], flush=True)
    finally:
        L.cleanup(worker, before_path)


L.finish("update, ", main)
