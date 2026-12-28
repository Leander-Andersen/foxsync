r"""A signed release used the way a person uses it, with pauses, while Microsoft Defender watches: does normal use set it
off, or only many scripted starts? Run elevated through run.py --careful <folder>.

  <folder>\old   manifest.json, .sig and both Windows programs of the released version a person has
  <folder>\new   the same of the next release, and its .msi

Everything is signed with the release key already; nothing here can sign anything for it. A local Worker serves the
files. Defender is never changed. At the first detection the run stops where it is and changes nothing more (exit 3).
Other accounts' foxsync is only listed, never opened. Exit 0 no detection and all steps worked, 1 a step failed,
2 refused to start.
"""
import ctypes, importlib.util, json, os, shutil, subprocess, sys, time, urllib.request
from ctypes import wintypes

HERE = os.path.dirname(os.path.abspath(__file__))


def load(name):
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, name + ".py"))
    m = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(m)
    return m


M = load("msi")
W = M.Windows()
L = W.L
FOLDER = sys.argv[1]
FIRST = sys.argv[2] if len(sys.argv) > 2 else "a"   # "d": only d, e and the end; "e": only e and the end
OLD, NEW = FOLDER + r"\old", FOLDER + r"\new"
UPGRADE = "{6E81F985-8E6B-47E2-BDF0-3B04B89776D6}"
# what a person's programs start with: none of the test's variables, but no browser window on a computer without a screen
ENV = {k: v for k, v in os.environ.items() if not k.startswith("FOXSYNC_") and k not in ("BROWSER", "CI", "WRANGLER_SEND_METRICS")}
ENV["FOXSYNC_NO_BROWSER"] = "1"
START = int(os.path.getmtime(OLD + r"\manifest.json")) - 60   # from when the files arrived here
problems = []


class Detected(Exception):
    pass


def log(text):
    print("%s %s" % (time.strftime("%H:%M:%S"), text), flush=True)


def ok(name, good, detail=""):
    log(("PASS " if good else "FAIL ") + name + ("" if good else "  [%s]" % str(detail)[:700]))
    if not good:
        problems.append(name)
    return good


def detections():
    got = W.json("@{ d = @(Get-MpThreatDetection -ErrorAction SilentlyContinue | Where-Object { $_.InitialDetectionTime -ge "
                 "[DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime } | ForEach-Object { '{0} threat={1} by={2} on={3}' -f "
                 "$_.InitialDetectionTime.ToString('HH:mm:ss'), $_.ThreatID, $_.ProcessName, ($_.Resources -join ' ') }) }" % START)["d"]
    return got + L.found(START)


def look(step):
    d = detections()
    if d:
        log("DETECTION after: " + step)
        for line in d:
            print("    " + line[:900], flush=True)
        raise Detected(step)


def wait(seconds, step):
    log("waiting %d s (%s)" % (seconds, step))
    end = time.time() + seconds
    while time.time() < end:
        time.sleep(min(20, max(1, end - time.time())))
        look(step)


def until(seconds, what, step):
    end = time.time() + seconds
    while time.time() < end:
        v = what()
        if v:
            return v
        time.sleep(5)
        look(step)
    return what()


