#!/usr/bin/env python3
"""One command for every check, side by side, with a short result (DESIGN section 67).

  python3 -I agent/scripts/check.py                     quick: formatting, vet, Windows build, GUI files, GUI unit
                                                        tests, Worker types and tests, all Go tests, 160 random sync histories
  python3 -I agent/scripts/check.py --e2e "e2e-merge"   quick, then these end-to-end scenarios
  python3 -I agent/scripts/check.py --full              quick with 640 random histories, then every scenario
  python3 -I agent/scripts/check.py --release           --full, the browser scenarios again on the newest Firefox,
                                                        then 10 minutes of the soak test with both versions mixed
                                                        (--soak-minutes N for another length)

The stages run one after the other on purpose: the end-to-end scenarios have deadlines and must not compete with the
unit tests. Prints one line per check and the relevant lines of a failed one; full logs are in the directory it names.
Exit status 0 only when everything passed.
"""
import argparse, os, re, shutil, subprocess, sys, tempfile, time
from concurrent.futures import ThreadPoolExecutor

ROOT = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
AGENT, WORKER = os.path.join(ROOT, "agent"), os.path.join(ROOT, "worker")
# packages whose tests wait a lot: each is built once and its tests are spread over this many processes
SHARDED = {"internal/engine": 12, "internal/doctor": 6, "internal/localui": 3}

ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
ap.add_argument("--e2e", default="", metavar="NAMES")
ap.add_argument("--full", action="store_true")
ap.add_argument("--release", action="store_true")
ap.add_argument("--soak-minutes", type=int, default=10, metavar="N")
ap.add_argument("--port-base", type=int, default=19600, help="give parallel runs different values, 200 apart")
a = ap.parse_args()
a.full = a.full or a.release

env = dict(os.environ, FOXSYNC_NO_BROWSER="1", BROWSER="true", WRANGLER_SEND_METRICS="false")
env.pop("DISPLAY", None); env.pop("WAYLAND_DISPLAY", None)
env["PATH"] = os.path.expanduser("~/.local/go/bin") + ":" + env["PATH"]
OUT = tempfile.mkdtemp(prefix="foxsync-check-")
os.mkdir(OUT + "/tmp")
failed, T0 = [], time.time()


# the scenarios that start a real Firefox
BROWSER_SCENARIOS = " ".join(sorted(f[:-3] for f in os.listdir(os.path.join(AGENT, "scripts"))
                                    if re.fullmatch(r"e2e-(?!lib|all).*\.sh", f)
                                    and re.search(r"ff_run|FIREFOX", open(os.path.join(AGENT, "scripts", f)).read())))


