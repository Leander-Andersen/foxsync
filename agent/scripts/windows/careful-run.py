#!/usr/bin/env python3
"""The one careful run of careful.py with the signed release files, from this computer, against a local server.

  python3 -I agent/scripts/windows/careful-run.py --ssh <ssh config> --host <alias> --release <dist/agent of the release> \
      --msi <foxsync-<version>.msi> --old <dist/agent of the release before it>

Both folders are signed releases as release.sh leaves them. The server runs here and is reached through the tunnel.
"""
import argparse, fcntl, json, os, shutil, subprocess, sys, time

HERE = os.path.dirname(os.path.abspath(__file__))
AGENT = os.path.dirname(os.path.dirname(HERE))
REPO = os.path.dirname(AGENT)
ap = argparse.ArgumentParser()
for name in ("--ssh", "--release", "--msi", "--old"):
    ap.add_argument(name, required=True)
ap.add_argument("--host", required=True)
ap.add_argument("--port", type=int, default=20600)
A = ap.parse_args()
W = os.path.expanduser("~/.cache/foxsync-realuse/careful-" + time.strftime("%m%d-%H%M%S"))
BOX = "fxreal/" + os.path.basename(W)
WIN = BOX.replace("/", "\\")
SSH = ["-F", A.ssh, "-o", "ControlMaster=no", "-o", "ControlPath=none"]
ENV = dict(os.environ, FOXSYNC_E2E_DIR=W + "/worker", FOXSYNC_E2E_PORT=str(A.port))


def manifest(folder):
    with open(folder + "/manifest.json") as f:
        return json.load(f)


def run(cmd, **kw):
    subprocess.run(cmd, check=True, stdin=subprocess.DEVNULL, **kw)


def publish(folder):
    version, puts = manifest(folder)["version"], []
    for n in manifest(folder)["files"]:
        puts += ["agent/%s/%s" % (version, n), "%s/%s/%s" % (folder, version, n), "application/octet-stream"]
    for n in ("manifest.json", "manifest.json.sig", "manifest-linux.json", "manifest-linux.json.sig"):
        for key in ("agent/" + n, "agent/%s/%s" % (version, n)):
            if os.path.exists(folder + "/" + n):
                puts += [key, folder + "/" + n, "application/json"]
    run(["node", AGENT + "/scripts/r2put.mjs", REPO + "/worker", W + "/worker/wstate", *puts])
    time.sleep(31)   # the Worker keeps the list of releases for 30 s


with open("/tmp/foxsync-%s.lock" % A.host, "a") as lock:
    fcntl.flock(lock, fcntl.LOCK_EX)
    os.makedirs(W + "/worker")
    old = "%s/%s" % (A.old, manifest(A.old)["version"])
    run(["bash", AGENT + "/scripts/e2e-worker.sh", "start"], env=ENV)
    tunnel = None
    try:
        publish(A.release)
        tunnel = subprocess.Popen(["ssh", *SSH, "-o", "ExitOnForwardFailure=yes", "-N", "-R", "%d:127.0.0.1:%d" % (A.port, A.port), A.host])
        run(["ssh", *SSH, A.host, "cmd /c mkdir %s\\old %s\\chromium" % (WIN, WIN)])
        for local, name in ((HERE + "/careful.py", "careful.py"), (HERE + "/realbox.py", "realbox.py"), (HERE + "/chromium/cdp.py", "chromium/cdp.py"), (A.msi, os.path.basename(A.msi)),
                            (old + "/foxsync-windows-amd64.exe", "old/foxsync-windows-amd64.exe"),
                            (old + "/foxsyncw-windows-amd64.exe", "old/foxsyncw-windows-amd64.exe")):
            run(["scp", "-q", *SSH, local, "%s:%s/%s" % (A.host, BOX, name)])
        code = subprocess.run(["ssh", *SSH, "-o", "ServerAliveInterval=30", A.host, "python -I -u %s\\careful.py %s\\%s --server http://127.0.0.1:%d --old %s\\old"
                               % (WIN, WIN, os.path.basename(A.msi), A.port, WIN)], stdin=subprocess.DEVNULL).returncode
    finally:
        if tunnel:
            tunnel.terminate()
        run(["bash", AGENT + "/scripts/e2e-worker.sh", "stop"], env=ENV)
sys.exit(code)
