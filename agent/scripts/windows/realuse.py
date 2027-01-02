"""Real use of the Windows program, before a release: the MSI on the test computer, real Firefox and Waterfox with made-up
profiles, a second (Linux) computer here, a local server reached through the tunnel. Never production.

  python3 -I agent/scripts/windows/realuse.py --ssh <ssh config> --host <alias> --addon <some add-on .xpi> [--parts main,update] [--port 36500]

Needs here: go, wixl/msitools, openssl, Firefox, Waterfox (its program, not the sandbox), Playwright in ui/.
The programs are built from this tree with a key made for the run. Ends with a table: works / does not / not tried.
Stops everything at the first thing Microsoft Defender finds (exit 3): nothing is cleaned up, nothing is tried again.
"""
import argparse, base64, fcntl, json, os, re, shutil, subprocess, sys, tarfile, io, time, traceback, urllib.request

HERE = os.path.dirname(os.path.abspath(__file__))
AGENT = os.path.dirname(os.path.dirname(HERE))
REPO = os.path.dirname(AGENT)
sys.path.insert(0, HERE)
import realbox

ap = argparse.ArgumentParser()
ap.add_argument("--ssh", required=True)
ap.add_argument("--host", required=True, help="the ssh alias of the test computer; its user in the ssh config is the test account")
ap.add_argument("--addon", required=True)
ap.add_argument("--parts", default="main,update,chromium")
ap.add_argument("--browsers", default="chrome,edge,brave")
ap.add_argument("--port", type=int, default=20500)
ap.add_argument("--work", default=os.path.expanduser("~/.cache/foxsync-realuse"))
ap.add_argument("--waterfox", default=os.path.expanduser("~/.local/share/flatpak/app/net.waterfox.waterfox/current/active/files/opt/waterfox/waterfox"))
A = ap.parse_args()
W = os.path.join(A.work, time.strftime("run-%m%d-%H%M%S"))
SERVER = "http://127.0.0.1:%d" % A.port
NEW, NEWER, OLD = "0.14.0-b.90", "0.14.0-b.91", "0.13.0-b.3"
KINDS = ("firefox", "waterfox")
ROWS = []
os.makedirs(W + "/shots")
os.environ["PATH"] = os.path.expanduser("~/.local/go/bin") + ":" + os.environ["PATH"]


class Detection(Exception):
    pass


class Done(Exception):
    """Only the Chrome family was asked for, and it is done."""


def log(t):
    print("%s %s" % (time.strftime("%H:%M:%S"), t), flush=True)


def row(area, result, note=""):
    ROWS.append((area, result, note))
    log("== %-9s %s  %s" % (result, area, note[:600]))


def check(area, good, detail=""):
    row(area, "works" if good else "DOES NOT", "" if good else str(detail))
    return good


def sh(cmd, cwd=None, env=None, timeout=900):
    p = subprocess.run(cmd, cwd=cwd, env=env, capture_output=True, text=True, errors="replace", timeout=timeout, stdin=subprocess.DEVNULL)
    if p.returncode:
        raise RuntimeError("%s\n%s" % (cmd, (p.stdout + p.stderr)[-3000:]))
    return p.stdout


# --- builds, signed with a key of this run ---

def build(version, tree, out):
    os.makedirs(out, exist_ok=True)
    agent = tree + "/agent"
    overlay = out + "/overlay.json"
    with open(overlay, "w") as f:
        json.dump({"Replace": {agent + "/internal/release/pubkey.pem": W + "/pub.pem"}}, f)
    sh(["go", "run", "./cmd/foxsync/gen", version], cwd=agent)
    try:
        for name, goos, arch, flags in (("foxsync-windows-amd64.exe", "windows", "amd64", ""), ("foxsyncw-windows-amd64.exe", "windows", "amd64", " -H=windowsgui"),
                                        ("foxsync-linux-amd64", "linux", "amd64", "")):
            sh(["go", "build", "-overlay", overlay, "-trimpath", "-ldflags", "-X main.version=%s -X main.commit=realuse%s" % (version, flags),
                "-o", out + "/" + name, "./cmd/foxsync"], cwd=agent, env=dict(os.environ, GOOS=goos, GOARCH=arch, CGO_ENABLED="0"))
    finally:
        os.remove(agent + "/cmd/foxsync/rsrc_windows_amd64.syso")
    return out


