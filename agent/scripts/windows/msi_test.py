"""The steps and guards of msi.py, against a pretend Windows. Run by e2e-installers.sh, on Linux:

  python3 -I agent/scripts/windows/msi_test.py
"""
import contextlib, importlib.util, io, json, os, tempfile

_spec = importlib.util.spec_from_file_location("msi", os.path.join(os.path.dirname(os.path.abspath(__file__)), "msi.py"))
M = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(M)

REL = lambda v, build, code: {"file": v + ".msi", "version": v, "triple": "0.13.0", "build": build, "product": code,
                              "exe_sha256": "sha-" + v}
ALL = [REL("0.13.0-b.1", "1", "{A}"), REL("0.13.0-b.2", "2", "{B}"), REL("0.13.0", "65535", "{C}")]
E = {"server": "http://127.0.0.1:8799", "upgrade_code": "{U}", "releases": ALL}


class Pretend:
    """A computer on which the MSI behaves as it should; a flag makes it go wrong."""

    def __init__(self, **wrong):
        self.wrong, self.now, self.server, self.calls = wrong, wrong.get("start"), None, []
        self.mine, self.damaged, self.touched = False, False, False

    def elevated(self):
        return not self.wrong.get("not_admin")

    def account_free(self):
        return not (self.mine or self.wrong.get("own_already"))

    def defender(self):
        return {"on": True, "mode": "Normal", "exclusions": self.wrong.get("exclusions", [])}

    def machine(self, code):
        r = self.now
        if not r:
            left = bool(self.wrong.get("leftover") and self.calls)
            return {"products": [], "folder": left, "files": {}, "key": False, "values": {}, "shortcut": None, "link": None, "apps": []}
        exe = M.INSTALLED + r"\foxsyncw.exe"
        files = {"foxsync.system": "x"} if self.damaged else {"foxsyncw.exe": r["exe_sha256"], "foxsync.system": "x"}
        return {"products": [r["product"]], "folder": True, "files": files, "key": True,
                "values": {"ServerUrl": self.server, "StartMenu": "1", "Build-0.13.0": r["build"]}, "shortcut": exe,
                "link": None if self.damaged else '"%s" link "%%1"' % exe, "apps": [r["triple"]]}

    def others(self):
        return {"running": [] if self.touched else [4]}

    def msiexec(self, args, log):
        self.calls.append((args[0], os.path.basename(args[1])))
        if args[0] == "/x":
            self.now = None
            return 0, ""
        r = next(x for x in ALL if args[1].endswith(x["file"]))
        if self.wrong.get("closes_theirs"):
            self.touched = True
        if args[0] == "/famus":
            self.damaged = bool(self.wrong.get("no_repair"))
            return 0, ""
        if self.now and int(r["build"]) < int(self.now["build"]) and not self.wrong.get("downgrades"):
            return 1603, "... " + M.REFUSAL + " ..."
        given = next((a[7:] for a in args if a.startswith("SERVER=")), None)
        self.server = given or (None if self.wrong.get("forgets") else self.server)
        self.now = r
        return 0, ""

    def server_up(self, folder):
        return True

    def first_start(self):
        return {"window": not self.wrong.get("no_window"), "address": E["server"], "made": False}

    def account_install(self):
        self.mine = True
        return ""

    def settings(self):
        changed = self.wrong.get("resets") and len(self.calls) > 1
        return {"server": E["server"], "device": "d2" if changed else "d1"}

    def connected(self, program=None):
        return not self.wrong.get("offline"), ""

    def damage(self):
        self.damaged = True

    def account_remove(self):
        self.mine = False
        return True

    def scan(self, path):
        return True

    def found(self, since):
        return self.wrong.get("found", [])


def run(**wrong):
    M.failed.clear()
    w, out = Pretend(**wrong), io.StringIO()
    with tempfile.TemporaryDirectory() as d:
        with open(os.path.join(d, "expected.json"), "w") as f:
            json.dump(E, f)
        with contextlib.redirect_stdout(out):
            code = M.run(w, d, watch=0)
    return code, w, out.getvalue()


code, w, out = run()
assert code == 0 and "FAIL" not in out, out
assert [c[0] for c in w.calls] == ["/i", "/i", "/i", "/i", "/i", "/famus", "/x"], w.calls

# refused: nothing is run at all, least of all an uninstall of what was there before
for wrong in ({"start": ALL[2]}, {"start": REL("9.9.9", "1", "{Z}")}, {"not_admin": True}, {"exclusions": ["C:\\"]},
              {"own_already": True}):
    code, w, out = run(**wrong)
    assert code == 2 and w.calls == [], (wrong, code, w.calls, out)

for wrong, says in (({"downgrades": True}, "is refused"), ({"forgets": True}, "registry has the server"),
                    ({"leftover": True}, "nothing is left"), ({"found": ["1116 x"]}, "Defender found nothing"),
                    ({"closes_theirs": True}, "other accounts' foxsync"), ({"no_window": True}, "first start shows setup"),
                    ({"resets": True}, "settings are untouched"), ({"offline": True}, "still syncs"),
                    ({"no_repair": True}, "repair: Program Files")):
    code, w, out = run(**wrong)
    assert code == 1 and any("FAIL" in l and says in l for l in out.splitlines()), (wrong, code, out)
    assert w.now is None and not w.mine, (wrong, "left installed")
print("msi.py: ok")
