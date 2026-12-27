"""`foxsync setup` on a real Windows account with Microsoft Defender watching. Run by check-windows.py --setup.

  python -I setup.py <folder>     the files of a signed release (manifest.json, .sig, both programs), with sign.pem
                                  when they were signed with a throwaway key made for this run

The window-less program is put into a folder under the name a download would have, marked as downloaded, and run with
`setup --server <local Worker> --yes`: install, repair, another server, uninstall. Defender is never changed: when it is
off, or has exclusions, the run fails, because it would prove nothing. Uses this account's real Task Scheduler, registry
and folders like lifecycle.py, which holds the shared parts, and removes what it made.
"""
import ctypes, importlib.util, json, os, shutil, subprocess, sys, time, winreg
from ctypes import wintypes

_spec = importlib.util.spec_from_file_location("lifecycle", os.path.join(os.path.dirname(os.path.abspath(__file__)), "lifecycle.py"))
L = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(L)
check, note = L.check, L.note
FROM = sys.argv[1]
WATCH = 300   # seconds, as for an update
LINKKEY = r"Software\Classes\foxsync"
TITLE = "Install foxsync"
IDINSTALL, IDCANCEL, IDHEADING, IDADDRESS, IDNOTE, IDPROGRESS, IDOPEN = 1, 2, 100, 102, 103, 104, 105
IDDOMAIN, DM_GETDEFID = 106, 0x0400
_probe = importlib.util.spec_from_file_location("dllprobe", os.path.join(os.path.dirname(os.path.abspath(__file__)), "dllprobe.py"))
P = importlib.util.module_from_spec(_probe)
_probe.loader.exec_module(P)
user32 = ctypes.WinDLL("user32", use_last_error=True)
user32.GetDlgItem.restype = wintypes.HWND
user32.GetDlgItem.argtypes = [wintypes.HWND, ctypes.c_int]
user32.SendMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, ctypes.c_void_p]
user32.PostMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, wintypes.LPARAM]
user32.GetWindowThreadProcessId.argtypes = [wintypes.HWND, ctypes.POINTER(wintypes.DWORD)]
user32.GetWindowTextW.argtypes = [wintypes.HWND, wintypes.LPWSTR, ctypes.c_int]
EnumProc = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)
user32.EnumWindows.argtypes = [EnumProc, wintypes.LPARAM]
APPS = r"Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync"
NAMES = ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe")


def publish(state, version, key_is_ours):
    puts = []
    for n in NAMES:
        puts += ["agent/%s/%s" % (version, n), FROM + "\\" + n, "application/octet-stream"]
    for base in ("agent/%s/" % version, "agent/"):
        puts += [base + "manifest.json", FROM + r"\manifest.json", "application/json",
                 base + "manifest.json.sig", FROM + r"\manifest.json.sig", "text/plain"]
    rc, o = L.sh([L.NODE, L.REPO + r"\agent\scripts\r2put.mjs", L.WORKER, state, *puts], cwd=L.WORKER)
    assert rc == 0, o


def scan(path, since):
    """Defender's scan of one file of this run; what it finds is in its event log."""
    rc, o = L.ps("Start-MpScan -ScanType CustomScan -ScanPath '%s'" % path, 600)
    check("Defender scans " + os.path.basename(path), rc == 0 and os.path.exists(path) and not L.found(since), o + str(L.found(since)))


def setup(program, *args):
    rc, o = L.sh([program, "setup", *args], timeout=300)
    print("    " + o.strip().replace("\n", "\n    "), flush=True)
    return rc, o


def windows_of_setup():
    """[(window, process id)] of the setup windows there are."""
    found = []

    def one(hwnd, _):
        title = ctypes.create_unicode_buffer(100)
        user32.GetWindowTextW(hwnd, title, 100)
        if title.value == TITLE:
            pid = wintypes.DWORD()
            user32.GetWindowThreadProcessId(hwnd, ctypes.byref(pid))
            found.append((hwnd, pid.value))
        return True
    user32.EnumWindows(EnumProc(one), 0)
    return found


def text(hwnd, control):
    buf = ctypes.create_unicode_buffer(600)
    user32.SendMessageW(user32.GetDlgItem(hwnd, control), 0x000D, 600, ctypes.cast(buf, ctypes.c_void_p))   # WM_GETTEXT
    return buf.value


def set_text(hwnd, control, value):
    buf = ctypes.create_unicode_buffer(value)
    user32.SendMessageW(user32.GetDlgItem(hwnd, control), 0x000C, 0, ctypes.cast(buf, ctypes.c_void_p))   # WM_SETTEXT


def click(hwnd, control):
    user32.PostMessageW(hwnd, 0x0111, control, 0)   # WM_COMMAND, as the button sends it