def msi(version, programs):
    d = W + "/msi-" + version
    os.makedirs(d)
    for n in os.listdir(programs):
        if n.startswith("foxsync"):
            shutil.copy(programs + "/" + n, d)
    for arch in ("arm64", "armv7"):   # the Linux packages for these are not looked at here
        with open(d + "/foxsync-linux-" + arch, "wb") as f:
            f.write(b"\x7fELFx")
    sh(["bash", AGENT + "/scripts/installers.sh", d, version, W + "/sign.pem", W + "/pub.pem"])
    return "%s/foxsync-%s.msi" % (d, version)


def publish(version, programs):
    d = "%s/dist/%s" % (W, version)
    os.makedirs(d)
    names = ("foxsync-linux-amd64", "foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe")
    files = {}
    for n in names:
        shutil.copy(programs + "/" + n, d)
        files[n] = {"sha256": sh(["sha256sum", d + "/" + n]).split()[0], "size": os.path.getsize(d + "/" + n)}
    with open(d + "/manifest.json", "w") as f:
        json.dump({"version": version, "files": files, "published_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())}, f)
    sh(["openssl", "pkeyutl", "-sign", "-rawin", "-inkey", W + "/sign.pem", "-in", d + "/manifest.json", "-out", d + "/sig.bin"])
    with open(d + "/manifest.json.sig", "w") as f:
        f.write(base64.b64encode(open(d + "/sig.bin", "rb").read()).decode() + "\n")
    sh(["bash", AGENT + "/scripts/linux-manifest.sh", d, W + "/sign.pem", W + "/pub.pem"])
    puts = []
    for n in names:
        puts += ["agent/%s/%s" % (version, n), d + "/" + n, "application/octet-stream"]
    for n in ("manifest.json", "manifest.json.sig", "manifest-linux.json", "manifest-linux.json.sig"):
        puts += ["agent/%s/%s" % (version, n), d + "/" + n, "application/json"]
    for n in ("manifest.json", "manifest.json.sig"):
        puts += ["agent/" + n, d + "/" + n.replace("manifest", "manifest-linux"), "application/json"]
    sh(["node", AGENT + "/scripts/r2put.mjs", REPO + "/worker", W + "/worker/wstate", *puts])
    time.sleep(31)   # the Worker keeps the list of releases for 30 s


def worker(action):
    pub = "".join(l for l in open(W + "/pub.pem").read().split("\n") if l and not l.startswith("-"))
    sh(["bash", AGENT + "/scripts/sign-policy.sh", REPO + "/policy/default.json", W + "/sign.pem", W + "/pub.pem", W + "/policy.sig"])
    env = dict(os.environ, FOXSYNC_E2E_DIR=W + "/worker", FOXSYNC_E2E_PORT=str(A.port),
               FOXSYNC_E2E_EXTRA_VARS="--var RELEASE_PUBKEY:%s --var POLICY_SIG:%s" % (pub, "".join(open(W + "/policy.sig").read().split())))
    sh(["bash", AGENT + "/scripts/e2e-worker.sh", action], env=env)


# --- the test computer ---

SSH = ["-F", A.ssh, "-o", "ControlMaster=no", "-o", "ControlPath=none"]


class Box:
    def __init__(self):
        self.dir = "fxreal/" + os.path.basename(W)
        sh(["ssh", *SSH, A.host, "cmd /c mkdir %s" % self.dir.replace("/", "\\")])
        self.home_dir = sh(["ssh", *SSH, A.host, "cmd /c echo %USERPROFILE%"]).strip()
        user = next(l.split(None, 1)[1] for l in sh(["ssh", "-G", "-F", A.ssh, A.host]).split("\n") if l.startswith("user "))
        self.win = self.home_dir + "\\" + self.dir.replace("/", "\\")
        self.send(HERE + "/realbox.py", "realbox.py")
        self.p = subprocess.Popen(["ssh", *SSH, A.host, "python -I -u %s\\realbox.py" % self.dir.replace("/", "\\")],
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True, errors="replace")
        self.call("init", {}, user)

    def send(self, local, name):
        sh(["scp", "-q", *SSH, local, "%s:%s/%s" % (A.host, self.dir, name)])
        return self.win + "\\" + name

    def call(self, m, *a, **k):
        self.p.stdin.write(json.dumps({"m": m, "a": a, "k": k}) + "\n")
        self.p.stdin.flush()
        while True:
            line = self.p.stdout.readline()
            if not line:
                raise RuntimeError("the connection to the test computer ended at " + m)
            if line.startswith("@"):
                r = json.loads(line[1:])
                if "error" in r:
                    raise RuntimeError("%s%s: %s" % (m, a, r["error"]))
                return r["ok"]

    def __getattr__(self, m):
        return lambda *a, **k: self.call(m, *a, **k)

    def look(self, where):
        found = self.call("detections")
        if found:
            with open(W + "/DETECTION.txt", "w") as f:
                f.write("after: %s\n%s\n" % (where, found))
            log("DEFENDER DETECTION after %s:\n%s" % (where, found))
            raise Detection(where)


def ran(computer, area, *args, **k):
    rc, out = computer.run(*args, **k)
    if rc:
        row(area, "DOES NOT", "foxsync %s -> %d: %s" % (" ".join(args), rc, out.strip()[-500:]))
    return rc == 0, out


def until(seconds, what):
    end = time.time() + seconds
    while True:
        v = what()
        if v or time.time() > end:
            return v
        time.sleep(3)


def admin(method, path, body=None):
    req = urllib.request.Request(SERVER + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"X-Dev-Email": "dev@localhost", "Content-Type": "application/json", "Origin": SERVER})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read() or b"{}")