def run(name, cmd, cwd=ROOT, extra=None, tmp=True):
    """Runs a command into its own log and returns (exit status, output)."""
    log = os.path.join(OUT, re.sub(r"\W+", "-", name) + ".log")
    e = dict(env, **(extra or {}))
    if tmp:
        e["TMPDIR"] = OUT + "/tmp"
    with open(log, "w") as f:
        rc = subprocess.call(cmd, cwd=cwd, env=e, stdout=f, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
    return rc, open(log, errors="replace").read()


def report(name, ok, t, note="", detail=()):
    print(f"{'ok    ' if ok else 'FAILED'} {name:<24} {time.time() - t:4.0f}s  {note}", flush=True)
    if not ok:
        failed.append(name)
        for line in list(detail)[:25]:
            print("         " + line[:240])


def simple(name, cmd, cwd=ROOT, good=lambda out: True, note=lambda out: ""):
    t = time.time()
    rc, out = run(name, cmd, cwd)
    report(name, rc == 0 and good(out), t, note(out), out.strip().split("\n")[-25:])


def go_failures(out):
    keep = [l for l in out.split("\n") if re.search(r"--- FAIL|^panic|DATA RACE|^FAIL|_test\.go:\d+:|^#|\.go:\d+:\d+:", l)]
    keep.sort(key=lambda l: not re.search(r"--- FAIL|^panic|DATA RACE", l))   # the names first: the list is cut short
    return keep or out.strip().split("\n")[-15:]


def sharded(pkg, shards, pool):
    """All tests of one package over several processes. The number of tests that ran must equal the number listed."""
    t, name = time.time(), "go " + pkg
    exe, cwd = os.path.join(OUT, pkg.replace("/", "-") + ".test"), os.path.join(AGENT, pkg)
    rc, out = run(name + " build", ["go", "test", "-c", "-o", exe, "./" + pkg], AGENT)
    if rc:
        return report(name, False, t, "does not build", go_failures(out)), None
    rc, listing = run(name + " list", [exe, "-test.list", "."], cwd)
    tests = [l for l in listing.split("\n") if re.match(r"(Test|Example|Fuzz)\w*$", l)]

    def one(i):
        part = tests[i::shards]
        if not part:
            return 0, ""
        return run(f"{name} {i}", [exe, "-test.v", "-test.timeout=10m", "-test.run", "^(" + "|".join(part) + ")$"], cwd)

    res = list(pool.map(one, range(shards)))
    ran = sum(len(re.findall(r"^--- (?:PASS|FAIL|SKIP): ", o, re.M)) for _, o in res)
    bad = [l for r, o in res if r for l in go_failures(o) if "--- PASS" not in l]
    if rc or ran != len(tests):
        bad.append(f"{ran} of {len(tests)} tests ran")
    report(name, not bad and bool(tests), t, f"{ran} tests", bad)
    return None, exe


def random_histories(exe, seeds, pool):
    """TestFuzzConflicts: simulated histories of three computers. Any failed seed fails the check."""
    t, procs = time.time(), 16
    per = (seeds + procs - 1) // procs

    def one(i):
        e = {"FOXSYNC_FUZZ_FROM": str(1 + i * per), "FOXSYNC_FUZZ_SEEDS": str(per), "FOXSYNC_FUZZ_JOBS": "2",
             "GOMAXPROCS": "2", "GOGC": "400"}
        return run(f"random {i}", [exe, "-test.v", "-test.run", "^TestFuzzConflicts$", "-test.timeout=20m"],
                   os.path.join(AGENT, "internal/engine"), e)

    res = list(pool.map(one, range(procs)))
    bad = [l.strip() for r, o in res if r for l in o.split("\n") if re.search(r"seed \d+:|^panic|FAIL", l)]
    if any("--- PASS: TestFuzzConflicts" not in o for _, o in res) and not bad:
        bad = ["the random test did not run"]
    report("random histories", not bad, t, f"{per * procs} histories", bad)


def go_tests(pool):
    exe = {}
    for pkg, f in [(p, pool.submit(sharded, p, n, tests_pool)) for p, n in SHARDED.items()]:
        exe[pkg] = f.result()[1]
    if exe["internal/engine"]:
        random_histories(exe["internal/engine"], 640 if a.full else 160, tests_pool)


def go_rest():
    t = time.time()
    _, out = run("go list", ["go", "list", "./..."], AGENT)
    pk = [l for l in out.split("\n") if l.startswith("foxsync/") and l[len("foxsync/"):] not in SHARDED]
    rc, out = run("go other packages", ["go", "test", *pk], AGENT)
    report("go other packages", rc == 0 and bool(pk), t, f"{out.count(chr(10) + 'ok') + out.startswith('ok')} packages", go_failures(out))


def e2e(names, title="end to end", firefox=""):
    t, d = time.time(), OUT + "/e2e" + ("-new" if firefox else "")
    rc, out = run(title, ["bash", "scripts/e2e-all.sh"], AGENT,
                  {"FOXSYNC_E2E_DIR": d, "FOXSYNC_E2E_PORT_BASE": str(a.port_base), **({"SCENARIOS": names} if names else {}),
                   **({"FOXSYNC_FIREFOX_BIN": firefox} if firefox else {})}, tmp=False)
    detail = []
    for s in re.findall(r"^(\S+) +FAILED", out, re.M):
        log = open(f"{d}/logs/{s}.log", errors="replace").read().split("\n") if os.path.exists(f"{d}/logs/{s}.log") else []
        detail += [f"{s}: {d}/logs/{s}.log"] + ([l for l in log if re.match(r" *FAIL:", l)] or log[-6:])[:6]
    n = len(re.findall(r"^e2e\S* +ok", out, re.M))
    report(title, rc == 0 and "ALL GREEN" in out and n > 0, t, f"{n} scenarios ok", detail or out.split("\n")[-10:])


print(f"logs: {OUT}", flush=True)
tests_pool = ThreadPoolExecutor(24)
with ThreadPoolExecutor(12) as p:
    jobs = [
        p.submit(simple, "gofmt", ["gofmt", "-l", "cmd", "internal", "scripts"], AGENT, lambda o: not o.strip()),
        p.submit(simple, "go vet", ["go", "vet", "./..."], AGENT),
        p.submit(simple, "Windows build", ["bash", "scripts/check-windows-build.sh"], AGENT),
        p.submit(simple, "GUI files", ["bash", "scripts/check-uiassets.sh"], AGENT),
        p.submit(simple, "GUI unit tests", ["node", "--experimental-strip-types", "tests/unit.mjs"], os.path.join(ROOT, "ui"),
                 lambda o: " unit tests passed" in o, lambda o: (re.findall(r"^(\d+) unit tests passed", o, re.M) or [""])[-1] + " tests"),
        p.submit(simple, "Worker types", ["node_modules/.bin/tsc", "--noEmit"], WORKER),
        p.submit(simple, "Worker tests", ["node_modules/.bin/vitest", "run"], WORKER, lambda o: " passed" in o,
                 lambda o: " ".join(re.sub(r"\x1b\[[0-9;]*m", "", (re.findall(r"^.*Tests .*$", o, re.M) or [""])[-1]).split())),
        p.submit(go_rest), p.submit(go_tests, p),
    ]
    for j in jobs:
        j.result()   # a crash in this script is an error, never a silent pass
if not failed and (a.full or a.e2e):
    e2e("" if a.full else a.e2e)
if not failed and a.release:
    t = time.time()
    rc, out = run("newest Firefox", ["bash", "scripts/get-firefox.sh"], AGENT)
    new = out.strip().split("\n")[-1]
    report("newest Firefox", rc == 0, t, new, out.strip().split("\n"))
    if rc == 0:
        e2e(BROWSER_SCENARIOS, "newest Firefox e2e", new)
if not failed and a.release:
    t = time.time()
    rc, out = run("soak", ["bash", "scripts/soak.sh", "--minutes", str(a.soak_minutes), "--out", OUT + "/soak"], AGENT,
                  {"FOXSYNC_FIREFOX_BIN": env.get("FOXSYNC_FIREFOX_BIN", "/usr/lib/firefox-esr/firefox-esr") + ":" + new}, tmp=False)
    report("soak test", rc == 0, t, (re.findall(r"^soak result: (.*)$", out, re.M) or [""])[-1], out.strip().split("\n")[-20:])

print(f"\n{'ALL GREEN' if not failed else 'FAILED: ' + ', '.join(failed)} in {time.time() - T0:.0f}s")
if not failed:
    shutil.rmtree(OUT, ignore_errors=True)   # about 1 GB of a RAM disk after a full run
sys.exit(1 if failed else 0)
