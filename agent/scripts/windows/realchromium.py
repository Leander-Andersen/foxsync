"""The Chrome family on the test computer, with the switch on in a build of this run (realuse.py --parts chromium).

Each browser gets a user-data folder inside a foxsync home of the run (FOXSYNC_HOME): the account's own browser folders
are not touched. The second computer is this one, with Chromium standing in for the same browser's folder.
"""
import json, os, shutil, subprocess

HERE = os.path.dirname(os.path.abspath(__file__))
VERSION = "0.14.0-b.92"
PF, PF86 = r"C:\Program Files", r"C:\Program Files (x86)"
# Vivaldi, Opera and Opera GX are not installed there: their packages, unpacked, as their makers publish them
UNPACKED = r"C:\foxsync-test\browsers"
BROWSERS = {   # family: (program, its folder below the Windows home, its folder below the Linux ~/.config)
    "chrome": (PF + r"\Google\Chrome\Application\chrome.exe", r"AppData\Local\Google\Chrome\User Data", "google-chrome"),
    "edge": (PF86 + r"\Microsoft\Edge\Application\msedge.exe", r"AppData\Local\Microsoft\Edge\User Data", "microsoft-edge"),
    "brave": (PF + r"\BraveSoftware\Brave-Browser\Application\brave.exe", r"AppData\Local\BraveSoftware\Brave-Browser\User Data", "BraveSoftware/Brave-Browser"),
    "vivaldi": (UNPACKED + r"\vivaldi-bin\vivaldi.exe", r"AppData\Local\Vivaldi\User Data", "vivaldi"),
    "opera": (UNPACKED + r"\opera\opera.exe", r"AppData\Roaming\Opera Software\Opera Stable", "opera"),
    "operagx": (UNPACKED + r"\operagx\opera.exe", r"AppData\Roaming\Opera Software\Opera GX Stable", "opera-gx"),
}
# two settings that travel, one the block list keeps on its computer (the home button: the browser protects it), one that
# names a folder of the computer
SHOW, TRACK, HOME_BUTTON, DOWNLOADS = "bookmark_bar.show_on_all_tabs", "enable_do_not_track", "browser.show_home_button", "download.default_directory"


def switched_on(R):
    """A copy of the tree with the one switch set, and its programs."""
    tree = R.W + "/chromium-tree"
    shutil.copytree(R.REPO + "/agent", tree + "/agent", ignore=lambda d, names: {"bin", "dist"} & set(names) if d == R.REPO + "/agent" else set())
    path = tree + "/agent/internal/discover/chromium.go"
    with open(path) as f:
        text = f.read()
    assert "var ChromiumOnWindows = false" in text
    with open(path, "w") as f:
        f.write(text.replace("var ChromiumOnWindows = false", "var ChromiumOnWindows = true"))
    return R.build(VERSION, tree, R.W + "/b/" + VERSION)


def run(R, box, built):
    programs = switched_on(R)
    boxdir = box.win + "\\" + VERSION
    R.sh(["ssh", *R.SSH, R.A.host, "cmd /c mkdir %s\\%s %s\\chromium" % (box.dir.replace("/", "\\"), VERSION, box.dir.replace("/", "\\"))])
    for n in ("foxsync-windows-amd64.exe", "foxsyncw-windows-amd64.exe"):
        box.send(programs + "/" + n, VERSION + "/" + n)
    box.send(HERE + "/chromium/cdp.py", "chromium/cdp.py")
    fs = boxdir + "\\foxsync-windows-amd64.exe"
    asked = R.A.browsers.split(",")
    key = ""
    for name, (exe, windir, lindir) in BROWSERS.items():
        if name not in asked or not box.exists(exe):
            R.row(name + " on Windows", "not tried", "the program is not on the test computer" if name in asked else "not asked for")
            continue
        try:
            key = one(R, box, programs, fs, name, exe, windir, lindir, key)
        except R.Detection:
            raise
        except Exception as e:
            R.row(name + ": broke off", "DOES NOT", str(e)[-700:])


