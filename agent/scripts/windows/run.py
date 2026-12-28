"""The Windows side of agent/scripts/check-windows.py: tests and real browser syncs of one code bundle, side by side.

  python -I run.py <bundle> <branch> [--lifecycle | --setup <folder> | --msi <folder> | --update <old commit> <new commit>]

Works only under C:\\foxsync-test. Prints one line per check, the failing lines of a failed one, and exits non-zero
when anything failed. Full logs are in the directory it names.
"""
import hashlib, os, re, shutil, subprocess, sys, time
from concurrent.futures import ThreadPoolExecutor

BUNDLE, BRANCH = sys.argv[1], sys.argv[2]
BASE = r"C:\foxsync-test"
REPO = BASE + r"\repo"
AGENT, WORKER = REPO + r"\agent", REPO + r"\worker"
HERE = os.path.dirname(os.path.abspath(__file__))
OUT = BASE + r"\logs\check-" + time.strftime("%Y%m%d-%H%M%S")
NODE_DIR = r"C:\Program Files\nodejs"
# the engine tests mostly wait; one process takes several times as long as these
SHARDED = {"internal/engine": 16, "internal/doctor": 3, "internal/localui": 2}

os.makedirs(OUT)
os.makedirs(BASE + r"\home", exist_ok=True)
os.makedirs(BASE + r"\bin", exist_ok=True)
env = dict(os.environ, FOXSYNC_HOME=BASE + r"\home", FOXSYNC_NO_BROWSER="1", BROWSER="true", CI="true",
           WRANGLER_SEND_METRICS="false")
env["PATH"] = ";".join([r"C:\Program Files\Git\cmd", r"C:\Program Files\Go\bin", NODE_DIR, env["PATH"]])
failed, T0 = [], time.time()


def run(name, cmd, cwd=REPO, timeout=900):
    """Runs a command into its own log and returns (exit status, output)."""
    log = os.path.join(OUT, re.sub(r"\W+", "-", name) + ".log")
    with open(log, "w") as f:
        try:
            rc = subprocess.run(cmd, cwd=cwd, env=env, stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL,
                                timeout=timeout).returncode
        except (subprocess.TimeoutExpired, OSError) as e:
            f.write("\n%s\n" % e)
            rc = -1
    with open(log, encoding="utf-8", errors="replace") as f:
        return rc, re.sub(r"\x1b\[[0-9;]*m", "", f.read())


def report(name, ok, t, note="", detail=()):
    lines = ["%s %-24s %4.0fs  %s" % ("ok    " if ok else "FAILED", name, time.time() - t, note)]
    if not ok:
        failed.append(name)
        lines += ["         " + l[:220] for l in list(detail)[:25]]
    print("\n".join(lines), flush=True)


def go_failures(out):
    keep = [l for l in out.split("\n") if re.search(r"--- FAIL|^panic|^FAIL|_test\.go:\d+:|testing\.go:\d+:|^#|\.go:\d+:\d+:", l)]
    keep.sort(key=lambda l: not re.search(r"--- FAIL|^panic", l))
    return keep or out.strip().split("\n")[-15:]


def simple(name, cmd, cwd=AGENT):
    t = time.time()
    rc, out = run(name, cmd, cwd)
    report(name, rc == 0, t, detail=out.strip().split("\n")[-25:])


def sharded(pkg, shards, pool):
    """All tests of one package over several processes. The number that ran must equal the number listed."""
    t, name = time.time(), "go " + pkg
    exe, cwd = OUT + "\\" + pkg.replace("/", "-") + ".test.exe", AGENT + "\\" + pkg.replace("/", "\\")
    rc, out = run(name + " build", ["go", "test", "-c", "-o", exe, "./" + pkg], AGENT)
    if rc:
        return report(name, False, t, "does not build", go_failures(out))
    rc, listing = run(name + " list", [exe, "-test.list", "."], cwd)
    tests = [l for l in listing.split("\n") if re.match(r"(Test|Example|Fuzz)\w*$", l)]

    def one(i):
        part = tests[i::shards]
        if not part:
            return 0, ""
        return run("%s %d" % (name, i), [exe, "-test.v", "-test.timeout=10m", "-test.run", "^(" + "|".join(part) + ")$"], cwd)

    res = list(pool.map(one, range(shards)))
    ran = sum(len(re.findall(r"^--- (?:PASS|FAIL|SKIP): ", o, re.M)) for _, o in res)
    skipped = sum(len(re.findall(r"^\s*--- SKIP: ", o, re.M)) for _, o in res)
    bad = [l for r, o in res if r for l in go_failures(o)]
    if rc or ran != len(tests):
        bad.append("%d of %d tests ran" % (ran, len(tests)))
    report(name, not bad and bool(tests), t, "%d tests, %d skipped" % (ran, skipped), bad)


def go_rest():
    t = time.time()
    _, out = run("go list", ["go", "list", "./..."], AGENT)
    pk = [l for l in out.split("\n") if l.startswith("foxsync/") and l[len("foxsync/"):] not in SHARDED]
    rc, out = run("go other packages", ["go", "test", "-p", "3", *pk], AGENT)
    report("go other packages", rc == 0 and bool(pk), t, "%d packages" % len(re.findall(r"^ok\s", out, re.M)), go_failures(out))


