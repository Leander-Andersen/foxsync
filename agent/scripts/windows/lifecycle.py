"""Install, background service, update and uninstall on a real Windows account, against a local Worker and a throwaway
signing key. Run by check-windows.py --lifecycle (after the normal checks have prepared the code copy).

It does NOT set FOXSYNC_HOME: the installer, the Run key, PATH and the scheduled task are those of the account that runs
it. Use an account made for testing. It refuses to start when that account already has foxsync, and removes what it made.
"""
import base64, hashlib, json, os, re, shutil, subprocess, sys, time, urllib.request, winreg

BASE = r"C:\foxsync-test"
REPO, WORKER, AGENT = BASE + r"\repo", BASE + r"\repo\worker", BASE + r"\repo\agent"
RUN = BASE + r"\lifecycle\%s" % time.strftime("%H%M%S")
PORT = 8799
SERVER = "http://127.0.0.1:%d" % PORT
NODE = r"C:\Program Files\nodejs\node.exe"
WRANGLER = WORKER + r"\node_modules\wrangler\bin\wrangler.js"
OPENSSL = r"C:\Program Files\Git\usr\bin\openssl.exe"
LOCAL, ROAMING = os.environ["LOCALAPPDATA"], os.environ["APPDATA"]
DIR, DATA = LOCAL + r"\foxsync", ROAMING + r"\foxsync"
EXE, GUI = DIR + r"\foxsync.exe", DIR + r"\foxsyncw.exe"
LNK = ROAMING + r"\Microsoft\Windows\Start Menu\Programs\foxsync.lnk"
RUNKEY = r"Software\Microsoft\Windows\CurrentVersion\Run"
ENV = dict(os.environ, FOXSYNC_NO_BROWSER="1", FOXSYNC_NO_GUI="1", BROWSER="true", WRANGLER_SEND_METRICS="false", CI="true")
ENV.pop("FOXSYNC_HOME", None)
ENV["PATH"] = r"C:\Program Files\Go\bin;" + ENV["PATH"]
results = []


def check(name, ok, detail=""):
    results.append(ok)
    print("%s %s%s" % ("PASS" if ok else "FAIL", name, "" if ok else "  -> " + str(detail)[-700:]), flush=True)
    return ok


def note(text):
    print("NOTE " + text, flush=True)


def sh(cmd, timeout=180, **kw):
    p = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace", timeout=timeout,
                       stdin=subprocess.DEVNULL, env=kw.pop("env", ENV), **kw)
    return p.returncode, p.stdout + p.stderr


def ps(command, timeout=180):
    return sh(["powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", command], timeout)


def reg(path, name):
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, path) as k:
            return winreg.QueryValueEx(k, name)
    except OSError:
        return None


def task_name():
    """This account's task: "foxsync-" and its SID."""
    return "foxsync-" + sh(["whoami", "/user", "/fo", "csv", "/nh"])[1].strip().split(",")[-1].strip('"')


def task_xml(name=None):
    rc, out = sh(["schtasks", "/Query", "/TN", name or task_name(), "/XML"])
    return out if rc == 0 else None


def running():
    """[(pid, name, command line, path)] of the foxsync programs of this session's installed copy."""
    rc, out = ps("Get-CimInstance Win32_Process -Filter \"Name like 'foxsync%'\" | Where-Object { $_.ExecutablePath -like '"
                 + DIR + "\\*' } | ForEach-Object { '{0}|{1}|{2}' -f $_.ProcessId, $_.Name, $_.CommandLine }")
    return [tuple(l.split("|", 2)) for l in out.splitlines() if l.count("|") >= 2]


def daemons():
    return [p for p in running() if re.search(r"\sdaemon(\s|$)", p[2])]


def until(seconds, what):
    end = time.time() + seconds
    while time.time() < end:
        v = what()
        if v:
            return v
        time.sleep(1)
    return what()


def version(exe=EXE):
    return (sh([exe, "version"])[1].split() + ["?", "?"])[1] if os.path.exists(exe) else "missing"