def start(args, how, wait_for=True, timeout=300, env=ENV):
    """Every program start of this run goes through here or ps(), so the log has them all."""
    log("START (%s, parent python %d): %s" % (how, os.getpid(), subprocess.list2cmdline(args)))
    if not wait_for:
        return subprocess.Popen(args, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    p = subprocess.run(args, env=env, stdin=subprocess.DEVNULL, capture_output=True, text=True, errors="replace", timeout=timeout)
    return p.returncode, p.stdout + p.stderr


def ps(command, how, timeout=420):
    return start(["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", command], how, timeout=timeout)


def publish(folder):
    with open(folder + r"\manifest.json", encoding="utf-8") as f:
        version = json.load(f)["version"]
    W.publish(folder)
    log("the local server now serves " + version)
    return version


def session():
    with open(L.DIR + r"\ui-session.json", encoding="utf-8") as f:
        return json.load(f)["url"].split("/#t=")


def page(method, path, body=None, at=None):
    """What the open page sends to its own server."""
    base, token = at or session()
    req = urllib.request.Request(base + "/local-api/" + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Authorization": "Bearer " + token, "Content-Type": "application/json", "Origin": base})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read() or b"{}")


def menu():
    e = W.start_menu()
    log("Start menu: %s" % ", ".join("%s (%s) -> %s %s" % (x["name"], "all users" if x["machine"] else "own", x["target"], x["args"]) for x in e) or "none")
    return e


def mine():
    p = W.processes()
    log("own processes: %s" % json.dumps(p))
    return p


def settings():
    try:
        with open(L.DATA + r"\config.json", encoding="utf-8") as f:
            c = json.load(f)
        return c.get("server"), c.get("device_id")
    except (OSError, ValueError) as e:
        return None, str(e)


def daemon_log(n=3):
    try:
        with open(L.DIR + r"\daemon.log", encoding="utf-8", errors="replace") as f:
            return f.read().splitlines()[-n:]
    except OSError:
        return []


def apps_version():
    return (L.reg(r"Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync", "DisplayVersion") or [None])[0]


def open_entry(lnk, step):
    """A click on a Start menu entry: explorer opens the shortcut."""
    before = {x.split()[0] for v in W.processes().values() for x in v}
    start(["explorer.exe", lnk], "as a click in the Start menu", wait_for=False)

    def new():
        return [x for v in W.processes().values() for x in v if x.split()[0] not in before]
    got = until(40, new, step)
    if not got:
        log("NOTE explorer started nothing in this session without a desktop; opening the shortcut the way explorer does")
        log("START (ShellExecute): " + lnk)
        saved = dict(os.environ)   # ShellExecute starts with this process's variables: a person has none of the test's
        os.environ.clear()
        os.environ.update(ENV)
        try:
            os.startfile(lnk)
        finally:
            os.environ.clear()
            os.environ.update(saved)
        got = until(40, new, step)
    log("new processes after the click: %s" % got)
    return got


# --- the setup window ---

user32 = ctypes.WinDLL("user32", use_last_error=True)
user32.GetDlgItem.restype = wintypes.HWND
user32.GetDlgItem.argtypes = [wintypes.HWND, ctypes.c_int]
user32.SendMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, ctypes.c_void_p]
user32.PostMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, wintypes.LPARAM]
ENUM = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)


def window():
    seen = []

    def one(hwnd, _):
        title = ctypes.create_unicode_buffer(100)
        user32.GetWindowTextW(hwnd, title, 100)
        if title.value == "Install foxsync":
            seen.append(hwnd)
        return True
    user32.EnumWindows(ENUM(one), 0)
    return seen[0] if seen else None


def text(hwnd, control):
    buf = ctypes.create_unicode_buffer(600)
    user32.SendMessageW(user32.GetDlgItem(hwnd, control), 0x000D, 600, ctypes.cast(buf, ctypes.c_void_p))
    return buf.value


def install_in_window(step, typed=None):
    hwnd = until(40, window, step)
    if not ok(step + ": the setup window opens", bool(hwnd)):
        return False
    address = text(hwnd, 102)
    log("the window's address field: %r" % address)
    if typed:   # a file name cannot carry an IP address (name.go): the person types it
        time.sleep(5)
        buf = ctypes.create_unicode_buffer(typed)
        user32.SendMessageW(user32.GetDlgItem(hwnd, 102), 0x000C, 0, ctypes.cast(buf, ctypes.c_void_p))
        log("typed into the address field: " + typed)
    else:
        ok(step + ": with the server filled in", "127.0.0.1" in address, address)
    time.sleep(8)   # a person reads it
    log("pressing Install")
    user32.PostMessageW(hwnd, 0x0111, 1, 0)
    good = until(240, lambda: os.path.exists(L.EXE) and apps_version() is not None, step)
    ok(step + ": installed into the account", good)
    time.sleep(15)
    look(step)
    h = window()
    if h:
        log("the window now says: %r / %r" % (text(h, 100), text(h, 104)))
        user32.PostMessageW(h, 0x0111, 2, 0)
    return good


def uninstall_from_page(step):
    """Windows Settings > Apps > Uninstall, then the page."""
    rc, out = start([L.GUI, "uninstall", "--window"], "as Settings > Apps > Uninstall does")
    log("uninstall --window: %s" % rc)
    time.sleep(5)
    at = session()   # --forget removes the file; an open page keeps what it has
    job = page("POST", "uninstall", {"forget": True}, at)["job"]
    j = until(120, lambda: next((x for x in [page("GET", "jobs/" + job, at=at)] if x["state"] != "running"), None), step)
    try:
        page("POST", "shutdown", {}, at)
    except OSError:
        pass
    time.sleep(10)
    for proc in L.running():
        log("still running after uninstall: %s" % (proc,))
    ok(step + ": uninstalled from its page", bool(j) and j["state"] == "done" and not os.path.exists(L.EXE), j)


