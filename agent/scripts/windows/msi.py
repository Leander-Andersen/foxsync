"""The MSI installed, upgraded, refused and uninstalled on this computer. Run elevated by check-windows-msi.py.

  python -I msi.py <folder with expected.json and the two MSIs>

Changes the machine (Program Files, HKLM, Start menu) and puts it back. Refuses to start when anything of a foxsync MSI
is there already. Never runs foxsync and never writes to the account's own one; it only reads it before and after.
Exit 0 all passed, 1 a check failed, 2 refused to start (nothing was done).
"""
import json, os, subprocess, sys, time

INSTALLED = r"C:\Program Files\foxsync"
NAME = "foxsync (starter for all users)"
REFUSAL = "A newer foxsync is already installed."
FINDINGS = "1006,1007,1008,1015,1016,1017,1018,1019,1116,1117,1118,1119"
failed = []


def check(name, ok, detail=""):
    print(("  PASS: " if ok else "  FAIL: ") + name + ("" if ok or not detail else "  [%s]" % str(detail)[:600]), flush=True)
    if not ok:
        failed.append(name)
    return ok


class Windows:
    """Everything that touches the computer (the test of this script puts a pretend one here)."""

    def ps(self, script):
        p = subprocess.run(["powershell", "-NoProfile", "-NonInteractive", "-Command",
                            "[Console]::OutputEncoding=[Text.Encoding]::UTF8; $ProgressPreference='SilentlyContinue'; " + script],
                           capture_output=True, encoding="utf-8", errors="replace", stdin=subprocess.DEVNULL, timeout=600)
        if p.returncode:
            raise RuntimeError("PowerShell: " + (p.stderr or p.stdout)[-600:])
        return p.stdout.strip()

    def json(self, script):
        return json.loads(self.ps(script + " | ConvertTo-Json -Compress -Depth 4"))

    def msiexec(self, args, log):
        p = subprocess.run(["msiexec", *args, "/qn", "/norestart", "MSIRESTARTMANAGERCONTROL=Disable", "/l*v", log], timeout=600)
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

    def own(self):
        """The foxsync of this account (and every running one), read only."""
        return self.json(r"""
$files = @{}
Get-ChildItem "$env:LOCALAPPDATA\foxsync\foxsync*.exe" -ErrorAction SilentlyContinue | ForEach-Object { $files[$_.Name] = (Get-FileHash $_.FullName).Hash }
$v = @{}
foreach ($p in 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run', 'HKCU:\Software\Classes\foxsync\shell\open\command',
               'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync', 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Run') {
  $k = Get-Item $p -ErrorAction SilentlyContinue
  if ($k) { $k.GetValueNames() | Where-Object { $p -notlike '*CurrentVersion\Run' -or $_ -like 'foxsync*' } | ForEach-Object { $v["$p $_"] = [string]$k.GetValue($_) } } }
@{ files = $files; registry = $v
   tasks = @(Get-ScheduledTask -ErrorAction SilentlyContinue | Where-Object { $_.TaskName -like 'foxsync*' -and $_.TaskName -notlike 'foxsync-test-*' } | ForEach-Object { $_.TaskName } | Sort-Object)
   services = @(Get-Service 'foxsync*' -ErrorAction SilentlyContinue | ForEach-Object { $_.Name })
   running = @(Get-Process 'foxsync*' -ErrorAction SilentlyContinue | ForEach-Object { $_.Id } | Sort-Object) }""")

    def defender(self):
        return self.json("$s = Get-MpComputerStatus; $p = Get-MpPreference; @{ on = ($s.AMServiceEnabled -and "
                         "$s.RealTimeProtectionEnabled); mode = [string]$s.AMRunningMode; exclusions = @(@($p.ExclusionPath) + "
                         "@($p.ExclusionProcess) + @($p.ExclusionExtension) | Where-Object { $_ }) }")

    def scan(self, path):
        exe = os.path.join(os.environ["ProgramFiles"], "Windows Defender", "MpCmdRun.exe")
        return subprocess.run([exe, "-Scan", "-ScanType", "3", "-File", path, "-DisableRemediation"], capture_output=True,
                              timeout=600).returncode == 0

    def found(self, since):
        out = self.ps("Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Windows Defender/Operational'; StartTime = "
                      "[DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime; Id = %s } -ErrorAction SilentlyContinue | "
                      "ForEach-Object { '{0} {1}' -f $_.Id, ($_.Message -replace '\\s+', ' ') }; exit 0" % (since, FINDINGS))
        return [l for l in out.splitlines() if l.strip()]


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


def run(w, folder, watch=120):
    with open(os.path.join(folder, "expected.json"), encoding="utf-8") as f:
        e = json.load(f)
    old, new = e["old"], e["new"]
    msi = lambda r: os.path.join(folder, r["file"])
    log = lambda name: os.path.join(folder, name + ".log")

    if not w.elevated():
        print("msi: refused: not running as an administrator")
        return 2
    before = w.machine(e["upgrade_code"])
    if not nothing(before):
        print("msi: refused: something of a foxsync MSI is here already, nothing was done: %s" % json.dumps(before)[:600])
        return 2
    d = w.defender()
    if not (d["on"] and d["mode"] == "Normal" and not d["exclusions"]):
        print("msi: refused: Defender is off or has exclusions, the run would prove nothing: %s" % json.dumps(d))
        return 2
    mine, since = w.own(), int(time.time())
    try:
        for r in (old, new):
            check("Defender scans " + r["file"], w.scan(msi(r)))
        rc, out = w.msiexec(["/i", msi(old), "SERVER=" + e["server"]], log("install"))
        if not check("silent install of %s with SERVER" % old["version"], rc == 0, "msiexec %s" % rc):
            return 1
        installed(w, e, old, "install")
        rc, out = w.msiexec(["/i", msi(new)], log("upgrade"))
        check("upgrade to %s without SERVER" % new["version"], rc == 0, "msiexec %s" % rc)
        installed(w, e, new, "upgrade")  # the address is kept, the program replaced
        rc, out = w.msiexec(["/i", msi(old)], log("older"))
        check("the older %s is refused" % old["version"], rc == 1603 and REFUSAL in out, "msiexec %s" % rc)
        installed(w, e, new, "after the refusal")
        check("Defender scans the installed program", w.scan(INSTALLED + r"\foxsyncw.exe"))
        rc, out = w.msiexec(["/x", new["product"]], log("uninstall"))
        check("msiexec /x", rc == 0, "msiexec %s" % rc)
        after = w.machine(e["upgrade_code"])
        check("nothing is left", nothing(after), after)
        time.sleep(watch)
        hits = w.found(since)
        check("Defender found nothing", not hits, " / ".join(h[:200] for h in hits))
    finally:
        # only the two products of this run, and only when they are still there
        for p in [p for p in w.machine(e["upgrade_code"])["products"] if p in (old["product"], new["product"])]:
            w.msiexec(["/x", p], log("cleanup"))
        now = w.own()
        check("this account's own foxsync is as before", now == mine, "before %s after %s" % (json.dumps(mine), json.dumps(now)))
    return 1 if failed else 0


if __name__ == "__main__":
    code = run(Windows(), sys.argv[1])
    print("== msi: %s" % ("passed" if code == 0 else "%d FAILED" % len(failed) if code == 1 else "not run"))
    sys.exit(code)
