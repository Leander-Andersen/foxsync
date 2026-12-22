"""One real end-to-end sync on Windows: a local Worker, two made-up foxsync computers, headless Firefox or Waterfox.
Run on the Windows test computer by agent/scripts/check-windows.py (through run.py).

  python -I e2e.py firefox|waterfox [worker port]

A real browser makes the data on computer A (a bookmark, a setting), foxsync syncs it to computer B, and the same
browser then reads it on B through its own APIs. Then the other direction. Everything stays under C:\\foxsync-test;
the Worker listens on 127.0.0.1 only. Exit status 0 when every check passed.
"""
import json, os, re, shutil, socket, subprocess, sys, time, urllib.request

BROWSER = sys.argv[1] if len(sys.argv) > 1 else "firefox"
EXE, ROOTDIR = {"firefox": (r"C:\Program Files\Mozilla Firefox\firefox.exe", r"Mozilla\Firefox"),
                "waterfox": (r"C:\Program Files\Waterfox\waterfox.exe", r"Waterfox")}[BROWSER]
BASE = r"C:\foxsync-test"
REPO = BASE + r"\repo"
WORKER = REPO + r"\worker"
RUN = BASE + r"\e2e\%s-%s" % (BROWSER, time.strftime("%H%M%S"))
FS = BASE + r"\bin\foxsync.exe"
PORT = int(sys.argv[2]) if len(sys.argv) > 2 else 8799
SERVER = "http://127.0.0.1:%d" % PORT
NODE = r"C:\Program Files\nodejs\node.exe"
WRANGLER = WORKER + r"\node_modules\wrangler\bin\wrangler.js"
results = []


def check(name, ok, detail=""):
    results.append(ok)
    print("%s %s%s" % ("PASS" if ok else "FAIL", name, "" if ok else "  -> " + str(detail)[-600:]), flush=True)
    return ok


def env(home, **more):
    e = dict(os.environ, FOXSYNC_HOME=home, FOXSYNC_NO_BROWSER="1", BROWSER="true", FOXSYNC_TEST="1",
             FOXSYNC_TEST_KEY_POLL_MS="300", FOXSYNC_TEST_ENROLL_POLL_MS="300", WRANGLER_SEND_METRICS="false")
    e.update(more)
    return e


def foxsync(home, *args, **more):
    p = subprocess.run([FS, *args], env=env(home, **more), capture_output=True, text=True, encoding="utf-8",
                       errors="replace", timeout=180, stdin=subprocess.DEVNULL)
    out = re.sub(r"fsrk1[a-z0-9-]+", "fsrk1<hidden>", p.stdout + p.stderr)
    print("  $ foxsync %s -> %d\n    %s" % (" ".join(args), p.returncode, out.strip().replace("\n", "\n    ")), flush=True)
    return p.returncode, out


def api(method, path, body=None):
    req = urllib.request.Request(SERVER + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"X-Dev-Email": "dev@localhost", "Content-Type": "application/json", "Origin": SERVER})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read() or b"{}")