def pages(box, step):
    rc, out = box.run("gui", "--no-open")
    m = re.search(r"http://127\.0\.0\.1:(\d+)/#c=\w+", out)
    if not m:
        raise RuntimeError("no address from foxsync gui: " + out)
    port = m.group(1)
    tunnel = subprocess.Popen(["ssh", *SSH, "-N", "-L", "%s:127.0.0.1:%s" % (port, port), A.host])
    try:
        time.sleep(4)
        out = sh(["node", HERE + "/realpages.mjs", m.group(0), W + "/shots", step], timeout=200)
        return json.loads(out.strip().split("\n")[-1])
    finally:
        tunnel.terminate()


# --- the parts ---

def connect(box, lin):
    """Profiles on both computers, the MSI installed, both connected and linked. Returns {kind: synced profile id}."""
    for kind in KINDS:
        box.add_addon(kind, box.addon)
        a = box.browse(kind, [["first"], ["bm_add", "https://example.org/w1", "w1"], ["visit", "https://example.org/hw1"],
                             ["pref_set", "browser.toolbars.bookmarks.visibility", "always"]])
        log("%s on Windows: %s, add-ons %s" % (kind, a, box.browse(kind, [["addons"]])))
    rc, out = box.enroll(SERVER, "Work")
    key = re.search(r"fsrk1[a-z0-9-]+", out)
    check("connect the Windows computer", rc == 0 and key, out)
    box.key = key.group(0)
    lids = {}
    for kind in KINDS:
        ok1, _ = ran(box, kind + ": link", "link", kind + "-main", "--new", kind.title() + " work")
        ok2, out = ran(box, kind + ": first sync", "push", kind + "-main")
        lids[kind] = next((m["logical_id"] for m in box.config()["mappings"] if kind in m["path"].lower()), None)
        check(kind + ": link and first upload", ok1 and ok2 and lids[kind], out)
    for kind in KINDS:
        lin.browse(kind, [["first"]])
    rc, out = lin.enroll(SERVER, "Shop", key.group(0))
    check("connect the Linux computer with the recovery key", rc == 0, out)
    for kind in KINDS:
        ran(lin, kind + ": link on Linux", "link", kind + "-main", "--to", lids[kind])
        ran(lin, kind + ": pull on Linux", "pull", kind + "-main")
        ran(lin, kind + ": restore on Linux", "restore", kind + "-main")
    return lids


