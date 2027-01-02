"""One computer of the real-use run (realuse.py): made-up browser profiles, the real browsers, and foxsync as installed.

On the Windows test account it is started once over SSH (`python -I realbox.py`) and answers one JSON request per line, so
that what it starts lives as long as the connection. On the Linux side realuse.py uses the same class directly, with a
home of its own (FOXSYNC_HOME). Nothing of a person's own is opened: on Windows it refuses any account but the test one,
and refuses to start when that account already has profiles or a foxsync of its own.
"""
import base64, hashlib, json, os, re, shutil, socket, subprocess, sys, time, urllib.request

WINDOWS = os.name == "nt"


class Browser:
    """A real browser, headless, driven through Marionette, and closed through its own quit."""

    def __init__(self, command, profile, extra_env):
        self.profile, self.n, self.buf = profile, 0, b""
        # Marionette writes the port it took into the profile, and that setting travels with the synced files: a port of
        # the other computer may be taken here. Ask for any free one again.
        for name in ("prefs.js", "user.js"):
            path = os.path.join(profile, name)
            if os.path.exists(path):
                with open(path, encoding="utf-8") as f:
                    text = f.read()
                with open(path, "w", encoding="utf-8", newline="") as f:
                    f.write(re.sub(r'(user_pref\("marionette\.port", )\d+', r"\g<1>0", text))
        portfile = os.path.join(profile, "MarionetteActivePort")
        if os.path.exists(portfile):
            os.remove(portfile)
        self.proc = subprocess.Popen([*command, "--headless", "--no-remote", "--marionette", "--remote-allow-system-access",
                                      "--profile", profile] + (["--wait-for-browser"] if WINDOWS else []),
                                     env=dict(os.environ, MOZ_HEADLESS="1", MOZ_REMOTE_ALLOW_SYSTEM_ACCESS="1", **extra_env),
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        end = time.time() + 90
        while time.time() < end and not (os.path.exists(portfile) and open(portfile).read().strip()):
            time.sleep(0.3)
        self.sock = socket.create_connection(("127.0.0.1", int(open(portfile).read().strip())), 30)
        self.sock.settimeout(90)
        self.read()
        self.cmd("WebDriver:NewSession", {})
        self.cmd("Marionette:SetContext", {"value": "chrome"})

    def read(self):
        while True:
            head, sep, rest = self.buf.partition(b":")
            if sep and len(rest) >= int(head):
                self.buf = rest[int(head):]
                return json.loads(rest[:int(head)])
            chunk = self.sock.recv(65536)
            if not chunk:
                raise RuntimeError("the browser closed the connection")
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

    def quit(self):
        try:
            self.cmd("Marionette:Quit", {"flags": ["eAttemptQuit"]})
        except (RuntimeError, OSError):
            pass
        self.sock.close()
        try:
            self.proc.wait(60)
        except subprocess.TimeoutExpired:
            self.proc.kill()
        time.sleep(1)


OPS = {
    # a new profile gets the browser's default bookmarks some time after start: wait for them before adding anything
    "first": "return (async()=>{const b=PlacesUtils.bookmarks;for(let i=0;i<120;i++){if(await b.fetch({parentGuid:b.menuGuid,index:0})"
             "||await b.fetch({parentGuid:b.toolbarGuid,index:0}))return true;await new Promise(r=>setTimeout(r,500))}return false})()",
    "bm_add": "const [url,title]=arguments;return (async()=>{await PlacesUtils.bookmarks.insert({parentGuid:PlacesUtils.bookmarks.toolbarGuid,url,title});return true})()",
    "bm_del": "const [url]=arguments;return (async()=>{const b=await PlacesUtils.bookmarks.fetch({url});if(b)await PlacesUtils.bookmarks.remove(b.guid);return !!b})()",
    "bm_has": "const [url]=arguments;return (async()=>{const b=await PlacesUtils.bookmarks.fetch({url});return b?b.title:null})()",
    "visit": "const [url]=arguments;return (async()=>{await PlacesUtils.history.insert({url,visits:[{date:new Date()}]});return true})()",
    "visited": "const [url]=arguments;return (async()=>!!(await PlacesUtils.history.fetch(url)))()",
    "pref_set": "const [n,v]=arguments;Services.prefs.setStringPref(n,v);return true",
    "pref_get": "const [n]=arguments;return Services.prefs.getStringPref(n,'')",
    "addons": "return (async()=>{const {AddonManager}=ChromeUtils.importESModule('resource://gre/modules/AddonManager.sys.mjs');"
              "return (await AddonManager.getAddonsByTypes(['extension'])).filter(a=>!a.isSystem&&!a.isBuiltin).map(a=>a.id)})()",
}


def move(a, b):
    """A folder to another place; a browser that just closed may hold it for a moment."""
    for left in range(10, -1, -1):
        try:
            return os.replace(a, b)
        except PermissionError:
            if not left:
                raise
            time.sleep(3)


class Computer:
    def __init__(self, home=None, fs=None, browsers=None, extra=None, account=""):
        """home: FOXSYNC_HOME (Linux side). Without it, this account's own folders and the installed program; account:
        the test account the run was told to use."""
        self.account = account
        self.home, self.extra = home, extra or {}
        if home:
            self.fs, self.browsers = fs, browsers
            self.roots = {"firefox": os.path.join(home, ".mozilla", "firefox"), "waterfox": os.path.join(home, ".waterfox")}
            self.state = os.path.join(home, ".local", "share", "foxsync")
        else:
            local, roaming = os.environ["LOCALAPPDATA"], os.environ["APPDATA"]
            self.dir = os.path.join(local, "foxsync")
            self.fs = os.path.join(self.dir, "foxsync.exe")
            self.browsers = {"firefox": [r"C:\Program Files\Mozilla Firefox\firefox.exe"], "waterfox": [r"C:\Program Files\Waterfox\waterfox.exe"]}
            self.roots = {"firefox": os.path.join(roaming, "Mozilla", "Firefox"), "waterfox": os.path.join(roaming, "Waterfox")}
            self.state = self.dir
            self.aside = os.path.join(os.environ["USERPROFILE"], "fxreal", "old-" + time.strftime("%H%M%S"))
        self.started = time.time()

    def env(self):
        e = dict(os.environ, FOXSYNC_NO_BROWSER="1", BROWSER="true", **self.extra)
        if self.home:
            e["FOXSYNC_HOME"] = self.home
        return e

    # --- profiles ---

    def profile(self, kind):
        root = self.roots[kind]
        return os.path.join(root, "Profiles", kind + ".default-release") if not self.home else os.path.join(root, kind + ".default-release")

    def prepare(self):
        if not self.home:
            user = os.environ["USERNAME"].lower()
            if user == "administrator" or (self.account and user != self.account.lower()):
                raise RuntimeError("only on the test account")
            have = [r for r in self.roots.values() if os.path.exists(os.path.join(r, "profiles.ini"))]
            settings = os.path.join(os.environ["APPDATA"], "foxsync")
            have += [u for _, u in self.chromium_dirs().values() if os.path.exists(u)]
            if have or os.path.exists(self.fs) or os.path.exists(os.path.join(settings, "config.json")):
                raise RuntimeError("the account is not clean: %s" % (have or [self.fs, settings]))
        for kind, root in self.roots.items():
            p = self.profile(kind)
            os.makedirs(p, exist_ok=True)
            rel = os.path.relpath(p, root).replace("\\", "/")
            with open(os.path.join(root, "profiles.ini"), "w") as f:
                f.write("[Profile0]\nName=%s-main\nIsRelative=1\nPath=%s\nDefault=1\n\n[General]\nStartWithLastProfile=1\n" % (kind, rel))
            with open(os.path.join(p, "prefs.js"), "w") as f:
                f.write('user_pref("marionette.port", 0);\n')
        return True

    def browse(self, kind, steps):
        """Opens the browser, does the steps [[op, args...]], closes it. Returns one answer per step."""
        command = self.browsers[kind]
        b = Browser(command, self.profile(kind), self.extra if self.home else {})
        try:
            return [b.js(OPS[s[0]], *s[1:]) for s in steps]
        finally:
            b.quit()

    def add_addon(self, kind, xpi, addon_id="uBlock0@raymondhill.net"):
        """An add-on in the profile, the way the browser itself keeps an installed one; the next start registers it."""
        d = os.path.join(self.profile(kind), "extensions")
        os.makedirs(d, exist_ok=True)
        shutil.copy(xpi, os.path.join(d, addon_id + ".xpi"))
        with open(os.path.join(self.profile(kind), "user.js"), "a") as f:
            f.write('user_pref("extensions.autoDisableScopes", 0);\nuser_pref("extensions.enabledScopes", 15);\n')
        return True

    # --- foxsync ---

    def run(self, *args, timeout=240, exe=None, more=None):
        p = subprocess.run([exe or self.fs, *args], env=dict(self.env(), **(more or {})), capture_output=True, text=True, encoding="utf-8",
                           errors="replace", timeout=timeout, stdin=subprocess.DEVNULL)
        return p.returncode, re.sub(r"fsrk1[a-z0-9-]{20,}", lambda m: m.group(0), p.stdout + p.stderr)[-6000:]

    def spawn(self, *args, exe=None):
        p = subprocess.Popen([exe or self.fs, *args], env=self.env(), stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        return p.pid

    def api(self, server, method, path, body=None):
        req = urllib.request.Request(server + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                     headers={"X-Dev-Email": "dev@localhost", "Content-Type": "application/json", "Origin": server})
        with urllib.request.urlopen(req, timeout=30) as r:
            return json.loads(r.read() or b"{}")

    def enroll(self, server, name, recovery="", home=None, exe=None):
        log = os.path.join(home or self.state, "enroll-%s.log" % name) if home or self.home else os.path.join(os.environ["TEMP"], "enroll.log")
        os.makedirs(os.path.dirname(log), exist_ok=True)
        more = {"FOXSYNC_RECOVERY_KEY": recovery} if recovery else {}
        if home:
            more["FOXSYNC_HOME"] = home
        with open(log, "w") as f:
            p = subprocess.Popen([exe or self.fs, "enroll", "--server", server, "--name", name, "--poll-interval", "1s"],
                                 env=dict(self.env(), **more), stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
        code, end = None, time.time() + 60
        while not code and time.time() < end and p.poll() is None:
            time.sleep(0.3)
            m = re.search(r"code:\s+([A-Z0-9-]+)", open(log, errors="replace").read())
            code = m and m.group(1)
        if code:
            for path, body in (("/app/api/signup", {}), ("/app/api/admin/signups/dev@localhost/approve", {"name": "Alice"})):
                try:
                    self.api(server, "POST", path, body)
                except Exception:
                    pass   # already signed up
            self.api(server, "POST", "/app/api/enrollments/approve", {"user_code": code})
        try:
            rc = p.wait(120)
        except subprocess.TimeoutExpired:
            p.kill()
            rc = -1
        return rc, open(log, errors="replace").read()[-4000:]

    def config(self):
        path = os.path.join(self.home, ".config", "foxsync", "config.json") if self.home else os.path.join(os.environ["APPDATA"], "foxsync", "config.json")
        with open(path, encoding="utf-8") as f:
            return json.load(f)

    def procs(self):
        """[[image, pid]] of foxsync's processes of this account (Windows)."""
        r = subprocess.run(["tasklist", "/V", "/FO", "CSV", "/NH", "/FI", "USERNAME eq %s\\%s" % (os.environ["COMPUTERNAME"], os.environ["USERNAME"])],
                           capture_output=True, text=True, errors="replace")
        return [[l.split('","')[0].strip('"'), int(l.split('","')[1])] for l in r.stdout.splitlines() if l.lower().startswith('"foxsync')]

    def ui_session(self):
        with open(os.path.join(self.state, "ui-session.json"), encoding="utf-8") as f:
            return json.load(f)["url"].split("/#t=")

    def page(self, method, path, body=None):
        base, token = self.ui_session()
        req = urllib.request.Request(base + "/local-api/" + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                     headers={"Authorization": "Bearer " + token, "Content-Type": "application/json", "Origin": base})
        with urllib.request.urlopen(req, timeout=60) as r:
            return json.loads(r.read() or b"{}")

    # --- Chrome family: a user-data folder of the run, never the account's own ---

    def chrome(self, exe, udd, steps):
        """Opens the browser, does the steps [[op, args...]], closes it as a person does."""
        sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "chromium"))
        import cdp
        keep = dict(os.environ)
        if self.home:   # the browser started here keeps to the run's folder
            os.environ.update(self.extra, XDG_CONFIG_HOME=os.path.join(self.extra["HOME"], ".config"))
        try:
            # Vivaldi's own window is a page of its own, which does not come up headless; on Windows it runs without the
            # flag also where nobody sees a desktop
            b = cdp.Browser(exe, udd, ["--disable-gpu"] if "vivaldi.exe" in exe else ["--headless=new", "--disable-gpu"])
            try:
                time.sleep(4)
                return [getattr(self, "chrome_" + s[0])(b, *s[1:]) for s in steps]
            finally:
                b.quit()
        finally:
            os.environ.clear()
            os.environ.update(keep)

    def chrome_foxsync(self, b, fs, home, args):
        """foxsync while the browser is open."""
        return self.run(*args, exe=fs, more={"FOXSYNC_HOME": home})

    def chrome_bm_add(self, b, items):
        return b.add(items)

    def chrome_tree(self, b):
        return b.tree()

    def chrome_setpref(self, b, name, value):
        s = b.page("chrome://settings/")
        return b.js(s, "new Promise(r=>chrome.settingsPrivate.setPref(%s,%s,'',r))" % (json.dumps(name), json.dumps(value)))

    def chrome_getpref(self, b, name):
        s = b.page("chrome://settings/")
        return b.js(s, "new Promise(r=>chrome.settingsPrivate.getPref(%s,p=>r(p&&p.value)))" % json.dumps(name))

    def chrome_visit(self, b, url):
        b.page(url)
        return True

    def chrome_cookie_set(self, b):
        s = b.page("about:blank")
        return b.cmd("Network.setCookie", {"name": "signin", "value": "made-up", "domain": "example.org", "path": "/",
                                          "expires": time.time() + 86400 * 30}, s)["success"]

    def chrome_wait(self, b, seconds):
        time.sleep(seconds)   # the browser writes its cookies to disk about every half minute
        return True

    def chrome_cookie_get(self, b):
        s = b.page("about:blank")
        return [c["value"] for c in b.cmd("Network.getCookies", {"urls": ["https://example.org/"]}, s)["cookies"]]

    def prefs_of(self, profile):
        with open(os.path.join(profile, "Preferences"), encoding="utf-8") as f:
            return json.load(f)

    def set_pref(self, profile, name, value):
        """While the browser is closed: one setting, where the browser keeps it."""
        p = node = self.prefs_of(profile)
        *path, last = name.split(".")
        for k in path:
            node = node.setdefault(k, {})
        node[last] = value
        with open(os.path.join(profile, "Preferences"), "w", encoding="utf-8") as f:
            json.dump(p, f, separators=(",", ":"))
        return True

    def set_site(self, profile, host, zoom):
        """While the browser is closed: a zoom level for a site, and notifications blocked for it."""
        p = self.prefs_of(profile)
        p.setdefault("partition", {}).setdefault("per_host_zoom_levels", {}).setdefault("x", {})[host] = {"last_modified": "13400000000000000", "zoom_level": zoom}
        cs = p.setdefault("profile", {}).setdefault("content_settings", {}).setdefault("exceptions", {})
        cs.setdefault("notifications", {})["https://%s:443,*" % host] = {"last_modified": "13400000000000000", "setting": 2}
        with open(os.path.join(profile, "Preferences"), "w", encoding="utf-8") as f:
            json.dump(p, f, separators=(",", ":"))
        return True

    def site(self, profile, host):
        """[zoom level, notification setting] of a site, None where the browser keeps none."""
        p = self.prefs_of(profile)
        zoom = None
        for hosts in p.get("partition", {}).get("per_host_zoom_levels", {}).values():
            zoom = hosts.get(host, {}).get("zoom_level", zoom)
        perm = p.get("profile", {}).get("content_settings", {}).get("exceptions", {}).get("notifications", {}).get("https://%s:443,*" % host, {}).get("setting")
        return [zoom, perm]

    def was_reset(self, profile):
        """Whether the browser says it found protected settings changed by another program."""
        out = []
        for name in ("Preferences", "Secure Preferences"):
            try:
                with open(os.path.join(profile, name), encoding="utf-8") as f:
                    p = json.load(f)
            except OSError:
                continue
            if p.get("prefs", {}).get("preference_reset_time") or p.get("prefs", {}).get("tracked_preferences_reset"):
                out.append(name)
        return out

    def visited(self, profile):
        import sqlite3, tempfile
        with tempfile.TemporaryDirectory() as d:
            shutil.copy(os.path.join(profile, "History"), os.path.join(d, "h"))
            db = sqlite3.connect(os.path.join(d, "h"))
            try:
                return [r[0] for r in db.execute("select url from urls")]
            finally:
                db.close()

    def hashes(self, profile):
        """The files sign-ins live in. foxsync reads none of them and writes none."""
        out = {}
        for name in ("Login Data", "Web Data", os.path.join("Network", "Cookies"), "Cookies"):
            path = os.path.join(profile, name)
            if os.path.exists(path):
                with open(path, "rb") as f:
                    out[name] = hashlib.sha256(f.read()).hexdigest()
        return out

    def read(self, path):
        with open(path, encoding="utf-8") as f:
            return f.read()

    def exists(self, path):
        return os.path.exists(path)

    # --- Chrome and Edge of the test account itself, for the careful run ---

    def chromium_dirs(self):
        """{name: [program, user-data folder of this account]}"""
        local = os.environ["LOCALAPPDATA"]
        return {"chrome": [r"C:\Program Files\Google\Chrome\Application\chrome.exe", os.path.join(local, "Google", "Chrome", "User Data")],
                "edge": [r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe", os.path.join(local, "Microsoft", "Edge", "User Data")]}

    def close_browser(self, name):
        """Ends this account's Chrome or Edge: asked first, then ended."""
        image = os.path.basename(self.chromium_dirs()[name][0])
        mine = "USERNAME eq %s\\%s" % (os.environ["COMPUTERNAME"], os.environ["USERNAME"])
        for force in ([], ["/F"]):
            subprocess.run(["taskkill", "/T", "/IM", image, "/FI", mine, *force], capture_output=True)
            time.sleep(5)
        return True

    def in_chromium(self, name, steps):
        """Steps in this account's Chrome or Edge profile. The browser lets no program drive it in its own place, so the
        made-up profile is filled elsewhere and put where the browser keeps it; the first call makes it."""
        exe, udd = self.chromium_dirs()[name]
        away = os.path.join(os.environ["TEMP"], "foxsync-made-up-" + name)
        # the browser may be open: foxsync's own page opens in the computer's default browser
        self.close_browser(name)
        if os.path.exists(udd):
            move(udd, away)
        try:
            return self.chrome(exe, away, steps)
        finally:
            os.makedirs(os.path.dirname(udd), exist_ok=True)
            move(away, udd)

    # --- Windows only ---

    def startup(self):
        """(the Run entry, the choice foxsync keeps, the state of an old version's scheduled task)"""
        import winreg
        try:
            with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"Software\Microsoft\Windows\CurrentVersion\Run") as k:
                run = winreg.QueryValueEx(k, "foxsync")[0]
        except OSError:
            run = None
        try:
            choice = open(os.path.join(self.dir, "signin")).read().strip()
        except OSError:
            choice = None
        task = None
        r = subprocess.run(["schtasks", "/query", "/tn", self.task_name(), "/fo", "csv", "/nh"], capture_output=True, text=True, errors="replace")
        if r.returncode == 0 and r.stdout.strip():
            task = r.stdout.strip().split('","')[-1].strip('"')
        return run, choice, task

    def task_name(self):
        out = subprocess.run(["whoami", "/user", "/fo", "csv", "/nh"], capture_output=True, text=True).stdout
        return "foxsync-" + out.strip().split(",")[1].strip('"')

    def task(self, action):
        """disable | enable | delete this account's own task"""
        args = {"disable": ["/change", "/disable"], "enable": ["/change", "/enable"], "delete": ["/delete", "/f"]}[action]
        return subprocess.run(["schtasks", args[0], "/tn", self.task_name(), *args[1:]], capture_output=True).returncode

    def drop_run(self):
        import winreg
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r"Software\Microsoft\Windows\CurrentVersion\Run", 0, winreg.KEY_SET_VALUE) as k:
            winreg.DeleteValue(k, "foxsync")
        return True

    def forget_choice(self):
        """As if the question about starting at sign-in had not been answered yet."""
        path = os.path.join(self.dir, "signin")
        if os.path.exists(path):
            os.replace(path, path + ".before")
        return True

    def stop_all(self):
        """Ends what is left of this account's foxsync processes."""
        for _, pid in self.procs():
            subprocess.run(["taskkill", "/F", "/PID", str(pid)], capture_output=True)
        return self.procs()

    def fresh_state(self, name="main"):
        """Puts foxsync's settings and state aside, for a computer as an older version found it."""
        os.makedirs(self.aside, exist_ok=True)
        for n, p in [("settings-" + name, os.path.join(os.environ["APPDATA"], "foxsync")), ("state-" + name, self.dir)]:
            if os.path.exists(p):
                os.replace(p, os.path.join(self.aside, n))
        return True

    def msiexec(self, mode, msi, *props):
        log = msi + mode.strip("/") + ".log"
        return subprocess.run('msiexec %s "%s" %s /qn /norestart /l*v "%s"' % (mode, msi, " ".join(props), log)).returncode

    def put_programs(self, folder):
        os.makedirs(self.dir, exist_ok=True)
        for n in ("foxsync", "foxsyncw"):
            shutil.copy(os.path.join(folder, n + "-windows-amd64.exe"), os.path.join(self.dir, n + ".exe"))
        return True

    def version(self):
        rc, out = self.run("version")
        return out.strip().split("\n")[0] if rc == 0 else "exit %d" % rc

    def detections(self):
        """What Microsoft Defender has found since this run started. Only read."""
        cmd = ("Get-MpThreatDetection | Where-Object { $_.InitialDetectionTime -ge [DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime } | "
               "ForEach-Object { $_.InitialDetectionTime.ToString('s') + ' threat=' + $_.ThreatID + ' by=' + $_.ProcessName + ' on=' + ($_.Resources -join ' ') }") % int(self.started)
        r = subprocess.run(["powershell", "-NoProfile", "-Command", cmd], capture_output=True, text=True, errors="replace")
        if r.returncode != 0:
            raise RuntimeError("the list of detections could not be read: " + r.stderr[:300])
        return r.stdout.strip()

    def clear(self):
        """Puts aside (never deletes) what this run made: profiles, settings and state of foxsync."""
        os.makedirs(self.aside, exist_ok=True)
        for n, (_, u) in self.chromium_dirs().items():
            if os.path.exists(u):
                self.close_browser(n)
        for n, p in [("firefox", self.roots["firefox"]), ("waterfox", self.roots["waterfox"]),
                     ("settings", os.path.join(os.environ["APPDATA"], "foxsync")), ("state", self.dir)] + [(n, u) for n, (_, u) in self.chromium_dirs().items()]:
            if os.path.exists(p):
                try:
                    os.replace(p, os.path.join(self.aside, n))
                except OSError as e:
                    return "%s: %s" % (p, e)
        return self.aside

    def write(self, path, data_b64):
        os.makedirs(os.path.dirname(path) or ".", exist_ok=True)
        with open(path, "wb") as f:
            f.write(base64.b64decode(data_b64))
        return True


def serve():
    c = None
    for line in sys.stdin:
        req = json.loads(line)
        try:
            if req["m"] == "init":
                c = Computer(extra=req["a"][0], account=req["a"][1])
                out = True
            else:
                out = getattr(c, req["m"])(*req["a"], **req.get("k", {}))
            print("@" + json.dumps({"ok": out}), flush=True)
        except BaseException as e:   # the other side decides what to do with it
            print("@" + json.dumps({"error": "%s: %s" % (type(e).__name__, e)}), flush=True)


if __name__ == "__main__":
    serve()
