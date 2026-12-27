"""The MSI installed, upgraded, refused, repaired and uninstalled on this computer. Run elevated by check-windows-msi.py
(through run.py --msi, which puts the code here first).

  python -I msi.py <folder with expected.json, the MSIs, and the newest release's signed manifest.json and programs,
                    plus sign.pem, the THROWAWAY key they were signed with>

Changes the machine (Program Files, HKLM, Start menu) and puts it back. It also installs a foxsync of its own for the
account that runs it, against a local Worker, to see that the MSI leaves it and its connection alone, and removes it
again. Refuses to start when anything of a foxsync MSI is there already, or this account has a foxsync. Every other
account's foxsync is only read, before and after. Exit 0 all passed, 1 a check failed, 2 refused to start.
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

    def msiexec(self, args, log):
        # a timeout ends this very msiexec and no other
        p = subprocess.run(["msiexec", *args, "/qn", "/norestart", "MSIRESTARTMANAGERCONTROL=Disable", "/l*v", log], timeout=420)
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
        """The foxsync of every other account, read only: programs, keys, task, Run entry, registrations, processes."""
        return self.json(r"""
$me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$files = @{}; $reg = @{}
Get-CimInstance Win32_UserProfile | Where-Object { -not $_.Special -and $_.SID -ne $me } | ForEach-Object {
  $p = $_.LocalPath; $sid = $_.SID
  Get-ChildItem "$p\AppData\Local\foxsync\*.exe", "$p\AppData\Local\foxsync\*.prev", "$p\AppData\Local\foxsync\device.key",
                "$p\AppData\Local\foxsync\keyring.json" -ErrorAction SilentlyContinue | ForEach-Object { $files[$_.FullName] = (Get-FileHash $_.FullName).Hash }
  $c = "$p\AppData\Roaming\foxsync\config.json"
  if (Test-Path $c) { $j = Get-Content $c -Raw | ConvertFrom-Json; $files[$c] = "$($j.server) $($j.device_id)" }
  foreach ($k in 'Software\Microsoft\Windows\CurrentVersion\Run', 'Software\Classes\foxsync\shell\open\command',
                 'Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync') {
    $i = Get-Item "Registry::HKEY_USERS\$sid\$k" -ErrorAction SilentlyContinue
    if ($i) { $i.GetValueNames() | Where-Object { $k -notlike '*\Run' -or $_ -like 'foxsync*' } | ForEach-Object { $reg["$sid $k $_"] = [string]$i.GetValue($_) } } } }
$run = Get-Item 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Run' -ErrorAction SilentlyContinue
$run.GetValueNames() | Where-Object { $_ -like 'foxsync*' } | ForEach-Object { $reg["HKLM Run $_"] = [string]$run.GetValue($_) }
@{ files = $files; registry = $reg
   tasks = @(Get-ScheduledTask | Where-Object { $_.TaskName -like 'foxsync*' -and $_.TaskName -notlike 'foxsync-test-*' -and $_.TaskName -ne "foxsync-$me" } |
             ForEach-Object { "$($_.TaskName) $($_.Actions.Execute) $($_.Actions.Arguments)" } | Sort-Object)
   running = @(Get-Process 'foxsync*' -ErrorAction SilentlyContinue | Where-Object { $_.Path -notlike "$env:LOCALAPPDATA\*" -and
               $_.Path -notlike 'C:\Program Files\foxsync\*' -and $_.Path -notlike 'C:\foxsync-test\*' } |
               ForEach-Object { "$($_.Id) $($_.Path) $($_.StartTime.ToString('s'))" } | Sort-Object) }""")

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

    def server_up(self, folder):
        L = self.L
        os.makedirs(L.RUN)
        shutil.copy(os.path.join(folder, "sign.pem"), L.RUN + r"\sign.pem")
        rc, out = L.sh([L.OPENSSL, "pkey", "-in", L.RUN + r"\sign.pem", "-pubout", "-out", L.RUN + r"\pub.pem"])
        assert rc == 0, out
        self.worker, state, _ = L.start_worker(test_key=True)
        if not L.until(90, L.up):
            return False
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
        return True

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
        check("the other accounts' foxsync is as before (files, task, Run entry, processes)", now == theirs,
              "before %s after %s" % (json.dumps(theirs), json.dumps(now)))
    return 1 if failed else 0


if __name__ == "__main__":
    code = run(Windows(), sys.argv[1])
    print("== msi: %s" % ("passed" if code == 0 else "%d FAILED" % len(failed) if code == 1 else "not run"))
    sys.exit(code)