def both_ways(box, lin):
    pref = "browser.toolbars.bookmarks.visibility"
    for kind in KINDS:
        got = lin.browse(kind, [["bm_has", "https://example.org/w1"], ["visited", "https://example.org/hw1"], ["pref_get", pref], ["addons"]])
        check(kind + ": bookmarks Windows -> Linux", got[0] == "w1", got)
        check(kind + ": history Windows -> Linux", got[1] is True, got)
        check(kind + ": settings Windows -> Linux", got[2] == "always", got)
        check(kind + ": add-on Windows -> Linux", "uBlock0@raymondhill.net" in got[3], got)
        lin.browse(kind, [["bm_add", "https://example.org/l1", "l1"], ["visit", "https://example.org/hl1"], ["pref_set", pref, "never"]])
        ran(lin, kind + ": sync on Linux", "sync", kind + "-main")
        ran(box, kind + ": sync on Windows", "sync", kind + "-main")
        got = box.browse(kind, [["bm_has", "https://example.org/l1"], ["visited", "https://example.org/hl1"], ["pref_get", pref], ["bm_has", "https://example.org/w1"], ["addons"]])
        check(kind + ": bookmarks Linux -> Windows", got[0] == "l1" and got[3] == "w1", got)
        check(kind + ": history Linux -> Windows", got[1] is True, got)
        check(kind + ": settings Linux -> Windows", got[2] == "never", got)
        check(kind + ": add-on still there on Windows", "uBlock0@raymondhill.net" in got[4], got)
        box.look(kind + " both ways")


def arrives(lin, kind, url):
    lin.run("sync", kind + "-main")
    return lin.browse(kind, [["bm_has", url]])[0] is not None


def background(box, lin):
    box.spawn("gui", "--no-open")
    check("opening foxsync starts the background sync", until(40, lambda: len(box.procs()) >= 2), box.procs())
    for kind in KINDS:
        box.browse(kind, [["bm_add", "https://example.org/bg", "bg"]])
        time.sleep(30)
        check(kind + ": the background sync uploads after the browser closes", arrives(lin, kind, "https://example.org/bg"))
    box.look("background sync")
    ran(box, "pause", "pause")
    box.browse("firefox", [["bm_add", "https://example.org/paused", "p"]])
    time.sleep(30)
    held = not arrives(lin, "firefox", "https://example.org/paused")
    ran(box, "resume", "resume")
    came = until(150, lambda: arrives(lin, "firefox", "https://example.org/paused"))
    check("pause holds the upload back and resume sends it", held and came, "held=%s, arrived after resume=%s" % (held, came))
    ran(box, "quit", "quit")
    check("quit leaves nothing of foxsync running", until(20, lambda: not box.procs()), box.procs())
    box.spawn("gui", "--no-open")
    check("open again: the background sync is back", until(40, lambda: len(box.procs()) >= 2), box.procs())
    box.look("quit and open")


def conflict(box, lin):
    pref = "browser.toolbars.bookmarks.visibility"
    box.run("quit")
    for kind in KINDS:
        box.browse(kind, [["pref_set", pref, "always"]])
        time.sleep(2)
        lin.browse(kind, [["pref_set", pref, "newtab"]])
        ran(box, kind + ": conflict push", "sync", kind + "-main")
        ran(lin, kind + ": conflict merge", "sync", kind + "-main")
        ran(box, kind + ": conflict pull", "sync", kind + "-main")
        a, b = box.browse(kind, [["pref_get", pref]])[0], lin.browse(kind, [["pref_get", pref]])[0]
        _, listed = lin.run("conflicts")
        check(kind + ": a conflict ends with the same value on both and is listed", a == b and pref in listed, "windows=%s linux=%s %s" % (a, b, listed[-600:]))
    box.look("conflict")


