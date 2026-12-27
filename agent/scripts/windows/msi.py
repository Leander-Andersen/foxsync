"""The MSI installed, upgraded, refused, repaired and uninstalled on this computer. Run elevated by check-windows-msi.py
(through run.py --msi, which puts the code here first).

  python -I msi.py <folder with expected.json, the MSIs, and the newest release's signed manifest.json and programs,
                    plus sign.pem, the THROWAWAY key they were signed with>

Changes the machine (Program Files, HKLM, Start menu) and puts it back. It also installs a foxsync of its own for the
account that runs it, against a local Worker, to see that the MSI leaves it and its connection alone, and removes it
again. Refuses to start when anything of a foxsync MSI is there already, or this account has a foxsync. Every other
account's foxsync is only listed (names, sizes, times, process ids), before and after. Exit 0 all passed, 1 a check failed, 2 refused to start.
"""
import ctypes, importlib.util, json, os, shutil, subprocess, sys, time

HERE = os.path.dirname(os.path.abspath(__file__))
INSTALLED = r"C:\Program Files\foxsync"
NAME = "foxsync (starter for all users)"
REFUSAL = "A newer foxsync is already installed."
failed = []


def check(name, ok, detail=""):
    print(("  PASS: " if ok else "  FAIL: ") + name + ("" if ok or not detail else "  [%s]" % str(detail)[:900]), flush=True)
    if not ok:
        failed.append(name)
    return ok