def one(R, box, programs, fs, name, exe, windir, lindir, key):
    S = R.SERVER
    whome = box.win + "\\chr-" + name
    udd = whome + "\\" + windir
    profile = udd + "\\Default"   # Opera keeps the first profile in the folder itself: see below
    lhome = R.W + "/linc-" + name
    os.makedirs(lhome + "/h")
    lin = R.realbox.Computer(lhome, programs + "/foxsync-linux-amd64", {}, extra={"HOME": lhome + "/h", "FOXSYNC_TEST": "1",
                             "FOXSYNC_TEST_KEY_POLL_MS": "300", "FOXSYNC_TEST_ENROLL_POLL_MS": "300"})
    ludd = lhome + "/.config/" + lindir
    lprofile = ludd + "/Default"
    lexe = shutil.which("chromium")
    w = lambda *args: box.run(*args, exe=fs, more={"FOXSYNC_HOME": whome})

    def wsync(what):
        before = box.hashes(profile)
        rc, out = w("sync", profile)
        R.check("%s: %s leaves the sign-in files as they are" % (name, what), before and box.hashes(profile) == before, "before %s" % list(before))
        return rc, out

    box.chrome(exe, udd, [["visit", "about:blank"]])
    if not box.exists(profile + "\\Preferences"):
        profile = udd
    box.chrome(exe, udd, [["bm_add", [["Work", "Example åø", "https://example.org/a"], [None, "Docs", "https://example.org/docs"], ["other", "Other", "https://example.net/"]]]])
    got = box.chrome(exe, udd, [["setpref", SHOW, True], ["setpref", TRACK, True], ["setpref", HOME_BUTTON, True],
                                ["visit", S + "/policy?w1"], ["cookie_set"], ["wait", 35]])
    home_set = got[2]
    box.set_pref(profile, DOWNLOADS, box.home_dir + r"\made-up-downloads")
    # what the browser itself keeps over a restart, before foxsync has seen the profile
    kept = box.chrome(exe, udd, [["cookie_get"]])[0] == ["made-up"]
    box.set_site(profile, "example.org", 1.5)
    R.log("%s first steps on Windows: %s, site %s" % (name, got, box.site(profile, "example.org")))
    box.look(name + " started")
    rc, out = box.enroll(S, "Work-" + name, key, home=whome, exe=fs)
    found = R.re.search(r"fsrk1[a-z0-9-]+", out)
    key = key or (found.group(0) if found else "")
    R.check(name + ": connect", rc == 0, out)
    box.look(name + " connect")
    rc, out = w("profiles")
    R.check(name + ": found", rc == 0 and name in out.lower(), out)
    # a person's browser is often open: linking it works, and foxsync says what waits until it is closed
    got = box.chrome(exe, udd, [["foxsync", fs, whome, ["link", profile, "--new", "Sync " + name]], ["foxsync", fs, whome, ["push", profile]]])
    said = got[0][1] + got[1][1]
    R.check(name + ": linked while the browser is open", got[0][0] == 0, got[0][1])
    R.check(name + ": the first upload from an open browser says what waits", got[1][0] == 0 and R.re.search(r"browser closes|is closed", said), said)
    R.log("%s open: link says %r; upload says %r" % (name, " ".join(got[0][1].split()), " ".join(got[1][1].split())))
    before = box.hashes(profile)
    rc, out = w("push", profile)
    R.check(name + ": upload", rc == 0, out)
    R.check(name + ": upload leaves the sign-in files as they are", before and box.hashes(profile) == before, list(before))
    box.look(name + " upload")
    with open(R.W + "/cfg.json", "w") as f:
        f.write(box.read(whome + r"\AppData\Roaming\foxsync\config.json"))
    with open(R.W + "/cfg.json") as f:
        lid = json.load(f)["mappings"][0]["logical_id"]

    lin.chrome(lexe, ludd, [["visit", "about:blank"]])
    if profile == udd and name.startswith("opera"):
        R.log(name + ": Opera on Windows keeps the profile in its own folder; the stand-in here has it under Default")
    rc, out = lin.enroll(S, "Shop-" + name, key, home=lhome, exe=lin.fs)
    R.check(name + ": the second computer connects", rc == 0, out)
    R.ran(lin, name + ": link on Linux", "link", lprofile, "--to", lid, "--adopt")
    got = lin.chrome(lexe, ludd, [["tree"], ["getpref", SHOW], ["getpref", TRACK], ["getpref", HOME_BUTTON], ["getpref", DOWNLOADS]])
    R.check(name + ": bookmarks Windows -> Linux", any("Example åø" in b for b in got[0]) and len(got[0]) >= 3, got[0])
    R.check(name + ": settings Windows -> Linux", got[1] is True and got[2] is True, got[1:3])
    R.check(name + ": blocked settings (home button, download folder) stay on their computer", got[3] is not True and "made-up-downloads" not in str(got[4]), got[3:])
    R.check(name + ": history Windows -> Linux", S + "/policy?w1" in lin.visited(lprofile), "not in History")
    site = lin.site(lprofile, "example.org")
    R.check(name + ": zoom Windows -> Linux", site[0] == 1.5, site)
    R.check(name + ": site permission Windows -> Linux", site[1] == 2, site)

    lin.chrome(lexe, ludd, [["bm_add", [[None, "Back", "https://example.org/back"]]], ["setpref", TRACK, False], ["visit", S + "/policy?l1"]])
    lin.set_site(lprofile, "example.net", 2.0)
    R.ran(lin, name + ": upload from Linux", "sync", lprofile)
    rc, out = wsync("download")
    R.check(name + ": download", rc == 0, out)
    box.look(name + " download")
    got = box.chrome(exe, udd, [["tree"], ["getpref", SHOW], ["getpref", TRACK], ["getpref", HOME_BUTTON], ["getpref", DOWNLOADS], ["cookie_get"]])
    R.check(name + ": bookmarks Linux -> Windows", any(b.endswith("Back") for b in got[0]) and any("Example åø" in b for b in got[0]), got[0])
    R.check(name + ": settings Linux -> Windows", got[1] is True and got[2] is False, got[1:3])
    # Opera has no such home button to set: then only the folder is looked at
    R.check(name + ": own home button and download folder untouched", (got[3] is True or not home_set) and "made-up-downloads" in str(got[4]), got[3:5])
    if kept:
        R.check(name + ": the made-up sign-in cookie is still there", got[5] == ["made-up"], got[5])
    else:
        R.row(name + ": the made-up sign-in cookie is still there", "not tried", "the browser, driven this way, keeps no cookie over a restart even without foxsync")
    R.check(name + ": history Linux -> Windows", S + "/policy?l1" in box.visited(profile), "not in History")
    site = box.site(profile, "example.net")
    R.check(name + ": zoom and permission Linux -> Windows", site == [2.0, 2], site)
    # a change arrives while the browser is open: nothing is written under its feet, it comes once the browser is closed
    lin.chrome(lexe, ludd, [["bm_add", [[None, "WhileOpen", "https://example.org/open"]]]])
    R.ran(lin, name + ": upload from Linux", "sync", lprofile)
    got = box.chrome(exe, udd, [["foxsync", fs, whome, ["sync", profile]], ["wait", 5], ["tree"]])
    R.check(name + ": with the browser open the download waits", not any(b.endswith("WhileOpen") for b in got[2]), got)
    R.log("%s sync while open: %d %s" % (name, got[0][0], " ".join(got[0][1].split())[-200:]))
    wsync("download after closing")
    got = box.chrome(exe, udd, [["tree"]])
    R.check(name + ": the waiting change arrives after the browser closed", any(b.endswith("WhileOpen") for b in got[0]), got[0])
    got = box.chrome(exe, udd, [["tree"]])
    R.check(name + ": starts normally again, nothing reset", got[0] and not box.was_reset(profile), box.was_reset(profile))
    rc, out = w("extensions", profile)
    R.row(name + ": extensions from the store listed", "not tried", "none can be installed without a person; `extensions` answers: " + " ".join(out.split())[:200])
    box.look(name + " end")
    return key