def older(box, lin, lids):
    for kind in KINDS:
        def heads():
            out = {}
            for layer in ("common", kind):
                try:
                    got = admin("GET", "/app/api/profiles/%s/layers/%s/snapshots" % (lids[kind], layer))
                    out[layer] = (got.get("snapshots") or got.get("items") or [{}])[0].get("id")
                except urllib.error.HTTPError:
                    out[layer] = None
            return out
        box.run("sync", kind + "-main")
        before = heads()
        box.browse(kind, [["bm_add", "https://example.org/undo", "undo"]])
        ran(box, kind + ": upload before going back", "sync", kind + "-main")
        changed = [l for l, v in heads().items() if v != before[l] and before[l]]
        for layer in changed:
            ran(box, kind + ": make current", "make-current", lids[kind], "--layer", layer, "--snapshot", before[layer], "--yes")
        for c in (box, lin):
            c.run("sync", kind + "-main")
        a, b = box.browse(kind, [["bm_has", "https://example.org/undo"], ["bm_has", "https://example.org/w1"]]), lin.browse(kind, [["bm_has", "https://example.org/undo"]])
        check(kind + ": an older version made current again reaches both", changed and a == [None, "w1"] and b == [None],
              "layers changed %s, windows %s, linux %s" % (changed, a, b))
    box.look("older version")


def doctor(box):
    box.spawn("gui", "--no-open")
    time.sleep(10)
    rc, out = box.run("doctor")
    check("foxsync doctor finds no fault", not re.search(r"^\s*FAIL", out, re.M) and rc in (0, 1), out[-1500:])


def the_pages(box):
    got = pages(box, "switch")
    run, choice, _ = box.startup()
    check("Settings: the sign-in switch adds the startup entry", run and choice == "on" and got["ok"], (run, choice, got["problems"]))
    box.drop_run()
    got = pages(box, "repair")
    run, _, _ = box.startup()
    check("Repair page: puts a missing startup entry back", run and got["ok"], (run, got["problems"]))
    got = pages(box, "all")
    check("the pages open without errors (profiles, conflicts, this computer, computers, account, settings, privacy)", got["ok"] and len(got["seen"]) == 7, got["problems"])
    with open(W + "/pages.json", "w") as f:
        json.dump(got["seen"], f, indent=1)
    stored = got["seen"].get("Account", "") + got["seen"].get("Settings", "") + got["seen"].get("Profiles", "")
    check("storage use is shown", re.search(r"\b\d+(\.\d+)?\s?(B|kB|KB|MB)\b", stored), "no size on Account, Settings or Profiles")
    box.look("pages")


def updates(box, lin, built):
    publish(NEWER, built[NEWER])
    ran(lin, "lock the newer version", "update-target", "--set", NEWER)
    for state in ("on", "off", "unasked"):
        box.run("quit")
        box.put_programs(box.exes[NEW])
        box.spawn("gui", "--no-open")
        time.sleep(6)
        if state == "unasked":
            box.drop_run() if box.startup()[0] else None
            box.forget_choice()
        else:
            box.page("POST", "signin", {"on": state == "on"})
        until(30, lambda: len(box.procs()) >= 2)
        before, pids = box.startup(), sorted(p for _, p in box.procs())
        rc, out = box.run("update")
        time.sleep(45)
        after, now = box.startup(), sorted(p for _, p in box.procs())
        check("update %s -> %s while running, sign-in %s" % (NEW, NEWER, state),
              rc == 0 and NEWER in box.version() and before == after and now and now != pids,
              "rc=%d %s; version %s; startup %s -> %s; processes %s -> %s" % (rc, out[-300:], box.version(), before, after, pids, now))
        box.look("update, sign-in " + state)
    # a quiet MSI install over the running program, the way an administrator's tool does it for the person
    box.run("quit")
    box.put_programs(box.exes[NEW])
    box.spawn("gui", "--no-open")
    until(30, lambda: len(box.procs()) >= 2)
    before = sorted(p for _, p in box.procs())
    rc = box.msiexec("/i", box.msis[NEWER])
    time.sleep(90)
    now = sorted(p for _, p in box.procs())
    check("quiet MSI over the running program: installed, and the background sync is the new one",
          rc in (0, 3010) and NEWER in box.version() and now and not set(now) & set(before), "rc=%s, %s, processes %s -> %s" % (rc, box.version(), before, now))
    box.look("quiet upgrade")