def sha(path):
    with open(path, "rb") as f:
        return hashlib.sha256(f.read()).hexdigest()


def doctor(when):
    rc, out = sh([EXE, "doctor"])
    lines = [l.strip() for l in out.splitlines() if re.match(r"\s*(FAIL|WARN)", l)]
    note("doctor %s: exit %d; %s" % (when, rc, (re.findall(r"^\s*(\d+ passed.*)$", out, re.M) or ["no summary"])[-1]))
    for l in lines:
        print("       " + l[:200], flush=True)
    return rc, out


def api(method, path, body=None):
    req = urllib.request.Request(SERVER + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                 headers={"X-Dev-Email": "dev@localhost", "Content-Type": "application/json", "Origin": SERVER})
    with urllib.request.urlopen(req, timeout=30) as r:
        return json.loads(r.read() or b"{}")


def sign(data_path, sig_path):
    rc, out = sh([OPENSSL, "pkeyutl", "-sign", "-rawin", "-inkey", RUN + r"\sign.pem", "-in", data_path, "-out", sig_path + ".bin"])
    assert rc == 0, out
    with open(sig_path + ".bin", "rb") as f:
        b = base64.b64encode(f.read()).decode()
    with open(sig_path, "w", newline="\n") as f:
        f.write(b + "\n")
    return b


def build(v, agent=AGENT):
    out = {}
    overlay = "%s\\overlay-%s.json" % (RUN, v)
    with open(overlay, "w") as f:   # the throwaway key instead of the real one
        json.dump({"Replace": {agent + r"\internal\release\pubkey.pem": RUN + r"\pub.pem"}}, f)
    for name, flags in (("foxsync-windows-amd64.exe", ""), ("foxsyncw-windows-amd64.exe", " -H=windowsgui")):
        out[name] = "%s\\%s\\%s" % (RUN, v, name)
        rc, o = sh(["go", "build", "-overlay", overlay, "-trimpath", "-ldflags",
                    "-X main.version=%s -X main.commit=e2e%s" % (v, flags), "-o", out[name], "./cmd/foxsync"],
                   cwd=agent, timeout=600, env=dict(ENV, CGO_ENABLED="0"))
        assert rc == 0, o
    return out


published = []


def publish(v, files, state, wrong_sha=None, tamper=False):
    """Signed manifest (per version and 'latest') and programs into the scratch R2."""
    d = "%s\\%s" % (RUN, v)
    entries = {n: {"sha256": "0" * 64 if n == wrong_sha else sha(p), "size": os.path.getsize(p)} for n, p in files.items()}
    man = d + r"\manifest.json"
    with open(man, "w", newline="\n") as f:
        json.dump({"version": v, "files": entries, "published_at": "2026-12-08T00:00:00Z"}, f, separators=(",", ":"))
    sign(man, man + ".sig")
    if tamper:
        with open(man, "a") as f:
            f.write(" ")
    puts = []
    for n, p in files.items():
        puts += ["agent/%s/%s" % (v, n), p, "application/octet-stream"]
    for base in ("agent/%s/" % v, "agent/"):
        puts += [base + "manifest.json", man, "application/json", base + "manifest.json.sig", man + ".sig", "text/plain"]
    rc, o = sh([NODE, REPO + r"\agent\scripts\r2put.mjs", WORKER, state, *puts], cwd=WORKER)
    assert rc == 0, o
    if published and published[-1] != v:
        time.sleep(31)   # the Worker keeps the list of releases for 30 s (worker/src/target.ts)
    published.append(v)


def install():
    return ps("irm %s/install.ps1 | iex" % SERVER, 300)


def defender():
    rc, out = ps("$s = Get-MpComputerStatus; $p = Get-MpPreference; @{ on = ($s.AMServiceEnabled -and $s.RealTimeProtectionEnabled "
                   "-and $s.BehaviorMonitorEnabled); mode = [string]$s.AMRunningMode; signatures = $s.AntivirusSignatureVersion; "
                   "cloud = $p.MAPSReporting; exclusions = @(@($p.ExclusionPath) + @($p.ExclusionProcess) + @($p.ExclusionExtension) "
                   "| Where-Object { $_ }) } | ConvertTo-Json -Compress")
    return json.loads(out)


