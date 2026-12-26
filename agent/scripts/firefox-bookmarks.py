#!/usr/bin/env python3
"""Bookmarks in a REAL Firefox (headless, scratch profile). Used by e2e-bookmarkexpiry.sh (DESIGN section 82).

  firefox-bookmarks.py <firefox> <profile> add <guid> <url>     bookmark a page the browser never visited
  firefox-bookmarks.py <firefox> <profile> visit <url>          add a visit to the history
  firefox-bookmarks.py <firefox> <profile> backup               Firefox's daily backup of the bookmarks, now
  firefox-bookmarks.py <firefox> <profile> expire               Firefox's own removal of unused pages, now
Always prints the guids of the bookmarks that begin with E2E, one per line, as the browser sees them.
"""
import os, subprocess, sys, time

sys.dont_write_bytecode = True
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from soak import Marionette

HEAD = ("const args=[...arguments],done=args.pop();const {PlacesUtils}=ChromeUtils.importESModule('resource://gre/modules/PlacesUtils.sys.mjs');"
        "(async()=>{")
TAIL = "})().then(r=>done(r),e=>done('ERR '+e))"
JS = {
    "backup": "const {PlacesBackups}=ChromeUtils.importESModule('resource://gre/modules/PlacesBackups.sys.mjs');await PlacesBackups.create(0,true);",
    "add": "await PlacesUtils.bookmarks.insert({guid:args[0],parentGuid:'unfiled_____',url:args[1],title:args[0]});",
    "visit": "await PlacesUtils.history.insert({url:args[0],visits:[{date:new Date()}]});",
    # what the browser does by itself every three minutes: frecencies first, then the pages nothing points at
    "expire": "await Cc['@mozilla.org/places/frecency-recalculator;1'].getService(Ci.nsIObserver).wrappedJSObject.recalculateAnyOutdatedFrecencies();"
              "const t='places-expiration-finished';const p=new Promise(r=>Services.obs.addObserver(function o(){Services.obs.removeObserver(o,t);r()},t));"
              "Cc['@mozilla.org/places/expiration;1'].getService(Ci.nsIObserver).observe(null,'places-debug-start-expiration',100);"
              "await Promise.race([p,new Promise(r=>setTimeout(r,8000))]);",
}
LIST = ("const db=await PlacesUtils.promiseDBConnection();const q=await db.execute(\"SELECT b.guid FROM moz_bookmarks b JOIN moz_places h ON h.id=b.fk "
        "WHERE substr(b.guid,1,3)='E2E' ORDER BY 1\");return q.map(r=>r.getResultByIndex(0)).join('\\n');")

ff, prof, what, args = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4:]
port = os.path.join(prof, "MarionetteActivePort")
if os.path.exists(port):
    os.remove(port)


def port_pref(line):  # the port is this test's own business: it must not be in what foxsync syncs
    f = os.path.join(prof, "prefs.js")
    text = "".join(l for l in open(f).read().splitlines(True) if '"marionette.port"' not in l) if os.path.exists(f) else ""
    with open(f, "w") as o:
        o.write(text + line)


port_pref('user_pref("marionette.port", 0);\nuser_pref("remote.prefs.recommended", false);\n')
p = subprocess.Popen([ff, "--headless", "--no-remote", "--marionette", "--remote-allow-system-access", "--profile", prof, "about:blank"],
                     env=dict(os.environ, MOZ_HEADLESS="1", MOZ_REMOTE_ALLOW_SYSTEM_ACCESS="1"), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
try:
    end = time.time() + 60
    while time.time() < end and not (os.path.exists(port) and open(port).read().strip()):
        time.sleep(0.1)
    m = Marionette(int(open(port).read()))
    m.cmd("WebDriver:SetTimeouts", {"script": 60000})
    out = m.js("chrome", HEAD + JS[what] + LIST + TAIL, *args)
    try:
        m.cmd("Marionette:Quit", {"flags": ["eAttemptQuit"]})
    except OSError:
        pass
    p.wait(60)
finally:
    if p.poll() is None:
        p.terminate()
        p.wait(20)
    port_pref("")
print(out)
sys.exit(1 if str(out).startswith("ERR") else 0)
