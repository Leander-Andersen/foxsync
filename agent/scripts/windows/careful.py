r"""The MSI used once, slowly, the way a person uses it, while Microsoft Defender watches. Run as an ordinary test account
with no foxsync of its own, with the final release files:

  python -I careful.py <foxsync-<version>.msi> [--server <local test server> --old <folder of the older release>]

With --server (careful-run.py starts it on the other computer, never production) it also connects, syncs one made-up
Firefox profile, then one made-up Chrome and one made-up Edge profile (link, first upload, one download), and lets the
older version given with --old update itself to this one. The download is an older version made current again, so it
needs no second computer.

Nothing about Defender is read but its list of detections, and nothing is changed. At the first detection the run stops
where it is, leaves everything as it is and exits 3. Exit 0: no detection and every step worked; 1: a step failed;
2: refused to start.
"""
import argparse, json, os, re, shutil, subprocess, sys, time, urllib.request, winreg

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import realbox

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


ap = argparse.ArgumentParser()
ap.add_argument("msi")
ap.add_argument("--server")
ap.add_argument("--old")
a = ap.parse_args()
if bool(a.server) != bool(a.old) or os.path.exists(os.path.join(DIR, "foxsync.exe")):
    log("needs the MSI, an account without foxsync, and --server together with --old")
    sys.exit(2)
version = re.search(r"foxsync-([0-9][0-9a-z.-]*)\.msi$", os.path.basename(a.msi))
version = version and version.group(1)
pc = key = None
if a.server:
    pc = realbox.Computer()
    pc.prepare()   # refuses anything but the clean test account; makes the profiles
look("the start")

# a browser marks what it downloads; the copy is marked the same way
got = os.path.join(os.environ["USERPROFILE"], "Downloads", "foxsync-setup-sync.example.org.msi")
shutil.copyfile(a.msi, got)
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


def connect(name):
    """Connects this computer and returns foxsync's answer. The recovery key is kept, never printed."""
    global key
    rc, out = pc.enroll(a.server, name, key or "")
    found = re.search(r"fsrk1[a-z0-9-]+", out)
    key = key or (found and found.group(0))
    ok("connected (%s)" % name, rc == 0, re.sub(r"fsrk1[a-z0-9-]+", "<key>", out))


def foxsync(name, *args):
    rc, out = pc.run(*args)
    ok(name, rc == 0, re.sub(r"fsrk1[a-z0-9-]+", "<key>", out[-600:]))


if pc:
    pc.browse("firefox", [["first"], ["bm_add", "https://example.org/", "Example"]])
    connect("Work")
    foxsync("the Firefox profile is linked", "link", "firefox-main", "--new", "Made up")
    foxsync("first sync", "sync", "firefox-main")
    wait(300, "the first sync")


def chromium(name):
    """One made-up profile of Chrome or Edge: linked, uploaded, and once written to by a download."""
    _, udd = pc.chromium_dirs()[name]
    profile = os.path.join(udd, "Default")
    pc.in_chromium(name, [["bm_add", [[None, "Example", "https://example.org/"]]]])
    wait(60, name + " closed")
    foxsync(name + ": linked", "link", profile, "--new", "Made up " + name)
    foxsync(name + ": first upload", "sync", profile)
    wait(120, name + " first upload")
    lid = next(m["logical_id"] for m in pc.config()["mappings"] if m["family"] == name)
    first = pc.api(a.server, "GET", "/app/api/profiles/%s/layers/common/snapshots" % lid)["head"]
    pc.in_chromium(name, [["bm_add", [[None, "Later", "https://example.org/later"]]]])
    foxsync(name + ": a later upload", "sync", profile)
    foxsync(name + ": the first version made current again", "make-current", lid, "--layer", "common", "--snapshot", first, "--yes")
    foxsync(name + ": download", "sync", profile)
    wait(120, name + " download")
    tree = pc.in_chromium(name, [["tree"]])[0]
    ok(name + ": took the download", any(b.endswith("Example") for b in tree) and not any(b.endswith("Later") for b in tree), tree)
    ok(name + ": starts normally, nothing reset", not pc.was_reset(profile), pc.was_reset(profile))
    wait(120, name + " started again")


if pc:
    for name in pc.chromium_dirs():
        chromium(name)

# asked for now: the uninstall below takes the program away, and the older version is linked to the same synced profile
lid = pc and next(m["logical_id"] for m in pc.config()["mappings"] if m["family"] == "firefox")
run([os.path.join(DIR, "foxsync.exe"), "quit"], "quit")
ok("repair", run('msiexec /fomus "%s" /qn /norestart' % got, "repair") == 0)
wait(120, "the repair")
ok("uninstall", run('msiexec /x "%s" /qn /norestart' % got, "uninstall") == 0)
ok("no program and no startup entry left", not os.path.exists(os.path.join(DIR, "foxsync.exe")) and runvalue() is None)
os.remove(got)
if pc:
    pc.fresh_state()
    pc.put_programs(a.old)
    log("an older installation: " + pc.version())
    connect("Shop")
    foxsync("older version: linked", "link", "firefox-main", "--to", lid)
    foxsync("older version: background sync set up", "install-service")
    wait(120, "the older version")
    foxsync("the version to update to", "update-target", "--set", version)
    foxsync("update", "update")
    wait(600, "the update")
    ok("updated to the release", version in pc.version(), pc.version())
    pc.run("quit")
    pc.task("delete")
    pc.stop_all()
    log("profiles and foxsync folders put aside in " + pc.clear())
    look("the clean-up")
wait(300, "the end")
log("done, no detection%s" % ("" if not problems else ", failed: " + ", ".join(problems)))
sys.exit(1 if problems else 0)
