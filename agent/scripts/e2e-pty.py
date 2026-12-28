"""Drives an interactive `foxsync enroll` on a pseudo terminal (used by e2e-prompt.sh). Python stdlib only.

usage: e2e-pty.py <mode> <foxsync> <server> <approver-email> <home-new-device> <home-first-device> <good-key> <other-key> <transcript>
mode: key     choose 1, enter a mistyped, a non-key and another account's key, then the right key
      share   choose 2 and let the first device share the key with `foxsync share-key`
      switch  choose 2, then type 1 to enter the recovery key instead
Prints PASS:/FAIL: lines; exit status 1 when anything failed."""
import json, os, pty, re, select, subprocess, sys, time, urllib.request

mode, FS, SERVER, EMAIL, HOME_B, HOME_A, GOOD, OTHER, TRANSCRIPT = sys.argv[1:10]
fails = 0
def ok(m): print("  PASS: " + m, flush=True)
def bad(m):
    global fails
    fails += 1
    print("  FAIL: " + m, flush=True)

env = dict(os.environ, FOXSYNC_HOME=HOME_B, FOXSYNC_TEST="1", FOXSYNC_TEST_KEY_POLL_MS="400", FOXSYNC_NO_BROWSER="1", BROWSER="true")
env.pop("DISPLAY", None); env.pop("WAYLAND_DISPLAY", None); env.pop("FOXSYNC_RECOVERY_KEY", None)
master, slave = pty.openpty()
p = subprocess.Popen([FS, "enroll", "--server", SERVER, "--name", "pty-" + mode, "--poll-interval", "1s"], stdin=slave, stdout=slave, stderr=slave, env=env, close_fds=True)
os.close(slave)
buf = ""
full = ""
def pump(t=0.2):
    global buf, full
    r, _, _ = select.select([master], [], [], t)
    if r:
        try:
            d = os.read(master, 4096)
        except OSError:
            return False
        if not d:
            return False
        buf += d.decode("utf-8", "replace")
        full += d.decode("utf-8", "replace")
    return True
def expect(pat, timeout=60):
    """wait for regex pat in the output not yet consumed; returns the match and consumes up to its end"""
    global buf
    end = time.time() + timeout
    while time.time() < end:
        m = re.search(pat, buf)
        if m:
            buf = buf[m.end():]
            return m
        if not pump() and p.poll() is not None and not re.search(pat, buf):
            break
    return None
def send(s): os.write(master, s.encode())

def approve(code):
    rq = urllib.request.Request(SERVER + "/app/api/enrollments/approve", data=json.dumps({"user_code": code}).encode(), method="POST",
                                headers={"X-Dev-Email": EMAIL, "Content-Type": "application/json", "Origin": SERVER})
    return urllib.request.urlopen(rq, timeout=15).status

m = expect(r"code:\s+([A-Z0-9]{4}-[A-Z0-9]{4})")
if not m: bad("the enroll output shows the approve code"); sys.exit(1)
approve(m.group(1))
dm = expect(r"This computer is (\w+)\.")
dev_id = dm.group(1) if dm else ""
m = expect(r"This computer needs the account key\.\s+\[1\] Paste recovery key\s+\[2\] Wait for another computer to share it \(fingerprint ([A-Z2-7]{4}(?:-[A-Z2-7]{4}){3})\)\s+Choose 1 or 2: ")
if not m: bad("the interactive prompt offers [1] recovery key and [2] share, with the fingerprint"); print(buf[-600:]); p.kill(); sys.exit(1)
fp = m.group(1); ok("the prompt offers [1] paste recovery key and [2] wait for another computer, showing the fingerprint " + fp)
send("x\n")
if expect(r"Please type 1 or 2\.", 10): ok("an invalid choice is refused and asked again")
else: bad("an invalid choice is refused")
if not expect(r"Choose 1 or 2: ", 10): bad("the menu comes back after an invalid choice")

def enter_key(label, key, pat):
    if not expect(r"Recovery key \(input is hidden", 15): bad("hidden key prompt before " + label); return False
    send(key + "\n")
    if pat is None: return True
    if expect(pat, 60): ok(label); return True
    bad(label + " (output: " + buf[-300:] + ")"); return False

if mode in ("key", "switch"):
    if mode == "switch":
        send("2\n")
        if expect(r"Waiting up to \d+ minutes\. Type 1 and Enter to use a recovery key instead\.", 15): ok("option 2 waits and offers to switch to the recovery key")
        else: bad("option 2 waits and offers to switch")
        time.sleep(1.5)
        send("1\n")
    else:
        send("1\n")
    if mode == "key":
        chars = list(GOOD.replace("-", "")); i = len(chars) - 3; chars[i] = "q" if chars[i] != "q" else "p"
        enter_key("a mistyped key is refused as a typing mistake (checksum)", "".join(chars), r"typing mistake")
        enter_key("a text that is not a recovery key is refused with its own message", "hello not a key", r"not a foxsync recovery key")
        enter_key("a recovery key of another account is refused as belonging to a different account", OTHER, r"belongs to a different account")
    good_typed = "  " + GOOD.replace("-", "").upper() + " "
    enter_key("the right key (no dashes, capitals, spaces around) is accepted", good_typed, r"installed from the recovery key")
else:  # share
    send("2\n")
    if not expect(r"Waiting up to \d+ minutes", 15): bad("option 2 waits")
    time.sleep(1.0)
    r = subprocess.run([FS, "share-key", dev_id, "--fingerprint", fp], env=dict(env, FOXSYNC_HOME=HOME_A), capture_output=True, text=True, timeout=60)
    if r.returncode == 0: ok("the first computer shared the key with `foxsync share-key`")
    else: bad("share-key failed: " + r.stdout + r.stderr)
    m = re.search(r"key check code for \w+: ([A-Z2-7-]+)", r.stdout)
    if m: ok("the sharing computer printed the key check code")
    else: bad("share-key printed no check code: " + r.stdout)
    if expect(r"Check code shown on the other computer", 60): ok("the waiting computer shows the offered key and asks for the code instead of trusting it")
    else: bad("the waiting computer asks for the check code")
    send("AAAA-AAAA\n")
    if expect(r"not the code on your other computer", 30): ok("a wrong code is refused")
    else: bad("a wrong code is refused")
    send((m.group(1) if m else "AAAA-AAAA") + "\n")
    if expect(r"Key confirmed", 60): ok("the right code confirms the key")
    else: bad("the right code confirms the key")

# then the privacy notice (design section 113): Enter leaves it for later, and enroll ends
if expect(r"Type y once you have read it, or press Enter to do that later: ", 60): ok("the privacy notice is shown with its address")
else: bad("the privacy notice is shown (output: " + buf[-300:] + ")")
send("\n")
if expect(r"Later: foxsync privacy read", 30): ok("the next line typed after the key step reaches the question")
else: bad("the Enter after the key step was lost")
try:
    rc = p.wait(timeout=30)
except subprocess.TimeoutExpired:
    p.kill(); rc = -1
if rc == 0: ok("enroll exited 0")
else: bad("enroll exit status %s" % rc)
pump(0.3)
open(TRANSCRIPT, "w").write(full)
sys.exit(1 if fails else 0)
