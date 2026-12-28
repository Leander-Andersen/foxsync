"""One browser on the Windows test computer: python -I win.py up|down <browser> <exe>. Everything under C:\\foxsync-test\\chromium13."""
import json, os, re, subprocess, sys, time, urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from cdp import Browser

PHASE, NAME, EXE = sys.argv[1], sys.argv[2], sys.argv[3]
BASE = r"C:\foxsync-test\chromium13"
HOME = BASE + r"\A"
FS = BASE + r"\foxsync.exe"
SERVER = "http://127.0.0.1:18600"
UDD = HOME + {"chrome": r"\AppData\Local\Google\Chrome\User Data", "edge": r"\AppData\Local\Microsoft\Edge\User Data",
              "brave": r"\AppData\Local\BraveSoftware\Brave-Browser\User Data", "vivaldi": r"\AppData\Local\Vivaldi\User Data",
              "opera": r"\AppData\Roaming\Opera Software\Opera Stable",
              "operagx": r"\AppData\Roaming\Opera Software\Opera GX Stable"}[NAME]
ENV = dict(os.environ, FOXSYNC_HOME=HOME, FOXSYNC_NO_BROWSER="1", BROWSER="true")
SINCE = int(time.time())
STATE = BASE + r"\start.txt"
if os.path.exists(STATE):
    SINCE = int(open(STATE).read())


def look(step):
    """Defender after each step. Read only. A detection on a test path ends the run; nothing more is changed."""
    time.sleep(8)
    cmd = ("Get-MpThreatDetection -ErrorAction SilentlyContinue | Where-Object { $_.InitialDetectionTime -ge "
           "[DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime -and (($_.Resources -join ' ') -match 'foxsync-test|Users\\\\devbox') } | "
           "ForEach-Object { '{0:HH:mm:ss} threat={1} by={2} on={3}' -f $_.InitialDetectionTime,$_.ThreatID,"
           "(Split-Path $_.ProcessName -Leaf),($_.Resources -join ' ') }" % SINCE)
    out = subprocess.run(["powershell", "-NoProfile", "-Command", cmd], capture_output=True, text=True, errors="replace",
                         timeout=90, stdin=subprocess.DEVNULL).stdout.strip()
    if out:
        print("DETECTION after step: %s\n%s" % (step, out), flush=True)
        os._exit(3)
    print("  [defender: clean after %s]" % step, flush=True)


def fs(*args):
    p = subprocess.run([FS, *args], env=ENV, capture_output=True, text=True, encoding="utf-8", errors="replace",
                       timeout=180, stdin=subprocess.DEVNULL)
    out = re.sub(r"fsrk1[a-z0-9-]+", "fsrk1<hidden>", p.stdout + p.stderr)
    print("  $ foxsync %s -> %d\n    %s" % (" ".join(args), p.returncode, out.strip().replace("\n", "\n    ")), flush=True)
    look("foxsync " + args[0])
    return p.returncode, p.stdout + p.stderr


def api(path, body):
    req = urllib.request.Request(SERVER + path, method="POST", data=json.dumps(body).encode(),
                                 headers={"X-Dev-Email": "dev@localhost", "Content-Type": "application/json", "Origin": SERVER})
    with urllib.request.urlopen(req, timeout=30) as r:
        return r.read()


def enroll():
    if os.path.exists(HOME + r"\AppData\Roaming\foxsync\config.json"):
        return
    log = BASE + r"\enroll.log"
    with open(log, "w") as f:
        p = subprocess.Popen([FS, "enroll", "--server", SERVER, "--name", "DESKTOP", "--poll-interval", "1s"],
                             env=ENV, stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    m, end = None, time.time() + 30
    while not m and time.time() < end:
        time.sleep(0.5)
        m = re.search(r"code:\s+([A-Z0-9-]+)", open(log, errors="replace").read())
    for path, body in (("/app/api/signup", {}), ("/app/api/admin/signups/dev@localhost/approve", {"name": "Alice"})):
        try:
            api(path, body)
        except Exception:
            pass
    api("/app/api/enrollments/approve", {"user_code": m.group(1)})
    rc = p.wait(90)
    key = re.search(r"fsrk1[a-z0-9-]+", open(log, errors="replace").read())
    if key:
        open(BASE + r"\rk.txt", "w").write(key.group(0))
    print("enroll -> %d" % rc)
    look("enroll")


def open_browser():
    b = Browser(EXE, UDD)
    time.sleep(8)
    print("  browser started; lockfile: %s" % os.path.exists(UDD + r"\lockfile"), flush=True)
    look("browser start " + NAME)
    return b


def lid():
    with open(HOME + r"\AppData\Roaming\foxsync\config.json") as f:
        return [m for m in json.load(f)["mappings"] if m["family"] == NAME][0]["logical_id"]


if not os.path.exists(STATE):
    open(STATE, "w").write(str(SINCE))
b = None
try:
    if PHASE == "up":
        b = open_browser()
        b.add([["Work " + NAME, "Example åø", "https://example.org/a"], [None, "Docs", "https://example.org/docs"],
               ["other", "Other one", "https://example.net/"]])
        s = b.page("chrome://settings/")
        b.js(s, "new Promise(r=>chrome.settingsPrivate.setPref('bookmark_bar.show_on_all_tabs',true,'',r))")
        b.page(SERVER + "/policy")
        time.sleep(20)
        profile = UDD if NAME.startswith("opera") and not os.path.isdir(UDD + r"\Default") else UDD + r"\Default"
        fs("profiles")
        enroll()
        fs("link", profile, "--new", "Sync " + NAME)
        print("== push with the browser OPEN")
        fs("push", profile)
        b.quit()
        b = None
        look("browser closed")
        time.sleep(15)
        print("== browser CLOSED")
        fs("profiles")
        fs("push", profile)
        fs("status", profile)
        print("LID=" + lid())
    else:
        profile = UDD if NAME.startswith("opera") and not os.path.isdir(UDD + r"\Default") else UDD + r"\Default"
        fs("sync", profile)
        time.sleep(10)
        b = open_browser()
        print("TREE=" + json.dumps(b.tree()))
        print("== sync with the browser OPEN")
        fs("sync", profile)
        b.quit()
        b = None
        look("browser closed")
finally:
    if b:
        b.quit()