FINDINGS = "1006,1007,1008,1015,1016,1017,1018,1019,1116,1117,1118,1119"
CLOUD_RULE = "2010"   # the cloud judged something new on this computer and sent a rule for it


def found(since, ids=FINDINGS):
    """What Defender detected or did since then, from its event log."""
    rc, out = ps("Get-WinEvent -FilterHashtable @{ LogName = 'Microsoft-Windows-Windows Defender/Operational'; "
                   "StartTime = [DateTimeOffset]::FromUnixTimeSeconds(%d).LocalDateTime; "
                   "Id = %s } -ErrorAction SilentlyContinue | "
                   "Sort-Object TimeCreated | ForEach-Object { '{0} {1} {2}' -f $_.TimeCreated.ToUniversalTime().ToString('HH:mm:ss'), "
                   "$_.Id, ($_.Message -replace '\\s+', ' ') }" % (since, ids))
    return [l for l in out.splitlines() if l.strip()]


def account_is_free():
    present = [x for x, there in (("folder " + DIR, os.path.exists(DIR)), ("folder " + DATA, os.path.exists(DATA)),
                                  ("Run key", reg(RUNKEY, "foxsync tray")), ("task", task_xml()), ("old task", task_xml("foxsync"))) if there]
    return not present or check("this account has no foxsync yet", False, present)


def new_key():
    os.makedirs(RUN)
    rc, o = sh([OPENSSL, "genpkey", "-algorithm", "ed25519", "-out", RUN + r"\sign.pem"])
    assert rc == 0, o
    rc, o = sh([OPENSSL, "pkey", "-in", RUN + r"\sign.pem", "-pubout", "-out", RUN + r"\pub.pem"])
    assert rc == 0, o