def open_window(program):
    """Starts a program without arguments, as a double click does: (process, window or None)."""
    p = subprocess.Popen([program], env=L.ENV, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    w = L.until(20, lambda: [h for h, pid in windows_of_setup() if pid == p.pid])
    return p, (w[0] if w else None)


def ended(p, seconds=30):
    try:
        return p.wait(seconds) == 0
    except subprocess.TimeoutExpired:
        p.kill()
        return False


def looking(program, downloads):
    """The window before anything is installed: what it says, one window only, and Cancel leaves nothing."""
    p, w = open_window(program)
    if not check("a start without arguments shows the setup window", w is not None, windows_of_setup()):
        p.kill()
        return
    got = (text(w, IDHEADING), text(w, IDADDRESS), text(w, IDINSTALL), text(w, IDCANCEL))
    check("it offers to install from the address in the file name", got == ("Install foxsync", "sync.example.org", "Install", "Cancel"), got)
    second = subprocess.Popen([program], env=L.ENV)
    check("a second start opens no second window", ended(second, 20) and len(windows_of_setup()) == 1, windows_of_setup())
    click(w, IDCANCEL)
    check("Cancel ends it and nothing was made", ended(p) and not os.path.exists(L.DIR) and not os.path.exists(L.DATA), (os.listdir(downloads)))
    renamed = downloads + r"\renamed.exe"
    shutil.copy(program, renamed)
    p, w = open_window(renamed)
    check("a renamed setup file shows the window with an empty address", w is not None and text(w, IDADDRESS) == "", w and text(w, IDADDRESS))
    if w:
        click(w, IDCANCEL)
    ended(p)


def links():
    command = None
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, LINKKEY) as k:
            winreg.QueryValueEx(k, "URL Protocol")
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, LINKKEY + r"\shell\open\command") as k:
            command = winreg.QueryValueEx(k, "")[0]
    except OSError as e:
        command = str(e)
    if not check("foxsync:// is registered for foxsyncw.exe", command.lower() == ('"%s" link "%%1"' % L.GUI).lower(), command):
        return
    with open(L.DATA + r"\config.json", "rb") as f:
        config = f.read()
    for link, route, what in (("foxsync://connect/sync.example.org", "go=/connect-to?server=sync.example.org", "a good link opens the question"),
                              ('foxsync://connect/sync.example.org" --unlink "', "go=/connect-to?bad=1", "a link with quotes is refused"),
                              ("foxsync://connect/localhost", "go=/connect-to?bad=1", "a link to this computer is refused")):
        time.sleep(6)   # a link soon after another is dropped
        p = subprocess.run(command.replace("%1", link), capture_output=True, encoding="utf-8", errors="replace", env=L.ENV,
                           stdin=subprocess.DEVNULL, timeout=60)   # the command line as Windows builds it
        check("the registered command: " + what, p.returncode == 0 and route in p.stdout, p.stdout + p.stderr)
    with open(L.DATA + r"\config.json", "rb") as f:
        check("no link changed the settings", f.read() == config)
    rc, o = L.sh([L.EXE, "uninstall-desktop"])
    check("uninstall-desktop takes the link away too", rc == 0 and L.reg(LINKKEY, "URL Protocol") is None, o)
    rc, o = L.sh([L.EXE, "install-desktop"])
    check("install-desktop brings it back", rc == 0 and L.reg(LINKKEY, "URL Protocol") is not None, o)


def starter(before_copy):
    """A computer-wide copy, as the MSI will place it (here in a folder of the run): it hands over, or shows the window."""
    d = L.RUN + r"\system"
    os.makedirs(d, exist_ok=True)
    shutil.copy(FROM + r"\foxsync-windows-amd64.exe", d + r"\foxsync.exe")
    shutil.copy(FROM + r"\foxsyncw-windows-amd64.exe", d + r"\foxsyncw.exe")
    open(d + r"\foxsync.system", "w").close()
    if before_copy:
        rc, o = L.sh([d + r"\foxsync.exe", "update", "--check"])
        check("the computer-wide program hands over to the person's copy", rc == 0 and "whole computer" not in o and "server" in o, o)
    else:
        p, w = open_window(d + r"\foxsyncw.exe")
        check("without an own copy the computer-wide program shows the window", w is not None and text(w, IDINSTALL) == "Install", windows_of_setup())
        if w:
            click(w, IDCANCEL)
        check("...and Cancel leaves nothing", ended(p) and not os.path.exists(L.DIR), os.path.exists(L.DIR))
        link_window(d + r"\foxsyncw.exe")


