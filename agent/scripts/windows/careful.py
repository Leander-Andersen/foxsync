r"""The MSI used once, slowly, the way a person uses it, while Microsoft Defender watches. Run as an ordinary test account
with no foxsync of its own, with the final release files:

  python -I careful.py <foxsync-<version>.msi>

Nothing about Defender is read but its list of detections, and nothing is changed. At the first detection the run stops
where it is, leaves everything as it is and exits 3. Exit 0: no detection and every step worked; 1: a step failed;
2: refused to start. Not covered: connecting to a server, syncing and updating (they need a server and a signed release).
"""
import json, os, shutil, subprocess, sys, time, urllib.request, winreg

START = time.time()
DIR = os.path.join(os.environ["LOCALAPPDATA"], "foxsync")
LNK = os.path.join(os.environ["APPDATA"], r"Microsoft\Windows\Start Menu\Programs\foxsync.lnk")
RUN = r"Software\Microsoft\Windows\CurrentVersion\Run"
problems = []


def log(t):
    print("%s %s" % (time.strftime("%H:%M:%S"), t), flush=True)


def ok(name, good, detail=""):
    log(("PASS " if good else "FAIL ") + name + ("" if good else "  [%s]" % str(detail)[:600]))
    if not good:
        problems.append(name)


def look(step):
    cmd = ("Get-MpThreatDetection | Where-Object { $_.InitialDetectionTime -ge [DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime } | "
           "ForEach-Object { [string]$_.ThreatID + ' ' + $_.ProcessName + ' ' + ($_.Resources -join ' ') }") % START
    r = subprocess.run(["powershell", "-NoProfile", "-Command", cmd], capture_output=True, text=True)
    if r.returncode != 0:
        log("the list of detections could not be read: " + r.stderr[:300])
        sys.exit(2)
    if r.stdout.strip():
        log("DETECTION after: %s\n%s" % (step, r.stdout.strip()))
        sys.exit(3)


def wait(seconds, step):
    log("waiting %d s (%s)" % (seconds, step))
    for _ in range(seconds // 20):
        time.sleep(20)
        look(step)


def run(args, what):
    log("%s: %s" % (what, args if isinstance(args, str) else subprocess.list2cmdline(args)))
    return subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True, text=True, errors="replace", timeout=600).returncode


def runvalue():
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, RUN) as k:
            return winreg.QueryValueEx(k, "foxsync")[0]
    except OSError:
        return None


def page(method, path, body=None):
    with open(os.path.join(DIR, "ui-session.json"), encoding="utf-8") as f:
        base, token = json.load(f)["url"].split("/#t=")
    req = urllib.request.Request(base + "/local-api/" + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": "Bearer " + token, "Content-Type": "application/json", "Origin": base})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read() or b"{}")


if len(sys.argv) != 2 or os.path.exists(os.path.join(DIR, "foxsync.exe")):
    log("needs the MSI, and an account without foxsync")
    sys.exit(2)
look("the start")

# a browser marks what it downloads; the copy is marked the same way
got = os.path.join(os.environ["USERPROFILE"], "Downloads", "foxsync-setup-sync.example.org.msi")
shutil.copyfile(sys.argv[1], got)
with open(got + ":Zone.Identifier", "w") as f:
    f.write("[ZoneTransfer]\nZoneId=3\n")
wait(60, "the download")

rc = run('msiexec /i "%s" /qn /norestart' % got, "install")
ok("installed", rc == 0 and os.path.exists(os.path.join(DIR, "foxsync.exe")), rc)
wait(120, "the install")
ok("nothing starts at sign-in before the person says so", runvalue() is None, runvalue())

log("open it from the Start menu")
os.startfile(LNK)
wait(120, "the first start")
try:
    ok("the page answers", bool(page("GET", "status")))
    page("POST", "signin", {"on": True})
    ok("yes to start at sign-in: an ordinary startup app", str(runvalue()).endswith('foxsyncw.exe" tray'), runvalue())
except OSError as e:
    ok("the page answers", False, e)
wait(120, "the answer")

log("what signing in starts: %s" % runvalue())
if runvalue():
    subprocess.Popen(runvalue(), stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
wait(600, "running in the background")

run([os.path.join(DIR, "foxsync.exe"), "quit"], "quit")
ok("repair", run('msiexec /fomus "%s" /qn /norestart' % got, "repair") == 0)
wait(120, "the repair")
ok("uninstall", run('msiexec /x "%s" /qn /norestart' % got, "uninstall") == 0)
ok("no program and no startup entry left", not os.path.exists(os.path.join(DIR, "foxsync.exe")) and runvalue() is None)
os.remove(got)
wait(300, "the end")
log("done, no detection%s" % ("" if not problems else ", failed: " + ", ".join(problems)))
sys.exit(1 if problems else 0)
