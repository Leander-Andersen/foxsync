#!/usr/bin/env python3
"""Containers in a REAL Firefox (headless, scratch profile). Used by e2e-containers.sh (DESIGN section 68).

  firefox-containers.py serve <port>                              the test website, until killed
  firefox-containers.py run <firefox> <profile> <port> [make <name> <value> | put <name> <value> | mark <name> -]...
  firefox-containers.py hold <firefox> <profile> <port> <dir> [...]   the same, then stay open until <dir>/stop exists
                                                                  (<dir>/ready is written when the browser is up)
Prints one JSON line: {"<container name>": {"id": n, "cookie": v, "ls": v, "idb": v, "cache": v, "opfs": v, "sw": n}}, the
container "" being no container; "ids" of a container are its number in containers.json. mark gives the website a
permission in the container; "perm" says whether a container has that permission."""
import http.server, json, os, shutil, signal, subprocess, sys, tempfile, time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from soak import Marionette

PAGE = b"""<!doctype html><script>
const rq=q=>new Promise((ok,no)=>{q.onsuccess=()=>ok(q.result);q.onerror=()=>no(q.error)});
async function db(){const q=indexedDB.open('site',1);q.onupgradeneeded=()=>q.result.createObjectStore('s');return rq(q)}
window.put=async v=>{document.cookie='c='+v+';max-age=100000';localStorage.setItem('k',v);
 const d=await db(),t=d.transaction('s','readwrite');t.objectStore('s').put(new Blob([v.repeat(100000)]),'b');
 await new Promise((ok,no)=>{t.oncomplete=ok;t.onabort=()=>no(t.error)});d.close();
 await (await caches.open('c')).put('/c',new Response(v));
 const f=await (await navigator.storage.getDirectory()).getFileHandle('f',{create:true});const w=await f.createWritable();await w.write(v);await w.close();
 await navigator.serviceWorker.register('/sw.js')};
window.get=async()=>{const o={sw:(await navigator.serviceWorker.getRegistrations()).length,cookie:(document.cookie.match(/c=([^;]*)/)||[])[1]||null,ls:localStorage.getItem('k'),idb:null,cache:null,opfs:null};
 if((await indexedDB.databases()).length){const d=await db();const b=await rq(d.transaction('s').objectStore('s').get('b'));d.close();
  if(b){const x=await b.text();const v=x.slice(0,b.size/100000);o.idb=x===v.repeat(100000)?v:'BAD'}}
 const r=await caches.match('/c');if(r)o.cache=await r.text();
 try{o.opfs=await (await (await (await navigator.storage.getDirectory()).getFileHandle('f')).getFile()).text()}catch(e){if(e.name!=='NotFoundError')o.opfs=String(e)}
 return o};
</script>"""

MAKE = """const [name,done]=arguments;let C;try{C=ChromeUtils.importESModule('resource://gre/modules/ContextualIdentityService.sys.mjs').ContextualIdentityService}catch(e){C=ChromeUtils.importESModule('moz-src:///toolkit/components/contextualidentity/ContextualIdentityService.sys.mjs').ContextualIdentityService}
if(name)C.create(name,'fingerprint','blue');done(C.getPublicIdentities().filter(i=>i.name).map(i=>[i.name,i.userContextId]))"""
OPEN = """const [url,id,done]=arguments;const t=gBrowser.addTab(url,{userContextId:id,triggeringPrincipal:Services.scriptSecurityManager.getSystemPrincipal()});
gBrowser.selectedTab=t;done(true)"""
PERM = """const [url,id,set,done]=arguments;const S=Services.scriptSecurityManager;
const p=S.createContentPrincipal(Services.io.newURI(url),{userContextId:id});
if(set)Services.perms.addFromPrincipal(p,'desktop-notification',Services.perms.ALLOW_ACTION);
done(Services.perms.testExactPermissionFromPrincipal(p,'desktop-notification')===Services.perms.ALLOW_ACTION)"""
CALL = """const [op,v,done]=arguments;const w=window.wrappedJSObject||window;
(async()=>{for(let i=0;i<100&&!w.get;i++)await new Promise(r=>setTimeout(r,100));return await w[op](v)})().then(r=>done(JSON.stringify(r===undefined?null:r)),e=>done(JSON.stringify({err:String(e)})))"""