def old_updates(box, lin):
    """An existing 0.13.0-b.3 install (programs plus its scheduled task) updating itself."""
    box.run("quit")
    box.msiexec("/x", box.msis[NEWER])
    box.task("delete")
    box.fresh_state()
    box.put_programs(box.exes[OLD])
    rc, out = box.enroll(SERVER, "Old", box.key)
    ran(box, "0.13.0-b.3: link", "link", "firefox-main", "--to", box.lid)
    ran(box, "0.13.0-b.3: install-service", "install-service")
    for state in ("on", "off", "unasked"):
        box.put_programs(box.exes[OLD])
        if state == "unasked":
            box.task("delete")
        else:
            box.run("install-service")
            box.task("enable" if state == "on" else "disable")
        was = box.version()
        box.spawn("daemon")
        time.sleep(1)
        before, pids = box.startup(), sorted(p for _, p in box.procs())
        # the old background sync updates itself; where it has not by then, the person's "update" does
        by_itself = until(90, lambda: NEWER in box.version())
        rc, out = (0, "") if by_itself else box.run("update")
        time.sleep(60)
        after, now = box.startup(), sorted(p for _, p in box.procs())
        name = "update 0.13.0-b.3 -> %s while running, old task %s" % (NEWER, {"on": "on", "off": "switched off", "unasked": "absent"}[state])
        check(name, OLD in was and rc == 0 and NEWER in box.version() and after[0] is None and bool(before[2]) == bool(after[2]) and now and now != pids,
              "was %s; by itself %s; rc=%d %s; version %s; startup %s -> %s; processes %s -> %s" % (was, by_itself, rc, out[-300:], box.version(), before, after, pids, now))
        if ROWS[-1][1] == "works":
            log("   updated %s" % ("by itself" if by_itself else "with the update command"))
        box.look("update from 0.13.0-b.3, task " + state)
        box.run("quit")
        box.stop_all()


def old_msi(box, lin, built):
    """The new MSI installed quietly over a running 0.13.0-b.3 (installed by its script: no MSI entry, no `quit`)."""
    publish(OLD, built[OLD])
    box.run("quit")
    box.msiexec("/x", box.msis[NEWER])
    box.msiexec("/x", box.msis[NEW])
    box.task("delete")
    box.stop_all()
    box.fresh_state("before-old-msi")
    box.put_programs(box.exes[OLD])
    ran(lin, "hold the old version where it is", "update-target", "--set", OLD)
    box.enroll(SERVER, "Older", box.key)
    ran(box, "0.13.0-b.3 before the MSI: link", "link", "firefox-main", "--to", box.lid)
    box.run("install-service")
    box.task("enable")
    box.spawn("daemon")
    time.sleep(10)
    was, pids = box.version(), sorted(p for _, p in box.procs())
    rc = box.msiexec("/i", box.msis[NEW])
    time.sleep(90)
    now = sorted(p for _, p in box.procs())
    check("quiet MSI over a running 0.13.0-b.3: installed, and the background sync is the new one",
          OLD in was and pids and rc in (0, 3010) and NEW in box.version() and now and not set(now) & set(pids),
          "was %s; rc=%s; now %s; processes %s -> %s; startup %s" % (was, rc, box.version(), pids, now, box.startup()))
    box.look("quiet MSI over the old version")
    box.run("quit")
    box.stop_all()


def chromium_part(box, built):
    import realchromium
    realchromium.run(sys.modules[__name__], box, built)


