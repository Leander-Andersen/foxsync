"""What the Windows runs on a real account share (msi.py, setup.py): a local Worker, a throwaway signing key, builds and
publishing, and looking at what Microsoft Defender found. Install, update and uninstall of the program a person gets are
tried by realuse.py.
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


def finish(what, run):
    try:
        run()
    except Exception:
        import traceback
        traceback.print_exc()
        results.append(False)
    print("== setup: %s%d passed, %d failed, run dir %s" % (what, sum(results), len(results) - sum(results), RUN))
    sys.exit(0 if results and all(results) else 1)