class Web(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def do_GET(self):
        js = self.path == "/sw.js"
        self.send_response(200)
        self.send_header("content-type", "text/javascript" if js else "text/html")
        self.end_headers()
        self.wfile.write(b"self.onfetch=()=>{}" if js else PAGE)


def context(m, c):
    m.cmd("Marionette:SetContext", {"value": c})


def handles(m):
    h = m.cmd("WebDriver:GetWindowHandles", {})
    return h["value"] if isinstance(h, dict) else h


def in_container(m, url, ctx, op, value=None):
    """Opens a tab in container ctx, calls the page's put or get there and closes the tab."""
    context(m, "content")
    before = handles(m)
    first = before[0]
    m.js("chrome", OPEN, url, ctx)
    context(m, "content")
    for _ in range(100):
        new = [h for h in handles(m) if h not in before]
        if new:
            break
        time.sleep(0.1)
    m.cmd("WebDriver:SwitchToWindow", {"handle": new[0]})
    r = None
    for _ in range(100):
        if m.cmd("WebDriver:GetCurrentURL", {})["value"].startswith(url):
            break
        time.sleep(0.1)
    r = json.loads(m.js("content", CALL, op, value))
    m.cmd("WebDriver:CloseWindow", {})
    m.cmd("WebDriver:SwitchToWindow", {"handle": first})
    if isinstance(r, dict) and "err" in r:
        raise RuntimeError("the website cannot %s: %s" % (op, r["err"]))
    return r


def marionette_port(prefs, value=None):
    """Marionette notes its port in prefs.js, which would sync: it is set before a start and removed afterwards."""
    text = "".join(l for l in open(prefs).read().splitlines(True) if '"marionette.port"' not in l)
    open(prefs, "w").write(text if value is None else text + 'user_pref("marionette.port", %d);\n' % value)


def browser(firefox, profile, port, actions, hold=None):
    url = "http://127.0.0.1:%d/" % port
    prefs = os.path.join(profile, "prefs.js")
    marionette_port(prefs, 0)
    portfile = os.path.join(profile, "MarionetteActivePort")
    if os.path.exists(portfile):
        os.remove(portfile)
    home = tempfile.mkdtemp(prefix="ffhome-")
    env = dict(os.environ, HOME=home, XDG_CACHE_HOME=home + "/c", MOZ_HEADLESS="1", MOZ_DISABLE_AUTO_SAFE_MODE="1", MOZ_REMOTE_ALLOW_SYSTEM_ACCESS="1")
    env.pop("DISPLAY", None)
    env.pop("WAYLAND_DISPLAY", None)
    p = subprocess.Popen([firefox, "--headless", "--no-remote", "--marionette", "--remote-allow-system-access", "--profile", profile,
                          "about:blank"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
    try:
        for _ in range(600):
            if os.path.exists(portfile) and open(portfile).read().strip():
                break
            time.sleep(0.1)
        m = Marionette(int(open(portfile).read()))
        m.cmd("WebDriver:SetTimeouts", {"script": 30000})
        for op, name, value in actions:
            ids = dict(m.js("chrome", MAKE, name if op == "make" else None))
            if op == "mark":
                m.js("chrome", PERM, url, ids[name], True)
            else:
                in_container(m, url, ids[name], "put", value)
        ids = dict(m.js("chrome", MAKE, None))
        out = {}
        for name, ctx in [("", 0)] + sorted(ids.items()):
            got = in_container(m, url, ctx, "get")
            out[name] = dict(got, id=ctx, perm=m.js("chrome", PERM, url, ctx, False))
        print(json.dumps(out, sort_keys=True), flush=True)
        if hold:
            open(os.path.join(hold, "ready"), "w").close()
            for _ in range(3000):
                if os.path.exists(os.path.join(hold, "stop")):
                    break
                time.sleep(0.1)
        time.sleep(1)
        context(m, "chrome")
        try:  # quit the way a user does
            m.cmd("Marionette:Quit", {"flags": ["eAttemptQuit"]})
        except (OSError, RuntimeError):
            pass
        p.wait(30)
    finally:
        if p.poll() is None:
            os.killpg(p.pid, signal.SIGKILL)
            p.wait()
        shutil.rmtree(home, ignore_errors=True)
        marionette_port(prefs)


if __name__ == "__main__":
    if sys.argv[1] == "serve":
        http.server.ThreadingHTTPServer.allow_reuse_address = True
        http.server.ThreadingHTTPServer(("127.0.0.1", int(sys.argv[2])), Web).serve_forever()
    else:
        firefox, profile, port, rest = sys.argv[2], sys.argv[3], int(sys.argv[4]), sys.argv[5:]
        hold = rest.pop(0) if sys.argv[1] == "hold" else None
        browser(firefox, profile, port, [rest[i:i + 3] for i in range(0, len(rest), 3)], hold)