def main():
    log("run folder " + W)
    sh(["openssl", "genpkey", "-algorithm", "ed25519", "-out", W + "/sign.pem"])
    sh(["openssl", "pkey", "-in", W + "/sign.pem", "-pubout", "-out", W + "/pub.pem"])
    head = sh(["git", "-C", REPO, "log", "--oneline", "-1"]).strip()
    log("code: " + head)
    built = {NEW: build(NEW, REPO, W + "/b/" + NEW), NEWER: build(NEWER, REPO, W + "/b/" + NEWER)}
    os.makedirs(W + "/old")
    tar = subprocess.run(["git", "-C", REPO, "archive", "v" + OLD], capture_output=True, check=True).stdout
    tarfile.open(fileobj=io.BytesIO(tar)).extractall(W + "/old", filter="data")
    built[OLD] = build(OLD, W + "/old", W + "/b/" + OLD)
    msis = {v: msi(v, built[v]) for v in (NEW, NEWER)}
    os.makedirs(W + "/worker")
    worker("start")
    reverse = box = None
    stop = False
    try:
        publish(NEW, built[NEW])
        reverse = subprocess.Popen(["ssh", *SSH, "-o", "ExitOnForwardFailure=yes", "-N", "-R", "%d:127.0.0.1:%d" % (A.port, A.port), A.host])
        box = Box()
        box.look("the start")
        box.addon = box.send(A.addon, "addon.xpi")
        box.msis = {v: box.send(p, os.path.basename(p)) for v, p in msis.items()}
        box.exes = {}
        for v, d in built.items():
            sh(["ssh", *SSH, A.host, "cmd /c mkdir %s\\%s" % (box.dir.replace("/", "\\"), v)])
            for n in ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"):
                box.send(d + "/" + n, v + "/" + n)
            box.exes[v] = box.win + "\\" + v
        linhome = W + "/lin"
        os.makedirs(linhome + "/h")
        lin = realbox.Computer(linhome, built[NEW] + "/foxsync-linux-amd64", {"firefox": [shutil.which("firefox")], "waterfox": [A.waterfox]},
                               extra={"HOME": linhome + "/h", "FOXSYNC_TEST": "1", "FOXSYNC_TEST_KEY_POLL_MS": "300", "FOXSYNC_TEST_ENROLL_POLL_MS": "300"})
        parts = A.parts.split(",")
        if not {"main", "update", "oldmsi"} & set(parts):
            chromium_part(box, built)
            raise Done()
        box.prepare()
        lin.prepare()
        rc = box.msiexec("/i", box.msis[NEW])
        check("quiet MSI install in the person's own context", rc == 0 and NEW in box.version(), "rc=%s %s" % (rc, box.version()))
        box.look("MSI install")
        lids = connect(box, lin)
        box.lid = lids["firefox"]
        if "main" in parts:
            for part in (lambda: both_ways(box, lin), lambda: background(box, lin), lambda: conflict(box, lin), lambda: older(box, lin, lids),
                         lambda: doctor(box), lambda: the_pages(box)):
                try:
                    part()
                except Detection:
                    raise
                except Exception as e:
                    row("a step broke off", "DOES NOT", "%s\n%s" % (e, traceback.format_exc()[-900:]))
        if "update" in parts:
            updates(box, lin, built)
            old_updates(box, lin)
        if {"update", "oldmsi"} & set(parts):
            old_msi(box, lin, built)
        if "chromium" in parts:
            box.run("quit")
            chromium_part(box, built)
    except Done:
        pass
    except Detection:
        stop = True
    except Exception as e:
        row("the run broke off", "DOES NOT", "%s\n%s" % (e, traceback.format_exc()[-1500:]))
    finally:
        if box and not stop and {"main", "update", "oldmsi"} & set(A.parts.split(",")):
            try:
                box.run("quit")
                box.msiexec("/x", box.msis[NEW])
                box.msiexec("/x", box.msis[NEWER])
                box.task("delete")
                box.stop_all()
                log("the test account's profiles and foxsync folders were put aside in %s" % box.clear())
                box.look("the end")
            except Detection:
                stop = True
            except Exception as e:
                log("cleaning up on the test computer: %s" % e)
        if box:
            box.p.stdin.close()
        if reverse:
            reverse.terminate()
        worker("stop")
        for r in ("the MSI's window clicked by a person", "the tray icon on a signed-in desktop", "start at a real sign-in", "connecting through the setup page"):
            row(r, "not tried")
        table = "\n".join("%-9s %s%s" % (r, a, "" if r != "DOES NOT" else "  [%s]" % " ".join(n.split())[:400]) for a, r, n in ROWS)
        with open(W + "/table.txt", "w") as f:
            f.write("code: %s\n%s\n" % (head, table))
        print("\n" + table + "\n\ntable and pictures: " + W)
    sys.exit(3 if stop else 1 if any(r == "DOES NOT" for _, r, _ in ROWS) else 0)


if __name__ == "__main__":
    sys.modules["realuse"] = sys.modules[__name__]
    with open("/tmp/foxsync-%s.lock" % A.host, "a") as lock:   # one run at a time on a test computer
        fcntl.flock(lock, fcntl.LOCK_EX)
        main()