def link_window(program):
    """A link on a computer-wide program without an own copy: the window says that a website asks, and Enter cancels."""
    host = "foxsync.company.example.org." + "login-session-secure." * 6 + "evil.example"
    p = subprocess.Popen([program, "link", "foxsync://connect/" + host], env=L.ENV, stdin=subprocess.DEVNULL,
                         stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    w = L.until(20, lambda: [h for h, pid in windows_of_setup() if pid == p.pid])
    if not check("a link opens a window", bool(w), windows_of_setup()):
        p.kill()
        return
    w = w[0]
    shown = text(w, IDADDRESS)
    check("it says that a website asks", "website" in text(w, IDHEADING) and "Your administrator" not in text(w, IDNOTE), (text(w, IDHEADING), text(w, IDNOTE)))
    check("it shows the whole address on several lines", shown.replace("\r", "").replace("\n", "") == host and "\n" in shown, shown)
    check("and large whose it is", "evil.example" in text(w, IDDOMAIN), text(w, IDDOMAIN))
    check("Cancel is the default button", user32.SendMessageW(w, DM_GETDEFID, 0, None) & 0xffff == IDCANCEL)
    user32.PostMessageW(w, 0x0100, 0x0D, 0)   # Enter
    check("Enter installs nothing", ended(p) and not os.path.exists(L.DIR), os.path.exists(L.DIR))


def main():
    with open(FROM + r"\manifest.json", encoding="utf-8") as f:
        man = json.load(f)
    version, ours = man["version"], os.path.exists(FROM + r"\sign.pem")
    before_path, began, worker = L.reg("Environment", "Path"), int(time.time()), None
    d = L.defender()
    note("Defender: %s" % json.dumps(d))
    if not check("Defender is on, without exclusions", d["on"] and d["mode"] == "Normal" and not d["exclusions"], d):
        return
    if not L.account_is_free():
        return
    try:
        if ours:
            os.makedirs(L.RUN)
            shutil.copy(FROM + r"\sign.pem", L.RUN + r"\sign.pem")
            rc, o = L.sh([L.OPENSSL, "pkey", "-in", L.RUN + r"\sign.pem", "-pubout", "-out", L.RUN + r"\pub.pem"])
            assert rc == 0, o
        else:
            L.new_key()
        worker, state, _ = L.start_worker(test_key=ours)
        if not check("local Worker up", L.until(90, L.up) is not None):
            return
        publish(state, version, ours)
        downloads = L.RUN + r"\Downloads"
        os.makedirs(downloads)
        program = downloads + r"\foxsync-setup-sync.example.org.exe"
        shutil.copy(FROM + r"\foxsyncw-windows-amd64.exe", program)
        with open(program + ":Zone.Identifier", "w") as f:   # as a browser marks a download
            f.write("[ZoneTransfer]\r\nZoneId=3\r\n")
        note("release %s, %s; sha256 %s" % (version, "built for this run" if ours else "signed files", L.sha(program)))
        scan(program, began)

        print("== DLLs beside the setup file", flush=True)
        loaded, count = P.probe(downloads, os.path.basename(program), L.ENV)
        check("the setup window loads no DLL from the folder it is in (%d modules)" % count, count > 0 and not loaded, loaded)

        print("== the window, before anything is installed", flush=True)
        looking(program, downloads)
        rc, o = L.sh(["go", "test", "-count=1", "./internal/setup", "./internal/desktop"], cwd=L.AGENT, timeout=600)
        check("the window's and the shortcut's own tests", rc == 0, o[-1500:])

        print("== setup", flush=True)
        rc, o = setup(program, "--server", L.SERVER, "--yes")
        check("setup succeeds", rc == 0 and ("foxsync %s is installed." % version) in o, o)
        check("both programs are the release's files", os.path.exists(L.EXE) and os.path.exists(L.GUI)
              and L.sha(L.EXE) == man["files"][NAMES[0]]["sha256"] and L.sha(L.GUI) == man["files"][NAMES[1]]["sha256"])
        path = L.reg("Environment", "Path")
        check("PATH has the folder", path is not None and L.DIR.lower() in path[0].lower(), path)
        check("PATH keeps its registry type", before_path is None or path[1] == before_path[1], (before_path, path))
        check("Start Menu shortcut", os.path.exists(L.LNK))
        rc, o = L.ps("$s = (New-Object -ComObject WScript.Shell).CreateShortcut('%s'); $s.TargetPath + '|' + $s.Arguments" % L.LNK)
        check("the shortcut starts foxsyncw.exe gui", o.strip().lower() == (L.GUI + "|gui").lower(), o)
        check("Run key starts foxsyncw.exe tray", "foxsyncw.exe\" tray" in str(L.reg(L.RUNKEY, "foxsync tray")), L.reg(L.RUNKEY, "foxsync tray"))
        check("Windows Settings > Apps lists foxsync", (L.reg(APPS, "DisplayVersion") or [None])[0] == version, L.reg(APPS, "DisplayVersion"))
        xml = L.task_xml()
        check("scheduled task registered for foxsyncw.exe daemon", xml is not None and "foxsyncw.exe" in xml and "daemon" in xml, xml)
        check("the page is served by the installed program", bool(L.until(20, lambda: [p for p in L.running() if " ui" in p[2]])), L.running())
        check("the server address is remembered", L.SERVER in open(L.DATA + r"\config.json", encoding="utf-8").read())
        rc, o = L.start_task(L.task_name())   # this account has no desktop session, which the installed task needs
        check("the background sync runs", bool(L.until(30, L.daemons)), o + str(L.running()))

        print("== repair", flush=True)
        os.replace(L.GUI, L.RUN + r"\taken-away.exe")
        os.remove(L.LNK)
        p, w = open_window(program)
        check("the window of an installed foxsync offers to install again", w is not None and text(w, IDINSTALL) == "Install", windows_of_setup())
        if w:
            set_text(w, IDADDRESS, L.SERVER)
            click(w, IDINSTALL)
        check("its button repairs and closes the window", w is not None and ended(p, 120) and os.path.exists(L.GUI)
              and L.sha(L.GUI) == man["files"][NAMES[1]]["sha256"] and os.path.exists(L.LNK), w and text(w, IDPROGRESS))
        p = subprocess.run([L.GUI], capture_output=True, encoding="utf-8", errors="replace", env=L.ENV, timeout=60)
        check("the installed program without arguments opens its page, no window", p.returncode == 0 and "#c=" in p.stdout and not windows_of_setup(), p.stdout + p.stderr)
        links()
        starter(True)

        print("== a connected computer", flush=True)
        L.enrol()
        with open(L.DATA + r"\config.json", "rb") as f:
            config = f.read()
        rc, o = setup(program, "--server", "https://other.example.org", "--yes")
        with open(L.DATA + r"\config.json", "rb") as f:
            check("setup for another server changes nothing", rc != 0 and "Nothing was changed" in o and f.read() == config, o)
        rc, o = setup(program, "--yes")
        check("setup again for its own server", rc == 0, o)
        p, w = open_window(program)   # the file names another server than the one connected to
        if check("the window of a computer of another server", w is not None, windows_of_setup()):
            got = (text(w, IDHEADING), text(w, IDNOTE), text(w, IDINSTALL), text(w, IDOPEN))
            check("it says so and offers no installation", "another server" in got[0] and "Nothing was changed" in got[1] and got[2] == "" and got[3] == "Open", got)
            click(w, IDCANCEL)
            ended(p)

        print("== watching", flush=True)
        t = time.time()
        while time.time() - t < WATCH and not L.found(began):
            time.sleep(5)
        time.sleep(30 if L.found(began) else 0)
        hits = L.found(began)
        for h in hits:
            print("    " + h[:900], flush=True)
        check("Defender found nothing in %d s after setup" % (time.time() - t), not hits, "%d events" % len(hits))
        rules = L.found(began, L.CLOUD_RULE)
        check("Defender's cloud sent no new rule either", not rules, " / ".join(r[:60] for r in rules))
        check("the setup file and both programs are still there", all(os.path.exists(p) for p in (program, L.EXE, L.GUI)))
        check("the background sync still runs", len(L.daemons()) == 1, L.running())
        scan(program, began)

        print("== uninstall", flush=True)
        since = int(time.time())
        rc, o = L.sh([L.EXE, "uninstall", "--forget", "--yes"])
        note("uninstall --forget: " + " | ".join(o.split("\n")))
        check("uninstall works", rc == 0, o)
        L.until(30, lambda: not L.running())
        check("no program runs; task, login entry, Apps entry and shortcut are gone", not L.running() and not L.task_xml()
              and not L.reg(L.RUNKEY, "foxsync tray") and not L.reg(APPS, "DisplayName") and not os.path.exists(L.LNK), L.running())
        check("foxsync:// is no longer registered", L.reg(LINKKEY, "URL Protocol") is None, L.reg(LINKKEY, "URL Protocol"))
        L.until(20, lambda: not os.path.exists(L.DIR))
        if not os.path.exists(L.DIR):
            starter(False)
        else:
            note("the program folder is still there (%s), so the window of the computer-wide program was not tried" % os.listdir(L.DIR))
        check("the folder is out of the PATH", L.DIR.lower() not in str(L.reg("Environment", "Path")).lower(), L.reg("Environment", "Path"))
        time.sleep(30)
        check("Defender found nothing during the uninstall", not L.found(since), " / ".join(h[:200] for h in L.found(since)))
    finally:
        L.cleanup(worker, before_path)
        for f in (FROM + r"\sign.pem", L.RUN + r"\sign.pem"):   # the throwaway key does not stay on the computer
            if os.path.exists(f):
                os.remove(f)
        shutil.rmtree(L.RUN + r"\Downloads", ignore_errors=True)
        shutil.rmtree(FROM, ignore_errors=True)


L.finish("setup, ", main)