def start_worker(test_key=True):
    """test_key=False: the committed release key and policy signature, for real release files. (process, its state folder, the public key it hands out); check up() before use."""
    with open(RUN + r"\policy.canonical", "wb") as f:
        f.write(subprocess.check_output([NODE, "-e", 'process.stdout.write(JSON.stringify(JSON.parse(require("fs")'
                                         '.readFileSync(process.argv[1],"utf8"))))', REPO + r"\policy\default.json"]))
    policy_sig = sign(RUN + r"\policy.canonical", RUN + r"\policy.sig")
    pub = "".join(l.strip() for l in open(RUN + r"\pub.pem") if not l.startswith("-"))
    state = RUN + r"\wstate"
    os.makedirs(state + r"\v3\do\foxsync-ProfileDO")
    os.makedirs(REPO + r"\ui\dist", exist_ok=True)
    wlog = open(RUN + r"\wrangler.log", "w")
    sh([NODE, WRANGLER, "d1", "migrations", "apply", "DB", "--local", "--persist-to", state], cwd=WORKER)
    worker = subprocess.Popen(
        [NODE, WRANGLER, "dev", "--port", str(PORT), "--inspector-port", str(PORT + 100), "--ip", "127.0.0.1",
         "--persist-to", state, "--local-upstream", "127.0.0.1:%d" % PORT, "--var", "DEV_BYPASS_ACCESS:true",
         "--var", "DEV_BYPASS_LOCAL_ONLY:this-is-a-local-dev-server", "--var", "ACCESS_AUD:",
         "--var", "BOOTSTRAP_ADMINS:dev@localhost",
         *(["--var", "RELEASE_PUBKEY:" + pub, "--var", "POLICY_SIG:" + policy_sig] if test_key else [])],
        cwd=WORKER, env=ENV, stdout=wlog, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    return worker, state, pub


def up():
    try:
        return urllib.request.urlopen(SERVER + "/policy", timeout=2).read()
    except Exception:
        return None


def signup():
    for a, b in (("/app/api/signup", {}), ("/app/api/admin/signups/dev@localhost/approve", {"name": "Alice"})):
        try:
            api("POST", a, b)
        except Exception:
            pass   # already signed up


def enrol():
    log = RUN + r"\enroll.log"
    with open(log, "w") as f:
        p = subprocess.Popen([EXE, "enroll", "--server", SERVER, "--name", "DESKTOP", "--poll-interval", "1s"],
                             env=ENV, stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    code = until(30, lambda: re.search(r"code:\s+([A-Z0-9-]+)", open(log, errors="replace").read()))
    if code:
        signup()
        api("POST", "/app/api/enrollments/approve", {"user_code": code.group(1)})
    check("enrol", p.wait(90) == 0, open(log, errors="replace").read())


def start_task(name):
    """The installed task needs a user at the desktop: the same definition with a logon type that does not."""
    return ps("$p = New-ScheduledTaskPrincipal -UserId \"$env:COMPUTERNAME\\$env:USERNAME\" -LogonType S4U; "
              "Set-ScheduledTask -TaskName {0} -Principal $p | Out-Null; Start-ScheduledTask -TaskName {0}".format(name))


def cleanup(worker, before_path):
    print("== cleanup", flush=True)
    for name in (task_name(), "foxsync"):   # account_is_free: neither was there before this run
        ps("Unregister-ScheduledTask -TaskName %s -Confirm:$false -ErrorAction SilentlyContinue" % name)
    for p in running():
        sh(["taskkill", "/F", "/PID", p[0]])
    if worker:
        sh(["taskkill", "/T", "/F", "/PID", str(worker.pid)])
    try:
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, RUNKEY, 0, winreg.KEY_SET_VALUE) as k:
            winreg.DeleteValue(k, "foxsync tray")
    except OSError:
        pass
    with winreg.OpenKey(winreg.HKEY_CURRENT_USER, "Environment", 0, winreg.KEY_SET_VALUE) as k:
        if before_path is not None:
            winreg.SetValueEx(k, "Path", 0, before_path[1], before_path[0])
    try:
        winreg.DeleteKey(winreg.HKEY_CURRENT_USER, r"Software\Microsoft\Windows\CurrentVersion\Uninstall\foxsync")
    except OSError:
        pass
    time.sleep(2)
    shutil.rmtree(DIR, ignore_errors=True)
    shutil.rmtree(DATA, ignore_errors=True)
    if os.path.exists(LNK):
        os.remove(LNK)
    check("cleaned up: nothing of the test is left on the account", not any(
        (os.path.exists(DIR), os.path.exists(DATA), os.path.exists(LNK), reg(RUNKEY, "foxsync tray"), task_xml(), running())))


def main():
    before_path = reg("Environment", "Path")
    if not account_is_free():
        return
    worker = None
    try:
        new_key()
        v1, v2, v3, v4 = (build("0.90.%d" % n) for n in range(4))
        worker, state, pub = start_worker()
        if not check("local Worker up", until(90, up) is not None):
            return

        print("== installer", flush=True)
        publish("0.90.0", v1, state, tamper=True)
        rc, o = install()
        check("a badly signed release is not served, install.ps1 stops", "refusing to install" in o and not os.path.exists(EXE), o)
        publish("0.90.0", v1, state, wrong_sha="foxsyncw-windows-amd64.exe")
        rc, o = install()
        check("install.ps1 stops on a wrong checksum, nothing installed", "checksum mismatch" in o and not os.path.exists(EXE), o)
        publish("0.90.0", v1, state)
        # the installer's own signature check: the served script with another key in it
        rc, o = sh([OPENSSL, "genpkey", "-algorithm", "ed25519", "-out", RUN + r"\other.pem"])
        rc, o = sh([OPENSSL, "pkey", "-in", RUN + r"\other.pem", "-pubout"])
        other = "".join(l for l in o.split() if not l.startswith("-") and l not in ("BEGIN", "PUBLIC", "KEY-----", "END"))
        rc, o = ps("$s = (irm %s/install.ps1); $s -replace '%s', '%s' | iex" % (SERVER, re.escape(pub), other), 300)
        check("install.ps1 stops when the signature does not match its key", "INVALID" in o and not os.path.exists(EXE), o)
        rc, o = install()
        print("    " + o.strip().replace("\n", "\n    "), flush=True)
        check("install.ps1 installs both programs", version() == "0.90.0" and os.path.exists(GUI), o)
        path = reg("Environment", "Path")
        check("PATH has the folder", path is not None and DIR.lower() in path[0].lower(), path)
        check("PATH keeps its registry type", before_path is None or path[1] == before_path[1], (before_path, path))
        run = reg(RUNKEY, "foxsync tray")
        check("Run key starts foxsyncw.exe tray", run is not None and "foxsyncw.exe" in run[0] and run[0].endswith("tray"), run)
        xml = task_xml()
        check("scheduled task registered for foxsyncw.exe daemon", xml is not None and "foxsyncw.exe" in xml and "daemon" in xml, xml)
        check("Start Menu shortcut", os.path.exists(LNK))
        rc, o = install()
        check("a second install.ps1 run works, old programs kept as .prev", rc == 0 and os.path.exists(EXE + ".prev"), o)
        doctor("after install")

        print("== enrol", flush=True)
        enrol()
        token = next((d + r"\refresh_token" for d in (DIR, DATA) if os.path.exists(d + r"\refresh_token")), None)
        if check("token file found", token is not None):
            rc, o = sh(["icacls", token])
            print("    " + o.strip().replace("\n", "\n    "), flush=True)
            sddl = ps("(Get-Acl -LiteralPath '%s').Sddl" % token)[1]
            check("token file: no access for Users, Everyone or Authenticated Users",
                  not re.search(r";;;(WD|BU|AU)\)", sddl), sddl)

        print("== background service (scheduled task)", flush=True)
        rc, o = sh(["schtasks", "/Run", "/TN", task_name()])
        got = until(8, daemons)
        note("task as installed (InteractiveToken), account not logged on at a desktop: schtasks /Run exit %d, daemon %s"
             % (rc, "started" if got else "NOT started"))
        rc, o = sh([EXE, "install-service"])
        note("install-service says: " + " | ".join(l.strip() for l in o.splitlines()))
        rc, o = start_task(task_name())
        first = until(30, daemons)
        check("the task starts the daemon (test copy of the task with S4U logon)", len(first) == 1, o + str(running()))
        sh(["schtasks", "/Run", "/TN", task_name()])
        time.sleep(5)
        check("a second /Run starts no second daemon", len(daemons()) == 1, running())
        sh(["schtasks", "/End", "/TN", task_name()])
        check("/End stops the daemon", until(30, lambda: not daemons()), running())
        sh(["schtasks", "/Run", "/TN", task_name()])
        check("the task starts it again", len(until(30, daemons)) == 1, running())
        doctor("with the service running")

        print("== update while the daemon runs", flush=True)
        publish("0.90.1", v2, state)
        rc, o = sh([EXE, "update", "--check"])
        check("update --check offers 0.90.1", "0.90.1" in o, o)
        old = [d[0] for d in daemons()]
        rc, o = sh([EXE, "update"])
        print("    " + o.strip().replace("\n", "\n    "), flush=True)
        check("update to 0.90.1 while the daemon runs", rc == 0 and version() == "0.90.1", o)
        check("foxsyncw.exe replaced too", sha(GUI) == sha(v2["foxsyncw-windows-amd64.exe"]))
        check("both .prev files hold 0.90.0", sha(EXE + ".prev") == sha(v1["foxsync-windows-amd64.exe"])
              and sha(GUI + ".prev") == sha(v1["foxsyncw-windows-amd64.exe"]))
        new = until(90, lambda: [d for d in daemons() if d[0] not in old] if not any(d[0] in old for d in daemons()) else None)
        check("the daemon restarted itself on the new program, one daemon", bool(new) and len(daemons()) == 1, running())
        doctor("after update")

        publish("0.90.2", v3, state, wrong_sha="foxsyncw-windows-amd64.exe")
        rc, o = sh([EXE, "update"])
        check("a broken second download changes neither program",
              rc != 0 and sha(EXE) == sha(v2["foxsync-windows-amd64.exe"]) and sha(GUI) == sha(v2["foxsyncw-windows-amd64.exe"]), o)
        rc, o = sh([EXE, "update", "--rollback"])
        check("update --rollback restores both programs", rc == 0 and version() == "0.90.0"
              and sha(GUI) == sha(v1["foxsyncw-windows-amd64.exe"]), o)
        doctor("after rollback")

        print("== uninstall after a self-update", flush=True)
        # the daemon that restarts itself after an update is no longer the task's: ending the task would not reach it
        publish("0.90.3", v4, state)   # newer than the broken 0.90.2: the server's target is the newest
        old = [d[0] for d in daemons()]
        rc, o = sh([EXE, "update"])
        check("update again, daemon running", rc == 0 and version() == "0.90.3", o)
        check("the update message has no Linux words", not re.search(r"cron|autostart|systemd|daemon", o, re.I), o)
        check("the daemon restarted itself", bool(until(90, lambda: daemons() and not any(d[0] in old for d in daemons()))), running())
        sh(["schtasks", "/End", "/TN", task_name()])
        time.sleep(3)
        had = [d[0] for d in daemons()]
        check("the restarted daemon is outside the task (/End does not reach it)", len(had) == 1, running())
        log = DIR + r"\daemon.log"
        began = time.time()
        rc, o = sh([EXE, "uninstall-service"])
        print("    " + o.strip().replace("\n", "\n    "), flush=True)
        note("uninstall-service took %.1fs" % (time.time() - began))
        check("uninstall-service", rc == 0 and "stopped the background sync" in o, o)
        check("uninstall output has no Linux words", not re.search(r"cron|autostart|systemd|daemon", o, re.I), o)
        check("task removed", task_xml() is None)
        check("Run key removed", reg(RUNKEY, "foxsync tray") is None)
        check("uninstall-service stops the running daemon", not daemons(), "still running: %s (before: %s)" % (daemons(), had))
        tail = open(log, errors="replace").read().splitlines()[-3:]
        check("it left in an orderly way, not ended", any("asked to" in l for l in tail), tail)
        rc, o = sh([EXE, "install-service"])
        print("    " + o.strip().replace("\n", "\n    "), flush=True)
        check("install-service without a desktop sign-in does not say started", "and started" not in o and "next sign-in" in o, o)
        sh([EXE, "uninstall-service"])
        subprocess.Popen([GUI, "daemon"], env=ENV)
        until(20, daemons)
        rc, o = doctor("with a daemon and no service")
        check("doctor names a background sync without a service", "no service is installed" in o, o)
        rc, o = sh([EXE, "uninstall-service"])
        check("uninstall-service stops it although there was no task", "stopped the background sync" in o and not daemons(), o)
        rc, o = doctor("after uninstall")
        left = [x for x, there in (
            ("program folder: " + ", ".join(sorted(os.listdir(DIR))) if os.path.exists(DIR) else "", os.path.exists(DIR)),
            ("settings/state folder %APPDATA%\\foxsync: " + ", ".join(sorted(os.listdir(DATA))) if os.path.exists(DATA) else "",
             os.path.exists(DATA)),
            ("Start Menu shortcut", os.path.exists(LNK)),
            ("PATH entry", DIR.lower() in (reg("Environment", "Path") or ("",))[0].lower()),
            ("running: %s" % running(), running())) if there]
        for x in left:
            note("left behind: " + x)
    finally:
        cleanup(worker, before_path)


def finish(what, run):
    try:
        run()
    except Exception:
        import traceback
        traceback.print_exc()
        results.append(False)
    print("== lifecycle: %s%d passed, %d failed, run dir %s" % (what, sum(results), len(results) - sum(results), RUN))
    sys.exit(0 if results and all(results) else 1)


if __name__ == "__main__":
    finish("", main)