def enroll(home, name, **more):
    log = home + r"\enroll.log"
    with open(log, "w") as f:
        p = subprocess.Popen([FS, "enroll", "--server", SERVER, "--name", name, "--poll-interval", "1s"],
                             env=env(home, **more), stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    code, end = None, time.time() + 30
    while not code and time.time() < end and p.poll() is None:
        time.sleep(0.3)
        m = re.search(r"code:\s+([A-Z0-9-]+)", open(log, errors="replace").read())
        code = m and m.group(1)
    if code:
        for path, body in (("/app/api/signup", {}), ("/app/api/admin/signups/dev@localhost/approve", {"name": "Alice"})):
            try:
                api("POST", path, body)
            except Exception:
                pass   # already signed up
        api("POST", "/app/api/enrollments/approve", {"user_code": code})
    try:
        rc = p.wait(90)
    except subprocess.TimeoutExpired:
        p.kill()
        rc = -1
    text = open(log, errors="replace").read()
    check("enroll " + name, rc == 0, text)
    return text


class Browser:
    """The real browser, headless, driven through Marionette, and closed through its own quit."""

    def __init__(self, profile):
        self.profile, self.n, self.buf = profile, 0, b""
        portfile = profile + r"\MarionetteActivePort"
        if os.path.exists(portfile):
            os.remove(portfile)
        self.proc = subprocess.Popen([EXE, "--headless", "--no-remote", "--wait-for-browser", "--marionette",
                                      "--remote-allow-system-access", "--profile", profile],
                                     env=dict(os.environ, MOZ_HEADLESS="1", MOZ_REMOTE_ALLOW_SYSTEM_ACCESS="1"), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            end = time.time() + 60
            while time.time() < end and not (os.path.exists(portfile) and open(portfile).read().strip()):
                time.sleep(0.3)
            self.sock = socket.create_connection(("127.0.0.1", int(open(portfile).read().strip())), 30)
            self.read()
            self.cmd("WebDriver:NewSession", {})
            self.cmd("Marionette:SetContext", {"value": "chrome"})
        except BaseException:
            subprocess.run(["taskkill", "/T", "/F", "/PID", str(self.proc.pid)], capture_output=True)
            raise

    def read(self):
        while True:
            head, sep, rest = self.buf.partition(b":")
            if sep and len(rest) >= int(head):
                self.buf = rest[int(head):]
                return json.loads(rest[:int(head)])
            chunk = self.sock.recv(65536)
            if not chunk:
                raise RuntimeError("browser closed the connection")
            self.buf += chunk

    def cmd(self, name, params):
        self.n += 1
        data = json.dumps([0, self.n, name, params]).encode()
        self.sock.sendall(str(len(data)).encode() + b":" + data)
        _, _, error, result = self.read()
        if error:
            raise RuntimeError("%s: %s" % (name, error.get("message")))
        return result

    def js(self, script, *args):
        return self.cmd("WebDriver:ExecuteScript", {"script": script, "args": list(args)})["value"]

    def first_run(self):
        """A new profile gets the browser's default bookmarks some time after start, replacing what is there. Wait for
        them, or anything added before is lost on a slow computer."""
        script = ("return (async()=>{const b=PlacesUtils.bookmarks;return !!(await b.fetch({parentGuid:b.menuGuid,index:0})"
                  "||await b.fetch({parentGuid:b.toolbarGuid,index:0}))})()")
        end = time.time() + 60
        while not self.js(script) and time.time() < end:
            time.sleep(0.5)

    def add(self, url, title):
        self.js("const [url,title]=arguments; return (async()=>{await PlacesUtils.bookmarks.insert("
                "{parentGuid:PlacesUtils.bookmarks.toolbarGuid,url,title}); return true})()", url, title)

    def has(self, url):
        return self.js("const [url]=arguments; return (async()=>{const b=await PlacesUtils.bookmarks.fetch({url});"
                       "return b?b.title:null})()", url)

    def quit(self):
        try:
            self.cmd("Marionette:Quit", {"flags": ["eAttemptQuit"]})
        except (RuntimeError, OSError):
            pass
        self.sock.close()
        try:
            self.proc.wait(60)
        except subprocess.TimeoutExpired:
            subprocess.run(["taskkill", "/T", "/F", "/PID", str(self.proc.pid)])
            check("browser quit by itself", False)
        time.sleep(1)


def computer(name, dirname):
    home = RUN + "\\" + name
    root = home + r"\AppData\Roaming" + "\\" + ROOTDIR
    profile = root + r"\Profiles" + "\\" + dirname
    os.makedirs(profile + r"\chrome")
    with open(root + r"\profiles.ini", "w") as f:
        f.write("[Profile0]\nName=default-release\nIsRelative=1\nPath=Profiles/%s\nDefault=1\n\n[General]\nStartWithLastProfile=1\n" % dirname)
    with open(profile + r"\prefs.js", "w") as f:
        f.write('user_pref("marionette.port", 0);\n')
    return home, profile


def main():
    os.makedirs(RUN)
    state = RUN + r"\wstate"
    os.makedirs(state + r"\v3\do\foxsync-ProfileDO")
    os.makedirs(REPO + r"\ui\dist", exist_ok=True)   # wrangler.toml serves it; the GUI itself is not tested here
    wlog = open(RUN + r"\wrangler.log", "w")
    wenv = dict(os.environ, WRANGLER_SEND_METRICS="false", CI="true")
    subprocess.run([NODE, WRANGLER, "d1", "migrations", "apply", "DB", "--local", "--persist-to", state], cwd=WORKER,
                   env=wenv, stdout=wlog, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL, timeout=120)
    worker = subprocess.Popen(
        [NODE, WRANGLER, "dev", "--port", str(PORT), "--inspector-port", str(PORT + 100), "--ip", "127.0.0.1",
         "--persist-to", state, "--local-upstream", "127.0.0.1:%d" % PORT, "--var", "DEV_BYPASS_ACCESS:true",
         "--var", "DEV_BYPASS_LOCAL_ONLY:this-is-a-local-dev-server", "--var", "ACCESS_AUD:",
         "--var", "BOOTSTRAP_ADMINS:dev@localhost"],
        cwd=WORKER, env=wenv, stdout=wlog, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    browser = daemon = None
    try:
        up, end = False, time.time() + 90
        while not up and time.time() < end and worker.poll() is None:
            try:
                urllib.request.urlopen(SERVER + "/policy", timeout=2).read()
                up = True
            except Exception:
                time.sleep(1)
        if not check("local Worker up", up, open(RUN + r"\wrangler.log", errors="replace").read()):
            return

        a, pa = computer("machA", "aaaa1111.default-release")
        b, pb = computer("machB", "bbbb2222.default-release")
        browser = Browser(pa)
        browser.first_run()
        browser.add("https://example.org/work", "Work")
        browser.js('Services.prefs.setStringPref("browser.toolbars.bookmarks.visibility","always"); return true')
        rc, out = foxsync(a, "profiles")
        check("A: running browser is seen as in use", re.search(r"default-release\s+\S+\s+yes\s+yes", out) is not None, out)
        browser.quit()
        with open(pa + r"\chrome\userChrome.css", "w") as f:
            f.write("#nav-bar { background: #123 !important; }\n")

        key = re.search(r"fsrk1[a-z0-9-]+", enroll(a, "machine-A"))
        if not check("recovery key shown", key is not None):
            return
        rc, out = foxsync(a, "link", "default-release", "--new", "Work")
        check("A: link", rc == 0, out)
        rc, out = foxsync(a, "push")
        check("A: push", rc == 0, out)

        browser = Browser(pb)   # B has used its profile once, like a real computer
        browser.first_run()
        browser.quit()
        enroll(b, "machine-B", FOXSYNC_RECOVERY_KEY=key.group(0))
        with open(a + r"\AppData\Roaming\foxsync\config.json") as f:
            lid = json.load(f)["mappings"][0]["logical_id"]
        rc, out = foxsync(b, "link", "default-release", "--to", lid)
        check("B: link", rc == 0, out)
        rc, out = foxsync(b, "pull")
        check("B: pull", rc == 0, out)
        rc, out = foxsync(b, "restore")
        check("B: restore", rc == 0, out)
        check("B: userChrome.css arrived", os.path.exists(pb + r"\chrome\userChrome.css"))

        browser = Browser(pb)
        check("B: browser reads A's bookmark", browser.has("https://example.org/work") == "Work")
        pref = browser.js('return Services.prefs.getStringPref("browser.toolbars.bookmarks.visibility","")')
        check("B: browser reads A's setting", pref == "always", pref)
        browser.add("https://example.org/shop", "Shop")
        rc, out = foxsync(b, "sync")
        print("  (sync with the browser open)")
        browser.quit()
        rc, out = foxsync(b, "sync")
        check("B: sync after closing", rc == 0, out)
        rc, out = foxsync(a, "sync")
        check("A: sync", rc == 0, out)
        browser = Browser(pa)
        check("A: browser reads B's bookmark", browser.has("https://example.org/shop") == "Shop")
        check("A: own bookmark still there", browser.has("https://example.org/work") == "Work")
        browser.quit()
        browser = None

        daemon = subprocess.Popen([FS, "daemon"], env=env(b), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                  stdin=subprocess.DEVNULL)   # doctor expects the background sync to run
        time.sleep(5)
        print("== doctor.ps1 on computer B", flush=True)
        report = RUN + r"\doctor.txt"
        d = subprocess.run(["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", REPO + r"\agent\scripts\doctor.ps1"],
                           env=env(b, PATH=BASE + r"\bin;" + os.environ["PATH"], FOXSYNC_DOCTOR_REPORT=report),
                           capture_output=True, text=True, errors="replace", timeout=240, stdin=subprocess.DEVNULL)
        print(d.stdout + d.stderr)
        daemon.kill()
        check("doctor.ps1 ran and reports no FAIL (exit %d)" % d.returncode, d.returncode in (0, 1), d.returncode)
    finally:
        if browser:
            browser.quit()
        if daemon and daemon.poll() is None:
            daemon.kill()
        subprocess.run(["taskkill", "/T", "/F", "/PID", str(worker.pid)], capture_output=True)


try:
    main()
except Exception as e:
    import traceback
    traceback.print_exc()
    results.append(False)
print("== %s: %d passed, %d failed, run dir %s" % (BROWSER, sum(results), len(results) - sum(results), RUN))
sys.exit(0 if results and all(results) else 1)