def worker_tests():
    t = time.time()
    # a generous per-test limit: the default 5 s fails under load although nothing is wrong
    rc, out = run("worker tests", [NODE_DIR + r"\node.exe", r"node_modules\vitest\vitest.mjs", "run",
                                   "--testTimeout=30000", "--hookTimeout=60000"], WORKER)
    summary = " ".join((re.findall(r"^.*\bTests +\d.*$", out, re.M) or [""])[-1].split())
    bad = [l for l in out.split("\n") if re.search(r"×| FAIL |Error:", l)]
    report("Worker tests", rc == 0 and " passed" in summary, t, summary, bad or out.strip().split("\n")[-15:])


def browser_sync(browser, port):
    t = time.time()
    rc, out = run("sync " + browser, [sys.executable, "-I", HERE + r"\e2e.py", browser, str(port)], HERE, timeout=420)
    summary = (re.findall(r"^== \w+: (\d+ passed, \d+ failed)", out, re.M) or ["no result"])[-1]
    bad = [l for l in out.split("\n") if l.startswith("FAIL") or "Error" in l]
    report("sync " + browser, rc == 0, t, summary, bad or out.strip().split("\n")[-15:])


def checkout():
    git = ["git", "-c", "core.autocrlf=false", "-c", "core.longpaths=true"]
    if not os.path.isdir(REPO + r"\.git"):
        steps = [git + ["clone", "-b", BRANCH, BUNDLE, REPO]]
    else:   # the test computer's own copy: whatever an earlier run left in it goes
        steps = [git + ["-C", REPO, "fetch", BUNDLE, BRANCH], git + ["-C", REPO, "checkout", "-f", "-B", BRANCH, "FETCH_HEAD"],
                 git + ["-C", REPO, "clean", "-fdq", "-e", "node_modules"]]
    for i, cmd in enumerate(steps):
        rc, out = run("git %d" % i, cmd, BASE)
        if rc:
            sys.exit("git failed:\n" + out)
    print("code: " + run("git log", ["git", "-C", REPO, "log", "--oneline", "-1"])[1].strip(), flush=True)


def node_modules():
    """npm ci only when the lock file changed."""
    t = time.time()
    lock = hashlib.sha256(open(WORKER + r"\package-lock.json", "rb").read()).hexdigest()
    mark = WORKER + r"\node_modules\.lock-sha256"
    if os.path.exists(mark) and open(mark).read() == lock:
        return True
    rc, out = run("npm ci", ["cmd", "/c", "npm ci --no-audit --no-fund"], WORKER)
    if rc:
        report("npm ci", False, t, detail=out.strip().split("\n")[-15:])
        return False
    open(mark, "w").write(lock)
    report("npm ci", True, t)
    return True


print("logs: " + OUT, flush=True)
checkout()
have_node = node_modules()
os.makedirs(REPO + r"\ui\dist", exist_ok=True)   # wrangler.toml serves it; the GUI itself is not tested here
if "--update" in sys.argv:   # an older version updates itself with Defender watching
    at = sys.argv.index("--update")
    sys.exit(subprocess.run([sys.executable, "-I", HERE + r"\update.py", *sys.argv[at + 1:at + 3]], env=env, stdin=subprocess.DEVNULL).returncode
             if have_node else 1)
if "--careful" in sys.argv:   # the signed release used as a person uses it, with Defender watching (careful.py)
    at = sys.argv.index("--careful")
    sys.exit(subprocess.run([sys.executable, "-I", REPO + r"\agent\scripts\windows\careful.py", *sys.argv[at + 1:]], env=env,
                            stdin=subprocess.DEVNULL).returncode if have_node else 2)
if "--msi" in sys.argv:   # the MSI installed for all users (check-windows-msi.py)
    at = sys.argv.index("--msi")
    sys.exit(subprocess.run([sys.executable, "-I", REPO + r"\agent\scripts\windows\msi.py", sys.argv[at + 1]], env=env,
                            stdin=subprocess.DEVNULL).returncode if have_node else 2)
if "--setup" in sys.argv:   # `foxsync setup` with Defender watching
    at = sys.argv.index("--setup")
    sys.exit(subprocess.run([sys.executable, "-I", HERE + r"\setup.py", sys.argv[at + 1]], env=env, stdin=subprocess.DEVNULL).returncode
             if have_node else 1)
if "--lifecycle" in sys.argv:   # instead of the checks: installer, service, update and uninstall on this account
    sys.exit(subprocess.run([sys.executable, "-I", HERE + r"\lifecycle.py"], env=env, stdin=subprocess.DEVNULL).returncode
             if have_node else 1)
tests = ThreadPoolExecutor(12)
with ThreadPoolExecutor(12) as p:
    jobs = [p.submit(simple, "go vet", ["go", "vet", "./..."]),
            p.submit(simple, "go build", ["go", "build", "-o", BASE + r"\bin\foxsync.exe", "./cmd/foxsync"])]
    jobs[1].result()
    if have_node:
        jobs += [p.submit(worker_tests), p.submit(browser_sync, "firefox", 8799), p.submit(browser_sync, "waterfox", 8999)]
    jobs += [p.submit(go_rest)] + [p.submit(sharded, pkg, n, tests) for pkg, n in SHARDED.items()]
    for j in jobs:
        j.result()   # a crash in this script is an error, never a silent pass
print("\n%s in %.0fs on the Windows computer" % ("ALL GREEN" if not failed else "FAILED: " + ", ".join(failed), time.time() - T0))
if not failed:
    for f in os.listdir(OUT):
        if f.endswith(".exe"):
            os.remove(os.path.join(OUT, f))
sys.exit(1 if failed else 0)