def msi(args, what):
    rc, out = W.msiexec(args, os.path.join(FOLDER, what + ".log"), ui="/qb")
    log("START (as a double click): msiexec %s /qb /norestart -> %s" % (subprocess.list2cmdline(args), rc))
    return ok(what, rc == 0, rc)


def run():
    with open(NEW + r"\manifest.json", encoding="utf-8") as f:
        new_version = json.load(f)["version"]
    package = [n for n in os.listdir(NEW) if n.endswith(".msi")][0]
    package = os.path.join(NEW, package)
    d = L.defender()
    log("Defender: %s" % json.dumps(d))
    if not (d["on"] and d["mode"] == "Normal" and not d["exclusions"]):
        log("refused: Defender is off or has exclusions")
        return 2
    if not W.account_free() or not W.profile_free() or not M.nothing(W.machine(UPGRADE)):
        log("refused: something of a foxsync is here already")
        return 2
    theirs = W.others()
    log("other accounts' foxsync before (listing only): %s" % json.dumps(theirs))
    before_path = L.reg("Environment", "Path")
    look("the files were copied to this computer")

    L.new_key()   # only so that the helper can write its policy file; the server uses the release key
    worker, W.state, _ = L.start_worker(test_key=False)
    W.worker = worker
    if not ok("local server up", bool(L.until(90, L.up))):
        return 1
    old_version = publish(OLD)
    look("the local server has the released files")

    if FIRST == "a":
        log("== a) %s installed the documented way" % old_version)
        rc, out = ps("irm %s/install.ps1 | iex" % L.SERVER, "the documented install line in PowerShell")
        print("\n".join("    " + l for l in out.splitlines()[-25:]), flush=True)
        look("install.ps1")
        if not ok("install.ps1 installed it", rc == 0 and os.path.exists(L.EXE), rc):
            return 1
        L.start_task(L.task_name())   # this account is not signed in at a screen: what the sign-in would start
        log("START (sign-in equivalent): the foxsync task")
        wait(180, "a: after the install")
        mine()
        if not os.path.exists(L.DIR + r"\ui-session.json"):
            ps('& "%s" gui --server %s' % (L.EXE, L.SERVER), "a person opens foxsync")
        time.sleep(5)
        page("POST", "setup/start", {"server": L.SERVER, "name": "DESKTOP"})
        code = until(60, lambda: page("GET", "setup")["onboarding"].get("user_code"), "a: connect")
        if not ok("the page shows the code", bool(code)):
            return 1
        time.sleep(10)
        L.signup()
        L.api("POST", "/app/api/enrollments/approve", {"user_code": code})
        stage = until(60, lambda: (s := page("GET", "setup"))["stage"] in ("recovery", "profiles", "done") and s["stage"], "a: connect")
        if stage == "recovery":
            time.sleep(10)
            page("POST", "setup/recovery-confirm", {})
        page("POST", "setup/finish", {})
        ok("connected", settings()[1] is not None and settings()[0] == L.SERVER, settings())
        look("connect")
        time.sleep(20)
        err = W.make_profile_as_person(ps)
        ok("a made-up profile is linked", not err, err)
        look("link and first sync")
        wait(120, "a: connected and syncing")
        mine()
        me = settings()

        log("== a) the server now offers %s; no command" % new_version)
        publish(NEW)
        time.sleep(35)
        W.browse(1)
        changed = time.time()

        def updated():
            if time.time() - changed_at[0] > 240:
                changed_at[0] = time.time()
                W.browse(2)
            return apps_version() == new_version
        changed_at = [changed]
        good = until(1500, updated, "a: waiting for the program to update itself")
        ok("it updated itself to " + new_version, good, "%s %s" % (apps_version(), daemon_log(6)))
        log("daemon log: %s" % daemon_log(4))
        wait(600, "a: ten minutes on the new version")
        ok("settings and connection are the same", settings() == me, settings())
        mine()
        own_menu = menu()

        log("== b) the MSI of %s over it" % new_version)
        msi(["/i", package], "msi-over-own")
        look("msiexec /i")
        wait(60, "b: after msiexec")
        entries = menu()
        machine = [x for x in entries if x["machine"]]
        if ok("the MSI adds its Start menu entry", len(machine) == 1, entries):
            lnk = os.path.join(os.environ["ProgramData"], r"Microsoft\Windows\Start Menu\Programs\foxsync.lnk")
            got = open_entry(lnk, "b: the MSI's entry clicked")
            ok("the entry opens the own copy", any(L.DIR.lower() in x.lower() for x in got), got)
        wait(300, "b: five minutes")
        entries = menu()
        log("menu entries now: %d" % len(entries))
        mine()

        log("== c) msiexec /x")
        msi(["/x", package], "msi-removed")
        look("msiexec /x")
        W.browse(3)
        wait(360, "c: the own copy goes on; its repairs run")
        entries = menu()
        ok("the own copy has its Start menu entry again, the only one", len(entries) == 1 and not entries[0]["machine"], entries)
        ok("it still has its settings and connection", settings() == me, settings())
        mine()
        uninstall_from_page("c")
        look("uninstall from the page")
        wait(60, "c: after the uninstall")

    else:
        publish(NEW)

    if FIRST != "e":
        log("== d) a clean account: the MSI only")
        ok("the account is clean again", W.account_free() and not L.running())
        msi(["/i", package, "SERVER=" + L.SERVER], "msi-clean")
        look("msiexec /i on a clean account")
        time.sleep(20)
        lnk = os.path.join(os.environ["ProgramData"], r"Microsoft\Windows\Start Menu\Programs\foxsync.lnk")
        open_entry(lnk, "d: first start")
        if install_in_window("d"):
            wait(300, "d: five minutes")
            got = open_entry(lnk, "d: the MSI's entry clicked, with an own copy")
            time.sleep(30)
            left = W.processes()
            log("30 s later: %s" % json.dumps(left))
            ok("the entry opens the own copy and the computer-wide starter ends", not any("program files" in x.lower() for v in left.values() for x in v), left)
            menu()
            mine()
            uninstall_from_page("d")
        msi(["/x", package], "msi-clean-removed")
        wait(60, "d: after removal")

    log("== e) the downloaded setup program")
    downloads = L.RUN + r"\Downloads"
    os.makedirs(downloads)
    setup = downloads + r"\foxsync-setup-127.0.0.1_8799.exe"
    shutil.copy(NEW + r"\foxsyncw-windows-amd64.exe", setup)   # the bytes and the name the download page gives
    with open(setup + ":Zone.Identifier", "w") as f:
        f.write("[ZoneTransfer]\nZoneId=3\n")
    look("the setup program is in the Downloads folder")
    start(["explorer.exe", setup], "as a double click", wait_for=False)
    if not until(60, window, "e: started through explorer"):
        log("NOTE no window through explorer (SmartScreen or no desktop: not visible here); started as 'Run anyway' would")
        start([setup], "as 'Run anyway'", wait_for=False)
    if install_in_window("e", L.SERVER):
        wait(300, "e: five minutes")
        mine()
        uninstall_from_page("e")

    wait(300, "the end: five more minutes")
    now = W.others()
    log("other accounts' foxsync after (listing only): %s" % json.dumps(now))
    ok("their program files and processes are the same",
       {k: v for k, v in now["files"].items() if not k.endswith(".lnk")} == {k: v for k, v in theirs["files"].items() if not k.endswith(".lnk")}
       and now["running"] == theirs["running"], "")
    ok("their Start menu entry is there as before", sorted(k for k in now["files"] if k.endswith(".lnk")) == sorted(k for k in theirs["files"] if k.endswith(".lnk")), "")

    log("== cleaning up")
    if FIRST == "a":
        W.remove_profile()
    if before_path is not None:
        import winreg
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, "Environment", 0, winreg.KEY_SET_VALUE) as k:
            winreg.SetValueEx(k, "Path", 0, before_path[1], before_path[0])
    ps("Unregister-ScheduledTask -TaskName %s -Confirm:$false -ErrorAction SilentlyContinue" % L.task_name(), "cleanup")
    L.sh(["taskkill", "/T", "/F", "/PID", str(worker.pid)])
    shutil.rmtree(L.RUN, ignore_errors=True)
    shutil.rmtree(L.DIR, ignore_errors=True)
    shutil.rmtree(L.DATA, ignore_errors=True)
    ok("nothing of foxsync is left on this account or the machine", W.account_free() and M.nothing(W.machine(UPGRADE)))
    look("cleanup")
    return 1 if problems else 0


if __name__ == "__main__":
    try:
        code = run()
    except Detected as e:
        log("STOPPED at a detection, nothing more is changed")
        code = 3
    except Exception:
        import traceback
        traceback.print_exc(file=sys.stdout)
        log("STOPPED by an error of the test")
        for line in detections():
            print("    " + line[:900])
        code = 1
    log("== careful: %s" % {0: "passed, no detection", 1: "%d step(s) failed: %s" % (len(problems), problems), 2: "not run", 3: "DETECTION"}[code])
    sys.exit(code)