class Windows:
    """Everything that touches the computer (the test of this script puts a pretend one here)."""

    def __init__(self):
        spec = importlib.util.spec_from_file_location("lifecycle", os.path.join(HERE, "lifecycle.py"))
        self.L = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.L)
        self.worker = self.path = None

    def ps(self, script):
        p = subprocess.run(["powershell", "-NoProfile", "-NonInteractive", "-Command",
                            "[Console]::OutputEncoding=[Text.Encoding]::UTF8; $ProgressPreference='SilentlyContinue'; " + script],
                           capture_output=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL, timeout=180)
        if p.returncode:
            raise RuntimeError("PowerShell: " + (p.stderr or p.stdout)[-600:])
        return p.stdout.strip()

    def json(self, script):
        return json.loads(self.ps(script + " | ConvertTo-Json -Compress -Depth 4"))

    def msiexec(self, args, log, ui="/qn"):
        # a timeout ends this very msiexec and no other
        p = subprocess.run(["msiexec", *args, ui, "/norestart", "MSIRESTARTMANAGERCONTROL=Disable", "/l*v", log], timeout=420)
        try:
            with open(log, encoding="utf-16", errors="replace") as f:
                return p.returncode, f.read()
        except OSError:
            return p.returncode, ""

    def elevated(self):
        return self.ps("([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent())"
                       ".IsInRole('Administrators')") == "True"

    def machine(self, upgrade_code):
        """What of a foxsync MSI is on this computer."""
        return self.json(r"""
$i = New-Object -ComObject WindowsInstaller.Installer
$dir = 'C:\Program Files\foxsync'
$files = @{}
if (Test-Path $dir) { Get-ChildItem -Force $dir | ForEach-Object { $files[$_.Name] = (Get-FileHash $_.FullName -Algorithm SHA256).Hash.ToLower() } }
$values = @{}
$k = Get-Item 'HKLM:\Software\foxsync' -ErrorAction SilentlyContinue
if ($k) { $k.GetValueNames() | ForEach-Object { $values[$_] = [string]$k.GetValue($_) } }
$lnk = "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\foxsync.lnk"
$target = $null
if (Test-Path $lnk) { $target = (New-Object -ComObject WScript.Shell).CreateShortcut($lnk).TargetPath }
$link = $null
if (Test-Path 'HKLM:\Software\Classes\foxsync') {
  $link = [string](Get-ItemProperty 'HKLM:\Software\Classes\foxsync\shell\open\command' -ErrorAction SilentlyContinue).'(default)' }
@{ products = @($i.RelatedProducts('""" + upgrade_code + r"""') | ForEach-Object { $_ })
   folder = (Test-Path $dir); files = $files; key = [bool]$k; values = $values; shortcut = $target; link = $link
   apps = @(Get-ItemProperty 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\*' -ErrorAction SilentlyContinue |
            Where-Object DisplayName -eq '""" + NAME + r"""' | ForEach-Object { [string]$_.DisplayVersion }) }""")

    def others(self):
        """The foxsync of every other account: names, sizes and times from a directory listing, and process ids. No file
        there is opened, read or hashed: a virus scanner looks at whatever is opened, and it is somebody's own foxsync."""
        return self.json(r"""
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$files = @{}; $homes = @()
Get-CimInstance Win32_UserProfile | Where-Object { -not $_.Special -and $_.SID -ne $me } | ForEach-Object {
  $p = $_.LocalPath; $homes += $p
  Get-ChildItem "$p\AppData\Local\foxsync", "$p\AppData\Roaming\Microsoft\Windows\Start Menu\Programs" -File -ErrorAction SilentlyContinue |
    Where-Object { $_.Name -like '*.exe*' -or $_.Name -in 'device.key', 'keyring.json', 'foxsync.lnk' } |
    ForEach-Object { $files[$_.FullName] = "$($_.Length) $($_.LastWriteTimeUtc.ToString('s'))" } }
@{ files = $files
   running = @(Get-CimInstance Win32_Process -Filter "Name like 'foxsync%'" | Where-Object { $path = [string]$_.ExecutablePath
               @($homes | Where-Object { $path.StartsWith("$_\") }).Count } | ForEach-Object { [int]$_.ProcessId } | Sort-Object) }""")

    def defender(self):
        return self.L.defender()

    def scan(self, path):
        exe = os.path.join(os.environ["ProgramFiles"], "Windows Defender", "MpCmdRun.exe")
        return subprocess.run([exe, "-Scan", "-ScanType", "3", "-File", path, "-DisableRemediation"], capture_output=True,
                              timeout=300).returncode == 0

    def found(self, since):
        return self.L.found(since)

    # --- the account's own foxsync, made for this run ---

    def account_free(self):
        L = self.L
        return not any((os.path.exists(L.DIR), os.path.exists(L.DATA), L.reg(L.RUNKEY, "foxsync tray"), L.task_xml()))

    def server_up(self, folder, real=False):
        L = self.L
        os.makedirs(L.RUN)
        key = os.path.join(folder, "sign.pem")   # beside the releases, or one up for the own/ folder
        shutil.copy(key if os.path.exists(key) else os.path.join(os.path.dirname(folder), "sign.pem"), L.RUN + r"\sign.pem")
        rc, out = L.sh([L.OPENSSL, "pkey", "-in", L.RUN + r"\sign.pem", "-pubout", "-out", L.RUN + r"\pub.pem"])
        assert rc == 0, out
        self.worker, state, _ = L.start_worker(test_key=not real)   # real: a released version, signed with the release key
        if not L.until(90, L.up):
            return False
        self.state = state
        self.publish(folder)
        return True

    def publish(self, folder):
        L, state = self.L, self.state
        man = os.path.join(folder, "manifest.json")
        with open(man, encoding="utf-8") as f:
            version = json.load(f)["version"]
        puts = []
        for n in ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"):
            puts += ["agent/%s/%s" % (version, n), os.path.join(folder, n), "application/octet-stream"]
        for base in ("agent/%s/" % version, "agent/"):
            puts += [base + "manifest.json", man, "application/json", base + "manifest.json.sig", man + ".sig", "text/plain"]
        rc, out = L.sh([L.NODE, L.REPO + r"\agent\scripts\r2put.mjs", L.WORKER, state, *puts], cwd=L.WORKER)
        assert rc == 0, out

    def first_start(self):
        """Opens the starter as a person without a foxsync would, reads its window and presses Cancel."""
        from ctypes import wintypes
        L, user32 = self.L, ctypes.WinDLL("user32", use_last_error=True)
        user32.GetDlgItem.restype = wintypes.HWND
        user32.GetDlgItem.argtypes = [wintypes.HWND, ctypes.c_int]
        user32.SendMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, ctypes.c_void_p]
        user32.PostMessageW.argtypes = [wintypes.HWND, wintypes.UINT, wintypes.WPARAM, wintypes.LPARAM]
        proc_t = ctypes.WINFUNCTYPE(wintypes.BOOL, wintypes.HWND, wintypes.LPARAM)
        p = subprocess.Popen([INSTALLED + r"\foxsyncw.exe"], env=L.ENV, stdin=subprocess.DEVNULL)

        def window():
            seen = []

            def one(hwnd, _):
                pid = wintypes.DWORD()
                user32.GetWindowThreadProcessId(hwnd, ctypes.byref(pid))
                title = ctypes.create_unicode_buffer(100)
                user32.GetWindowTextW(hwnd, title, 100)
                if pid.value == p.pid and title.value == "Install foxsync":
                    seen.append(hwnd)
                return True
            user32.EnumWindows(proc_t(one), 0)
            return seen
        address, seen = "", None
        try:
            seen = L.until(30, window)
            if seen:
                buf = ctypes.create_unicode_buffer(600)
                user32.SendMessageW(user32.GetDlgItem(seen[0], 102), 0x000D, 600, ctypes.cast(buf, ctypes.c_void_p))
                address = buf.value
                user32.PostMessageW(seen[0], 0x0111, 2, 0)   # Cancel
                p.wait(30)
        finally:
            if p.poll() is None:
                p.kill()   # our own
        return {"window": bool(seen), "address": address, "made": os.path.exists(L.DIR) or os.path.exists(L.DATA)}

    def account_install(self):
        L = self.L
        self.path = L.reg("Environment", "Path")
        rc, out = L.install()
        if rc or not os.path.exists(L.EXE):
            return out[-600:]
        L.enrol()
        return "" if L.results and L.results[-1] else "enrol failed"

    def settings(self):
        L = self.L
        try:
            with open(L.DATA + r"\config.json", encoding="utf-8") as f:
                c = json.load(f)
            return {"server": c.get("server"), "device": c.get("device_id"), "key": L.sha(L.DIR + r"\device.key"),
                    "program": L.sha(L.EXE), "task": bool(L.task_xml()), "run": bool(L.reg(L.RUNKEY, "foxsync tray"))}
        except (OSError, ValueError) as e:
            return {"missing": str(e)}

    def connected(self, program=None):
        """A sync with the server, by the account's own foxsync, or through the starter's handover."""
        rc, out = self.L.sh([program or self.L.EXE, "sync"], timeout=120)
        return (rc == 0 or "no profiles are linked" in out), out[-300:]

    # --- an own foxsync that was there before the MSI ---

    def profile_free(self):
        return not os.path.exists(os.path.join(self.L.ROAMING, "Mozilla", "Firefox", "profiles.ini"))

    def make_profile(self):
        """A made-up Firefox profile, linked and synced."""
        root = os.path.join(self.L.ROAMING, "Mozilla", "Firefox")
        self.prof = os.path.join(root, "Profiles", "fxsmsitest.default")
        os.makedirs(self.prof)
        with open(os.path.join(root, "profiles.ini"), "w") as f:
            f.write("[Profile0]\nName=fxsmsitest\nIsRelative=1\nPath=Profiles/fxsmsitest.default\nDefault=1\n")
        with open(os.path.join(self.prof, "prefs.js"), "w") as f:
            f.write('user_pref("browser.startup.homepage", "https://example.org/");\n')
        rc, out = self.L.sh([self.L.EXE, "link", "fxsmsitest", "--new", "Made up"])
        if rc:
            return out[-600:]
        rc, out = self.L.sh([self.L.EXE, "sync"], timeout=120)
        return "" if rc == 0 else out[-600:]

    def change_and_sync(self, n):
        with open(os.path.join(self.prof, "user.js"), "w") as f:
            f.write('user_pref("browser.startup.page", %d);\n' % n)
        rc, out = self.L.sh([self.L.EXE, "sync"], timeout=120)
        return rc == 0 and "push" in out.lower(), out[-300:]

    def make_profile_as_person(self, ps):
        """The same made-up profile, linked with one command in PowerShell; the background sync does the rest."""
        root = os.path.join(self.L.ROAMING, "Mozilla", "Firefox")
        self.prof = os.path.join(root, "Profiles", "fxsmsitest.default")
        os.makedirs(self.prof)
        with open(os.path.join(root, "profiles.ini"), "w") as f:
            f.write("[Profile0]\nName=fxsmsitest\nIsRelative=1\nPath=Profiles/fxsmsitest.default\nDefault=1\n")
        with open(os.path.join(self.prof, "prefs.js"), "w") as f:
            f.write('user_pref("browser.startup.homepage", "https://example.org/");\n')
        rc, out = ps('& "%s" link fxsmsitest --new "Made up"' % self.L.EXE, "a person links a profile")
        return "" if rc == 0 else out[-600:]

    def browse(self, n):
        """What a person's browser leaves behind."""
        with open(os.path.join(self.prof, "user.js"), "w") as f:
            f.write('user_pref("browser.startup.page", %d);\n' % n)

    def remove_profile(self):
        root = os.path.join(self.L.ROAMING, "Mozilla", "Firefox")
        if getattr(self, "prof", None):
            shutil.rmtree(self.prof, ignore_errors=True)
            os.remove(os.path.join(root, "profiles.ini"))

    def start_background(self):
        """The daemon as the task runs it, and a tray as the Run key starts it at logon."""
        L = self.L
        L.start_task(L.task_name())
        L.until(30, L.daemons)
        if not self.processes()["tray"]:
            subprocess.Popen([L.GUI, "tray"], env=L.ENV, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL,
                             stderr=subprocess.DEVNULL, creationflags=0x8)   # no console of ours
        time.sleep(5)

    def processes(self):
        """This account's foxsync programs, the installed starter included: {kind: [pid path]}."""
        got = self.json("@{ p = @(Get-CimInstance Win32_Process -Filter \"Name like 'foxsync%'\" | Where-Object { "
                        "$_.ExecutablePath -like \"$env:LOCALAPPDATA\\foxsync\\*\" -or $_.ExecutablePath -like 'C:\\Program Files\\foxsync\\*' } | "
                        "ForEach-Object { '{0}|{1}|{2}' -f $_.ProcessId, $_.ExecutablePath, $_.CommandLine }) }")["p"]
        kinds = {"daemon": [], "tray": [], "other": []}
        for line in got:
            pid, path, cmd = line.split("|", 2)
            last = cmd.split()[-1] if cmd.split() else ""
            kinds[last if last in ("daemon", "tray") else "other"].append(pid + " " + path + ("" if last in ("daemon", "tray") else " :: " + cmd))
        return kinds

    def start_menu(self):
        """Every foxsync entry this person's Start menu is made of."""
        return self.json(r"""
$s = New-Object -ComObject WScript.Shell
@{ e = @(Get-ChildItem "$env:ProgramData\Microsoft\Windows\Start Menu", "$env:APPDATA\Microsoft\Windows\Start Menu" -Recurse -Filter 'foxsync*.lnk' |
         ForEach-Object { $l = $s.CreateShortcut($_.FullName)
           @{ name = $_.BaseName; machine = $_.FullName.StartsWith($env:ProgramData); target = $l.TargetPath; args = $l.Arguments } }) }""")["e"]

    def open_entry(self, entry):
        """What a click on a Start menu entry does, and what there is to see 15 s later."""
        L = self.L
        session = L.DATA + r"\ui-session.json"
        for path in (session, L.DIR + r"\ui-session.json"):
            if os.path.exists(path):
                self.stop_page(path)
        p = subprocess.Popen([entry["target"], *entry["args"].split()], env=L.ENV, stdin=subprocess.DEVNULL,
                             stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        time.sleep(15)
        seen = self.processes()
        pages = self.json("@{ p = @(Get-NetTCPConnection -State Listen -ErrorAction SilentlyContinue | ForEach-Object { "
                          "$x = Get-Process -Id $_.OwningProcess -ErrorAction SilentlyContinue; if ($x.Path -like \"$env:LOCALAPPDATA\\foxsync\\*\" "
                          "-or $x.Path -like 'C:\\Program Files\\foxsync\\*') { '{0} {1}' -f $x.Id, $x.Path } } | Sort-Object -Unique) }")["p"]
        result = {"exit": p.poll(), "pages": pages, "processes": seen}
        keep = [l.split()[0] for l in seen["daemon"] + seen["tray"]]
        for line in [x for x in pages if x.split()[0] not in keep] + seen["other"]:
            pid = line.split()[0]
            L.sh(["taskkill", "/F", "/PID", pid])   # started by the click above
        if p.poll() is None:
            p.kill()
        return result

    def stop_page(self, path):
        try:
            with open(path, encoding="utf-8") as f:
                pid = str(int(json.load(f)["pid"]))
        except (OSError, ValueError, KeyError):
            return
        if any(l.split()[0] == pid for l in self.processes()["other"]):
            self.L.sh(["taskkill", "/F", "/PID", pid])

    def restart_daemon(self):
        """What the next sign-in does: the background sync starts again."""
        L = self.L
        for proc in L.daemons():
            L.sh(["taskkill", "/F", "/PID", proc[0]])
        L.start_task(L.task_name())
        L.until(30, L.daemons)
        time.sleep(5)

    def own_update(self):
        rc, out = self.L.sh([self.L.EXE, "update"], timeout=180)
        return self.L.version(), "%s %s" % (rc, out[-300:])

    def damage(self):
        os.remove(INSTALLED + r"\foxsyncw.exe")
        self.ps(r"Remove-Item -Recurse 'HKLM:\Software\Classes\foxsync'")

    def account_remove(self):
        """Only what this run made for this account (it had no foxsync before), and the local Worker."""
        L = self.L
        if os.path.exists(L.EXE):
            L.sh([L.EXE, "uninstall", "--yes", "--forget"])
        L.ps("Unregister-ScheduledTask -TaskName %s -Confirm:$false -ErrorAction SilentlyContinue" % L.task_name())
        for proc in L.running():
            L.sh(["taskkill", "/F", "/PID", proc[0]])
        if self.path is not None:
            import winreg
            with winreg.OpenKey(winreg.HKEY_CURRENT_USER, "Environment", 0, winreg.KEY_SET_VALUE) as k:
                winreg.SetValueEx(k, "Path", 0, self.path[1], self.path[0])
        time.sleep(3)
        shutil.rmtree(L.DIR, ignore_errors=True)
        shutil.rmtree(L.DATA, ignore_errors=True)
        if self.worker:
            L.sh(["taskkill", "/T", "/F", "/PID", str(self.worker.pid)])
        return self.account_free() and not L.running()


def nothing(m):
    return not (m["products"] or m["folder"] or m["key"] or m["shortcut"] or m["link"] or m["apps"])


def installed(w, e, r, how):
    """The machine after installing release r."""
    m = w.machine(e["upgrade_code"])
    check(how + ": this version is the one installed product", m["products"] == [r["product"]], m["products"])
    check(how + ": Apps lists it once", m["apps"] == [r["triple"]], m["apps"])
    check(how + ": Program Files has the program and the marker", sorted(m["files"]) == ["foxsync.system", "foxsyncw.exe"], m["files"])
    check(how + ": the program is the one of this version", m["files"].get("foxsyncw.exe") == r["exe_sha256"])
    check(how + ": the registry has the server and the build",
          m["values"] == {"ServerUrl": e["server"], "StartMenu": "1", "Build-" + r["triple"]: r["build"]}, m["values"])
    check(how + ": the Start menu entry opens the program", m["shortcut"] == INSTALLED + r"\foxsyncw.exe", m["shortcut"])
    check(how + ": the foxsync:// link runs it", m["link"] == '"%s\\foxsyncw.exe" link "%%1"' % INSTALLED, m["link"])


def defender_quiet(w, since, when):
    hits = w.found(since)
    for h in hits:
        print("    " + h[:900], flush=True)
    check("Defender found nothing " + when, not hits, "%d events, above" % len(hits))


def run(w, folder, watch=180):
    with open(os.path.join(folder, "expected.json"), encoding="utf-8") as f:
        e = json.load(f)
    releases = e["releases"]
    first, last = releases[0], releases[-1]
    msi = lambda r: os.path.join(folder, r["file"])
    log = lambda name: os.path.join(folder, name + ".log")

    if not w.elevated():
        print("msi: refused: not running as an administrator")
        return 2
    before = w.machine(e["upgrade_code"])
    if not nothing(before):
        print("msi: refused: something of a foxsync MSI is here already, nothing was done: %s" % json.dumps(before)[:600])
        return 2
    if not w.account_free():
        print("msi: refused: this account has a foxsync already, nothing was done")
        return 2
    d = w.defender()
    print("  NOTE Defender: %s" % json.dumps(d), flush=True)
    if not (d["on"] and d["mode"] == "Normal" and not d["exclusions"]):
        print("msi: refused: Defender is off or has exclusions, the run would prove nothing")
        return 2
    theirs, since = w.others(), int(time.time())
    print("  NOTE other accounts' foxsync before: %s" % json.dumps(theirs), flush=True)
    for h in w.found(since - 3600):
        print("  NOTE Defender in the hour before this run: " + h[:600], flush=True)
    try:
        for r in releases:
            check("Defender scans " + r["file"], w.scan(msi(r)))
        if not check("local test server up", w.server_up(folder)):
            return 1
        rc, out = w.msiexec(["/i", msi(first), "SERVER=" + e["server"]], log("install"))
        if not check("silent install of %s with SERVER" % first["version"], rc == 0, "msiexec %s" % rc):
            return 1
        installed(w, e, first, "install")

        s = w.first_start()
        check("without an own foxsync the first start shows setup, with the server filled in",
              s["window"] and e["server"].split("//")[1] in s["address"], s)
        check("Cancel there makes nothing", not s["made"])
        err = w.account_install()
        if not check("this account gets its own foxsync and connects it", not err, err):
            return 1
        mine = w.settings()
        check("its settings are there", mine.get("server") == e["server"] and mine.get("device"), mine)

        def kept(how):
            now = w.settings()
            check(how + ": the account's own foxsync and its settings are untouched", now == mine, "%s != %s" % (now, mine))
            ok, out = w.connected()
            check(how + ": it still syncs with the server", ok, out)

        for r in releases[1:]:
            how = "upgrade to " + r["version"]
            rc, out = w.msiexec(["/i", msi(r)], log(how.replace(" ", "-")))
            check(how + " without SERVER", rc == 0, "msiexec %s" % rc)
            installed(w, e, r, how)  # the address is kept, the program replaced
            kept(how)
        ok, out = w.connected(INSTALLED + r"\foxsyncw.exe")
        check("the starter hands over to the account's own foxsync", ok, out)
        for r in releases[:-1]:
            rc, out = w.msiexec(["/i", msi(r)], log("older-" + r["version"]))
            check("the older %s is refused" % r["version"], rc == 1603 and REFUSAL in out, "msiexec %s" % rc)
        installed(w, e, last, "after the refusals")

        w.damage()
        rc, out = w.msiexec(["/famus", msi(last)], log("repair"))
        check("repair after the program and the link were removed", rc == 0, "msiexec %s" % rc)
        installed(w, e, last, "repair")
        kept("repair")
        check("Defender scans the installed program", w.scan(INSTALLED + r"\foxsyncw.exe"))
        defender_quiet(w, since, "during install, upgrades and repair")

        rc, out = w.msiexec(["/x", last["product"]], log("uninstall"))
        check("msiexec /x", rc == 0, "msiexec %s" % rc)
        after = w.machine(e["upgrade_code"])
        check("nothing is left", nothing(after), after)
        kept("after msiexec /x")
        time.sleep(watch)
        defender_quiet(w, since, "%d s after it all" % watch)
    finally:
        # only the products of this run, and only when they are still there
        ours = [r["product"] for r in releases]
        for p in [p for p in w.machine(e["upgrade_code"])["products"] if p in ours]:
            w.msiexec(["/x", p], log("cleanup"))
        check("this account is as before: no foxsync", w.account_remove())
        left = w.machine(e["upgrade_code"])
        check("at the end nothing of the MSI is on the computer", nothing(left), left)
        now = w.others()
        check("the other accounts' foxsync is as before (listing of its files, process ids)", now == theirs,
              "before %s after %s" % (json.dumps(theirs), json.dumps(now)))
    return 1 if failed else 0


OTHER = "https://other.example.org"


def run_over(w, folder, watch=180):
    """The MSI installed for the first time on a computer whose person has a connected foxsync of an older version."""
    with open(os.path.join(folder, "expected.json"), encoding="utf-8") as f:
        e = json.load(f)
    first, last, old = e["releases"][0], e["releases"][-1], e["own"]
    msi = lambda r: os.path.join(folder, r["file"])
    log = lambda name: os.path.join(folder, name + ".log")
    if not w.elevated():
        print("msi: refused: not running as an administrator")
        return 2
    before = w.machine(e["upgrade_code"])
    if not nothing(before):
        print("msi: refused: something of a foxsync MSI is here already, nothing was done: %s" % json.dumps(before)[:600])
        return 2
    if not (w.account_free() and w.profile_free()):
        print("msi: refused: this account has a foxsync or a Firefox profiles.ini already, nothing was done")
        return 2
    d = w.defender()
    if not (d["on"] and d["mode"] == "Normal" and not d["exclusions"]):
        print("msi: refused: Defender is off or has exclusions, the run would prove nothing")
        return 2
    theirs, since = w.others(), int(time.time())
    try:
        if not check("local test server up, serving %s" % old, w.server_up(os.path.join(folder, "own"), e.get("real", False))):
            return 1
        err = w.account_install()
        if not check("this account installs foxsync %s and connects it" % old, not err, err):
            return 1
        err = w.make_profile()
        if not check("a made-up profile is linked and synced", not err, err):
            return 1
        w.start_background()
        mine, procs, menu = w.settings(), w.processes(), w.start_menu()
        print("  NOTE before the MSI: %s ; %s" % (json.dumps(procs), json.dumps(menu)), flush=True)
        check("one daemon runs", len(procs["daemon"]) == 1, procs)
        step, updated = [1], []

        def same(p):
            # an update restarts the daemon at a moment of its own: from then on only the number counts
            return all(len(p[k]) == len(procs[k]) if updated else p[k] == procs[k] for k in ("daemon", "tray"))

        def kept(how):
            now = w.settings()
            check(how + ": copy, settings, key and connection are the same", now == mine, "%s != %s" % (now, mine))
            step[0] += 1
            ok, out = w.change_and_sync(step[0])
            check(how + ": a change is synced", ok, out)
            p = w.processes()
            check(how + ": the same daemon and tray, no second one", same(p), "%s != %s" % (p, procs))

        original = [x for x in menu if not x["machine"]]

        def opens(how, own_entries, says):
            entries = w.start_menu()
            mach = [x for x in entries if x["machine"]]
            check(how + ": " + says, len(mach) == 1 and [x for x in entries if not x["machine"]] == own_entries, entries)
            if len(mach) != 1:
                return
            s = w.open_entry(mach[0])
            print("  NOTE %s, a click on the MSI's entry: %s" % (how, json.dumps(s)), flush=True)
            own = "\\foxsync\\foxsyncw.exe"
            check(how + ": the MSI's entry opens the own copy's page", bool(s["pages"]) and
                  all("Program Files" not in x and own in x for x in s["pages"]), s)
            p = s["processes"]
            check(how + ": the click starts no second daemon or tray", same(p), p)

        rc, out = w.msiexec(["/i", msi(first)], log("over"), ui="/qb")
        if not check("first MSI install, /qb without SERVER", rc == 0, "msiexec %s" % rc):
            return 1
        m = w.machine(e["upgrade_code"])
        check("no server address in the registry", "ServerUrl" not in m["values"], m["values"])
        kept("after the MSI")
        print("  NOTE Start menu now: %s" % json.dumps(w.start_menu()), flush=True)
        opens("own %s" % old, original, "the old copy keeps its Start menu entry beside the MSI's")
        rc, out = w.msiexec(["/i", msi(last), "SERVER=" + OTHER], log("over-server"), ui="/qb")
        check("the next MSI with SERVER of another address", rc == 0, "msiexec %s" % rc)
        check("the registry has that address", w.machine(e["upgrade_code"])["values"].get("ServerUrl") == OTHER)
        kept("another SERVER")

        now, out = None, ""
        if not e.get("real"):   # a released program takes no update signed with the throwaway key
            w.publish(folder)
            time.sleep(31)   # the Worker keeps the list of releases for 30 s
            now, out = w.own_update()
        if not e.get("real") and check("the own copy updates itself to %s" % last["version"], now == last["version"], "%s %s" % (now, out)):
            updated.append(True)
            time.sleep(5)
            w.start_background()
            mine, procs, menu = w.settings(), w.processes(), w.start_menu()
            opens("own %s, another SERVER" % last["version"], [], "one Start menu entry, the MSI's")
            kept("own %s" % last["version"])

        rc, out = w.msiexec(["/x", last["product"]], log("over-uninstall"), ui="/qb")
        check("msiexec /x", rc == 0, "msiexec %s" % rc)
        check("nothing of the MSI is left", nothing(w.machine(e["upgrade_code"])))
        kept("after msiexec /x")
        w.restart_daemon()
        entries = w.start_menu()
        check("at the next start of the background sync the own Start menu entry is back, the only one",
              entries == original and len(entries) == 1, entries)
        time.sleep(watch)
        defender_quiet(w, since, "from start to %d s after the end" % watch)
    finally:
        ours = [r["product"] for r in e["releases"]]
        for p in [p for p in w.machine(e["upgrade_code"])["products"] if p in ours]:
            w.msiexec(["/x", p], log("cleanup"))
        check("this account is as before: no foxsync", w.account_remove())
        w.remove_profile()
        check("at the end nothing of the MSI is on the computer", nothing(w.machine(e["upgrade_code"])))
        now = w.others()
        check("the other accounts' foxsync is as before (listing of its files, process ids)", now == theirs,
              "before %s after %s" % (json.dumps(theirs), json.dumps(now)))
    return 1 if failed else 0


if __name__ == "__main__":
    with open(os.path.join(sys.argv[1], "expected.json"), encoding="utf-8") as f:
        over = "own" in json.load(f)
    code = (run_over if over else run)(Windows(), sys.argv[1])
    print("== msi: %s" % ("passed" if code == 0 else "%d FAILED" % len(failed) if code == 1 else "not run"))
    sys.exit(code)
