"""The second computer: a scratch Linux home. python3 -I lin.py first|back <browser> [logical id]"""
import json, os, re, subprocess, sys, time, urllib.request

W = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, W)
from cdp import Browser

PHASE, NAME = sys.argv[1], sys.argv[2]
HOME = W + "/linB"
FS = W + "/foxsync-linux"
UDD = HOME + "/.config/" + {"chrome": "google-chrome", "edge": "microsoft-edge", "brave": "BraveSoftware/Brave-Browser",
                            "vivaldi": "vivaldi", "opera": "opera", "operagx": "opera-gx"}[NAME]
ENV = dict(os.environ, FOXSYNC_HOME=HOME, HOME=HOME, FOXSYNC_NO_BROWSER="1", BROWSER="true", XDG_CONFIG_HOME=HOME + "/.config")
for k in ("DISPLAY", "WAYLAND_DISPLAY", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"):
    ENV.pop(k, None)
SERVER = "http://127.0.0.1:18600"


def chromium():
    os.environ.update(HOME=HOME, XDG_CONFIG_HOME=HOME + "/.config")
    return Browser("/usr/bin/chromium", UDD, ["--headless=new", "--disable-gpu"])


def fs(*args, **more):
    p = subprocess.run([FS, *args], env=dict(ENV, **more), capture_output=True, text=True, timeout=180, stdin=subprocess.DEVNULL)
    out = re.sub(r"fsrk1[a-z0-9-]+", "fsrk1<hidden>", p.stdout + p.stderr)
    print("  $ foxsync %s -> %d\n    %s" % (" ".join(args), p.returncode, out.strip().replace("\n", "\n    ")), flush=True)


def enroll():
    if os.path.exists(HOME + "/.config/foxsync/config.json"):
        return
    os.makedirs(HOME, exist_ok=True)
    key = open(W + "/rk.txt").read().strip()
    log = W + "/enrollB.log"
    with open(log, "w") as f:
        p = subprocess.Popen([FS, "enroll", "--server", SERVER, "--name", "SHOP", "--poll-interval", "1s"],
                             env=dict(ENV, FOXSYNC_RECOVERY_KEY=key), stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    m, end = None, time.time() + 30
    while not m and time.time() < end:
        time.sleep(0.5)
        m = re.search(r"code:\s+([A-Z0-9-]+)", open(log).read())
    urllib.request.urlopen(urllib.request.Request(SERVER + "/app/api/enrollments/approve", method="POST",
        data=json.dumps({"user_code": m.group(1)}).encode(),
        headers={"X-Dev-Email": "dev@localhost", "Content-Type": "application/json", "Origin": SERVER}), timeout=30)
    print("enroll ->", p.wait(90))


profile = UDD + ("/Default")
if PHASE == "first":
    b = chromium()
    time.sleep(8)
    b.quit()
    enroll()
    fs("link", profile, "--to", sys.argv[3], "--adopt")
    b = chromium()
    time.sleep(5)
    print("TREE=" + json.dumps(b.tree(), ensure_ascii=False))
    b.add([[None, "Back from " + NAME, "https://example.org/back"]])
    b.page(SERVER + "/policy?second")
    time.sleep(12)
    b.quit()
    fs("sync", profile)
    fs("status", profile)
