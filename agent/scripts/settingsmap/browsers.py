"""The browsers of a settings-map run, on virtual screens and scratch homes only (DESIGN section 119).

FOXSYNC_BROWSERS  folder with the unpacked Chromium-family packages (brave/ chrome/ edge/ opera/ operagx/ vivaldi/)
FOXSYNC_XVFB      an Xvfb program (default: Xvfb on PATH); FOXSYNC_XVFB_LIB its library folder, if unpacked
FOXSYNC_FIREFOX   a Firefox program; FOXSYNC_WATERFOX a Waterfox program folder's binary
Chromium itself is the system's. A browser that is not there is skipped and reported as not tested."""
import json, os, shutil, socket, subprocess, sys, threading, time
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import cdp

BR = os.environ.get("FOXSYNC_BROWSERS", "")
CHROMIUM_BINS = {
    "chromium": shutil.which("chromium") or "",
    "chrome": BR + "/chrome/opt/google/chrome/chrome",
    "edge": BR + "/edge/opt/microsoft/msedge/msedge",
    "brave": BR + "/brave/opt/brave.com/brave/brave",
    "vivaldi": BR + "/vivaldi/opt/vivaldi/vivaldi-bin",
    "opera": BR + "/opera/usr/lib/x86_64-linux-gnu/opera-stable/opera",
    "operagx": BR + "/operagx/usr/lib/x86_64-linux-gnu/opera-gx-stable/opera",
}
FOXES = {"firefox": os.environ.get("FOXSYNC_FIREFOX", ""), "waterfox": os.environ.get("FOXSYNC_WATERFOX", "")}
DIR = {"chromium": "chromium", "chrome": "google-chrome", "edge": "microsoft-edge", "brave": "BraveSoftware/Brave-Browser",
       "vivaldi": "vivaldi", "opera": "opera", "operagx": "opera-gx"}
CLEAN = ("DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR", "XDG_DATA_HOME", "XDG_STATE_HOME",
         "XDG_CACHE_HOME", "XDG_CURRENT_DESKTOP", "DESKTOP_SESSION", "XAUTHORITY", "MOZ_PROFILE", "XRE_PROFILE_PATH")
_lock = threading.Lock()


def have(name):
    p = CHROMIUM_BINS.get(name) or FOXES.get(name)
    return bool(p) and os.path.exists(p)


def screen():
    """one virtual screen; returns the process, to be stopped by handle"""
    x = os.environ.get("FOXSYNC_XVFB") or shutil.which("Xvfb")
    if not x:
        raise SystemExit("no Xvfb: set FOXSYNC_XVFB")
    env = dict(os.environ, LD_LIBRARY_PATH=os.environ.get("FOXSYNC_XVFB_LIB", ""))
    for n in range(80, 99):
        if os.path.exists("/tmp/.X%d-lock" % n):
            continue
        p = subprocess.Popen([x, ":%d" % n, "-screen", "0", "1600x900x24", "-nolisten", "tcp", "-noreset"], env=env,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(1.5)
        if p.poll() is None:
            os.environ["SETTINGSMAP_DISPLAY"] = ":%d" % n
            return p
    raise SystemExit("no free virtual screen")


def scratch_env(home):
    e = {k: v for k, v in os.environ.items() if k not in CLEAN}
    e.update(HOME=home, XDG_CONFIG_HOME=home + "/elsewhere", DISPLAY=os.environ.get("SETTINGSMAP_DISPLAY", ""), LANG="en_US.UTF-8", LANGUAGE="en_US")
    return e


def udd(home, name):
    return home + "/.config/" + DIR[name]


def profile_dir(home, name):
    d = udd(home, name)
    for p in (d + "/Default", d):
        if os.path.exists(p + "/Preferences"):
            return p
    raise RuntimeError("no Preferences under " + d)


def start(name, home):
    """a running Chromium-family browser on this scratch home; .quit() closes it as a person does"""
    os.makedirs(home, exist_ok=True)
    with _lock:  # cdp.Browser starts the program with the process's own environment
        old = dict(os.environ)
        env = scratch_env(home)
        os.environ.clear(); os.environ.update(env)
        try:
            return cdp.Browser(CHROMIUM_BINS[name], udd(home, name), ["--no-sandbox", "--disable-gpu", "--password-store=basic", "--ozone-platform=x11"])
        finally:
            os.environ.clear(); os.environ.update(old)


class Fox:
    """Firefox or Waterfox on a scratch profile, driven by Marionette in the browser's own (chrome) context."""

    def __init__(self, name, home, prefs=None, profile=None):
        self.profile = profile or home + "/ffprofile"
        os.makedirs(self.profile, exist_ok=True)
        with socket.socket() as s:
            s.bind(("127.0.0.1", 0))
            port = s.getsockname()[1]
        user = {"marionette.port": port, "browser.shell.checkDefaultBrowser": False, "browser.startup.homepage_override.mstone": "ignore",
                "browser.aboutwelcome.enabled": False, "datareporting.policy.dataSubmissionEnabled": False, "app.update.disabledForTesting": True}
        # prefs.js is the profile's own file: only what the run itself needs goes into user.js
        with open(self.profile + "/user.js", "w") as f:
            f.write("".join('user_pref("%s", %s);\n' % (k, json.dumps(v)) for k, v in dict(user, **(prefs or {})).items()))
        env = dict(scratch_env(home), MOZ_DISABLE_AUTO_SAFE_MODE="1", MOZ_REMOTE_ALLOW_SYSTEM_ACCESS="1")
        self.proc = subprocess.Popen([FOXES[name], "--headless", "--marionette", "-remote-allow-system-access", "--no-remote", "--profile", self.profile], env=env,
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        end, self.s = time.time() + 60, None
        while time.time() < end and not self.s:
            try:
                self.s = socket.create_connection(("127.0.0.1", port), 60)
            except OSError:
                time.sleep(0.5)
        if not self.s:
            self.proc.terminate()
            raise RuntimeError("no Marionette")
        self.f, self.n = self.s.makefile("rb"), 0
        self._read()
        self.cmd("WebDriver:NewSession", {})
        self.cmd("Marionette:SetContext", {"value": "chrome"})

    def _read(self):
        n = b""
        while not n.endswith(b":"):
            c = self.f.read(1)
            if not c:
                raise OSError("Marionette closed")
            n += c
        return json.loads(self.f.read(int(n[:-1])))

    def cmd(self, name, params):
        self.n += 1
        b = json.dumps([0, self.n, name, params]).encode()
        self.s.sendall(str(len(b)).encode() + b":" + b)
        _, _, err, res = self._read()
        if err:
            raise RuntimeError("%s: %s" % (name, str(err)[:300]))
        return res

    def js(self, script, *args, wait=False):
        if wait:
            body = "const done=arguments[arguments.length-1];(async()=>{%s})().then(done,e=>done('ERR '+e))" % script
            return self.cmd("WebDriver:ExecuteAsyncScript", {"script": body, "args": list(args), "sandbox": None})["value"]
        return self.cmd("WebDriver:ExecuteScript", {"script": script, "args": list(args), "sandbox": None})["value"]

    def quit(self):
        try:
            self.cmd("Marionette:Quit", {"flags": ["eForceQuit"]})
        except (OSError, RuntimeError, ValueError):
            pass
        self.s.close()
        try:
            self.proc.wait(30)
        except subprocess.TimeoutExpired:
            self.proc.terminate()
