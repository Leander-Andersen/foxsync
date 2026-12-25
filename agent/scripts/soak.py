#!/usr/bin/env python3
"""Random soak test: several worlds side by side, each with its own local Worker, account and three computers with
real Firefox profiles (driven through Marionette, a local web page and a small add-on). Run through soak.sh.

Truth: every synced thing ("unit": an add-on database, a bookmark, a pref, a container) carries a unique token per
write, and each token knows which tokens it was written on top of. After a settle round every computer must agree, and
every token that was synced must be an ancestor of the value in use, unless a listed conflict names the unit.
Data that never syncs (website data, add-on OPFS) must stay exactly as that computer left it. Add-on dynamic rules
sync; worlds that start on an old version leave them alone, since those versions cannot carry them."""
import argparse, glob, sqlite3, tempfile, http.server, json, os, random, re, shutil, signal, socket, subprocess, sys, threading, time, traceback, urllib.request, zipfile

H = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(H, "..", ".."))
ROOT = os.path.abspath(os.environ.get("FOXSYNC_SOAK_DIR", "/tmp/foxsync-soak-%d" % os.getuid()))
BASE = int(os.environ.get("FOXSYNC_SOAK_PORT_BASE", "24000"))
# one Firefox, or several separated by ":" (the computers take turns: people have different versions)
FIREFOX = os.environ.get("FOXSYNC_FIREFOX_BIN", "/usr/local/bin/firefox-esr").split(":")
NEW = os.path.join(ROOT, "bin", "foxsync")
ADDON = "soak@example.org"
OLDVERSIONS = ["v0.11.0-b.7", "v0.11.0-b.8"]   # what computers run today; --versions for older ones
ADMIN = "dev@localhost"
STOP = threading.Event()

BG = r"""
const rq=(q)=>new Promise((ok,no)=>{q.onsuccess=()=>ok(q.result);q.onerror=()=>no(q.error)});
async function db(){const q=indexedDB.open('v',1);q.onupgradeneeded=()=>q.result.createObjectStore('s');return rq(q)}
async function opfs(set){const d=await navigator.storage.getDirectory();if(set){const h=await d.getFileHandle('f',{create:true});const w=await h.createWritable();await w.write(set);await w.close()}
 try{return await (await (await d.getFileHandle('f')).getFile()).text()}catch(e){if(e.name==='NotFoundError')return null;throw e}}
// a value too large for the database itself (its own file in idb/N.files), and one that does not compress
function noise(s){let h=1;for(const c of s)h=(h*31+c.charCodeAt(0))|0;h=h||1;const a=new Uint8Array(1500000);for(let i=0;i<a.length;i++){h^=h<<13;h^=h>>>17;h^=h<<5;a[i]=33+((h>>>0)%90)}return new TextDecoder().decode(a)}
const H={
 async local(v){if(v){await browser.storage.local.set({state:v});if(/[05]$/.test(v.rev))await browser.storage.local.set({big:{rev:v.rev,data:noise(v.rev)}})}
  const g=await browser.storage.local.get(['state','big']);if(g.big&&g.big.data!==noise(g.big.rev))throw new Error('the large value is damaged');return g.state||null},
 async idb(v){const d=await db();if(v){const t=d.transaction('s','readwrite');t.objectStore('s').put({...v,blob:new Blob([v.rev.repeat(120000)])},'state');await new Promise((ok,no)=>{t.oncomplete=ok;t.onabort=()=>no(t.error||'aborted');t.onerror=(e)=>no(e.target.error||t.error||'error without a reason')})}
  const r=await rq(d.transaction('s').objectStore('s').get('state'));d.close();if(!r)return null;const x=await r.blob.text();return {rev:r.rev,keys:r.keys,blobok:x===r.rev.repeat(120000)}},
 async ls(v){if(v)localStorage.setItem('state',JSON.stringify(v));return JSON.parse(localStorage.getItem('state'))},
 async opfs(v){return opfs(v)},
 async dnr(v){const cur=await browser.declarativeNetRequest.getDynamicRules();if(v)await browser.declarativeNetRequest.updateDynamicRules({removeRuleIds:cur.map(r=>r.id),addRules:[{id:1,condition:{urlFilter:v},action:{type:'block'}}]});
  const r=await browser.declarativeNetRequest.getDynamicRules();return r.length?r[0].condition.urlFilter:null}};
browser.runtime.onMessage.addListener(async m=>{try{return {ok:await H[m.op](m.v)}}catch(e){return {err:String(e)}}});
"""
CS = r"""window.addEventListener('message',async e=>{const m=e.data;if(!m||!m.soak)return;let r;try{r=await browser.runtime.sendMessage(m.soak)}catch(x){r={err:String(x)}}window.postMessage({soakr:m.id,r},'*')});
document.documentElement.dataset.soak='1';"""
PAGE = b"<!doctype html><title>soak</title><p>soak"

# run in the web page: the website's own storage
SITE = """const [v,done]=arguments;(async()=>{const o={};const w=window;
const rq=q=>new Promise((ok,no)=>{q.onsuccess=()=>ok(q.result);q.onerror=()=>no(q.error)});
try{if(v)w.localStorage.setItem('k',v);else w.localStorage.setItem('p','1');o.ls=w.localStorage.getItem('k')}catch(e){o.lsErr=String(e)}
try{const q=w.indexedDB.open('site',1);q.onupgradeneeded=()=>q.result.createObjectStore('s');const d=await rq(q);if(v){const t=d.transaction('s','readwrite');t.objectStore('s').put(new Blob([v.repeat(100000)]),'b');await new Promise((ok,no)=>{t.oncomplete=ok;t.onabort=()=>no(t.error||'aborted');t.onerror=(e)=>no(e.target.error||t.error||'error without a reason')})}
const b=await rq(d.transaction('s').objectStore('s').get('b'));d.close();if(b){const x=await b.text();const tk=x.slice(0,b.size/100000);o.idb=x===tk.repeat(100000)?tk:'BADBLOB'}else o.idb=null}catch(e){o.idbErr=String(e)}
try{const c=await w.caches.open('c');if(v)await c.put('/c',new w.Response(v));const r=await c.match('/c');o.cache=r?await r.text():null}catch(e){o.cacheErr=String(e)}
done(o)})();"""
BRIDGE = """const [msg,done]=arguments;const id=Math.random();
const f=e=>{if(e.data&&e.data.soakr===id){window.removeEventListener('message',f);done(e.data.r)}};window.addEventListener('message',f);
(async()=>{for(let i=0;i<100&&!document.documentElement.dataset.soak;i++)await new Promise(r=>setTimeout(r,100));
if(!document.documentElement.dataset.soak)return done({err:'add-on not running'});window.postMessage({soak:msg,id},'*')})();
setTimeout(()=>done({err:'add-on did not answer'}),15000);"""
CHROME = """const [op,a,done]=arguments;(async()=>{
const CI='ContextualIdentityService.sys.mjs';let M;try{M=ChromeUtils.importESModule('resource://gre/modules/'+CI)}
catch(e){M=ChromeUtils.importESModule('moz-src:///toolkit/components/contextualidentity/'+CI)}  /* moved after ESR 153 */
const C=M.ContextualIdentityService;
const B=PlacesUtils.bookmarks,P=Services.prefs;
if(op==='bm_add')await B.insert({parentGuid:B.unfiledGuid,guid:a.guid,title:a.v,url:'https://example.org/'+a.guid});
if(op==='bm_set')await B.update({guid:a.guid,title:a.v});
if(op==='bm_del')await B.remove(a.guid);
if(op==='pref')P.setStringPref(a.name,a.v);
if(op==='ct_add')C.create(a.v,'fingerprint','blue');
if(op==='ct_set'||op==='ct_del'){const x=C.getPublicIdentities().find(i=>i.name===a.old);if(x){if(op==='ct_del')C.remove(x.userContextId);else C.update(x.userContextId,a.v,x.icon,x.color)}}
const bm={};for(const g of a.guids||[]){const b=await B.fetch(g);if(b)bm[g]=b.title}
const prefs={};for(const n of a.prefs||[])prefs[n]=P.getStringPref(n,'');
done({bm,prefs,ct:C.getPublicIdentities().map(i=>i.name).filter(n=>n&&n.startsWith('ct-'))})})().catch(e=>done({err:String(e)}));"""
PREFS = ["browser.startup.homepage", "intl.accept_languages"]


class Finding(Exception):
    pass


def free_port():
    s = socket.socket(); s.bind(("127.0.0.1", 0)); p = s.getsockname()[1]; s.close(); return p


def mixed_pair(profile):
    """Whether an add-on database of a closed profile lists other blob files than are on disk."""
    for db in glob.glob(glob.escape(profile) + "/storage/default/moz-extension*/idb/*.sqlite"):
        d = tempfile.mkdtemp()
        try:
            for end in ("", "-wal"):
                if os.path.exists(db + end):
                    shutil.copy(db + end, d + "/db" + end)
            con = sqlite3.connect(d + "/db")
            listed = {str(r[0]) for r in con.execute("SELECT id FROM file")}
            con.close()
            files = db[:-len(".sqlite")] + ".files"
            have = {n for n in os.listdir(files) if n.isdigit()} if os.path.isdir(files) else set()
            if listed != have:
                return True
        except (OSError, sqlite3.Error):
            pass
        finally:
            shutil.rmtree(d, ignore_errors=True)
    return False


class Marionette:
    def __init__(self, port):
        self.s = socket.create_connection(("127.0.0.1", port), timeout=60)
        self.buf, self.n = b"", 0
        self.recv()
        self.cmd("WebDriver:NewSession", {})

    def recv(self):
        while b":" not in self.buf:
            self.fill()
        n, rest = self.buf.split(b":", 1)
        self.buf = rest
        while len(self.buf) < int(n):
            self.fill()
        msg, self.buf = self.buf[:int(n)], self.buf[int(n):]
        return json.loads(msg)

    def fill(self):
        d = self.s.recv(65536)
        if not d:
            raise OSError("browser closed the connection")
        self.buf += d

    def cmd(self, name, params):
        self.n += 1
        b = json.dumps([0, self.n, name, params]).encode()
        self.s.sendall(b"%d:%s" % (len(b), b))
        _, _, err, res = self.recv()
        if err:
            raise RuntimeError("%s: %s" % (name, err.get("message")))
        return res

    def js(self, context, script, *args):
        self.cmd("Marionette:SetContext", {"value": context})
        return self.cmd("WebDriver:ExecuteAsyncScript", {"script": script, "args": list(args)})["value"]


class Proxy(threading.Thread):
    """TCP pass-through between the agents and the Worker, so the network can fail."""
    def __init__(self, port, to):
        super().__init__(daemon=True)
        self.to, self.down, self.conns = to, False, set()
        self.l = socket.socket(); self.l.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        self.l.bind(("127.0.0.1", port)); self.l.listen(64); self.start()

    def run(self):
        while True:
            try:
                c, _ = self.l.accept()
            except OSError:
                return
            if self.down:
                c.close(); continue
            u = socket.create_connection(("127.0.0.1", self.to))
            self.conns |= {c, u}
            for a, b in ((c, u), (u, c)):
                threading.Thread(target=self.pump, args=(a, b), daemon=True).start()

    def pump(self, a, b):
        try:
            while True:
                d = a.recv(65536)
                if not d or self.down:
                    break
                b.sendall(d)
        except OSError:
            pass
        for s in (a, b):
            try:
                s.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass

    def cut(self, down):
        self.down = down
        if down:
            for s in list(self.conns):
                try:
                    s.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
            self.conns.clear()

    def close(self):
        try:
            self.l.shutdown(socket.SHUT_RDWR)  # close() alone leaves the port taken while accept() waits
        except OSError:
            pass
        self.l.close(); self.cut(True)


class Computer:
    def __init__(self, w, name, i):
        self.w, self.name = w, name
        self.home = os.path.join(w.dir, "machine-" + name)
        self.profile = os.path.join(self.home, ".mozilla/firefox/p%s.default" % name.lower())
        self.uuid = "%s-1111-4111-8111-%s" % (str(i) * 8, str(i) * 12)
        self.bin, self.version = NEW, "current"
        self.firefox = FIREFOX[(i + w.lane) % len(FIREFOX)]
        self.ff = self.m = self.daemon = None
        self.opfs_dead = False
        self.local = {}      # never synced: what must still be there
        self.clean = False   # synced with the browser closed and not touched since
        self.unsynced = set()  # (unit, token) written here and not yet confirmed by a sync with the browser closed
        os.makedirs(self.profile + "/extensions")
        shutil.copy(w.xpi, self.profile + "/extensions/%s.xpi" % ADDON)
        with open(os.path.join(self.home, ".mozilla/firefox/profiles.ini"), "w") as f:
            f.write("[Profile0]\nName=default\nIsRelative=1\nPath=p%s.default\nDefault=1\n\n[General]\nStartWithLastProfile=1\n" % name.lower())
        p = {"browser.shell.checkDefaultBrowser": False, "datareporting.policy.dataSubmissionEnabled": False,
             "xpinstall.signatures.required": False, "extensions.autoDisableScopes": 0, "extensions.startupScanScopes": 15,
             "extensions.webextensions.uuids": json.dumps({ADDON: self.uuid}), "marionette.port": 0,
             "remote.prefs.recommended": False, "browser.startup.page": 0, "dom.ipc.processCount": 2}
        with open(self.profile + "/prefs.js", "w") as f:
            f.write("".join('user_pref("%s", %s);\n' % (k, json.dumps(v)) for k, v in p.items()))

    def env(self):
        e = {k: v for k, v in os.environ.items() if k not in ("DISPLAY", "WAYLAND_DISPLAY", "DBUS_SESSION_BUS_ADDRESS") and not k.startswith("XDG_")}
        e.update(HOME=self.home, FOXSYNC_HOME=self.home, FOXSYNC_NO_BROWSER="1", BROWSER="true", FOXSYNC_TEST="1",
                 FOXSYNC_TEST_KEY_POLL_MS="300", FOXSYNC_TEST_RETRY_MS="1000", FOXSYNC_TEST_REQUEST_MS="500")
        return e

    def agent(self, *args, timeout=120):
        r = subprocess.run([self.bin, *args], env=self.env(), capture_output=True, text=True, timeout=timeout, cwd=self.home)
        out = r.stdout + r.stderr
        self.w.trace("$ %s[%s] foxsync %s -> %d\n%s" % (self.name, self.version, " ".join(args), r.returncode, out))
        if "panic:" in out or "fatal error:" in out:
            raise Finding("agent crashed (%s %s): %s" % (self.version, args[0], out[out.find("panic"):][:200]))
        if self.version != "current":
            self.w.look_for_old_mix()
        return r.returncode, out

    # ---- browser ----
    def reset_port(self):
        """Marionette writes the port it got into prefs.js, which then syncs to a computer where that port is taken."""
        p = self.profile + "/prefs.js"
        t = open(p).read()
        n = re.sub(r'(user_pref\("marionette\.port", )\d+\)', r"\g<1>0)", t)
        if n != t:
            open(p, "w").write(n)

    def start(self):
        if self.ff:
            return
        self.clean = False
        portfile = self.profile + "/MarionetteActivePort"
        if os.path.exists(portfile):
            os.remove(portfile)
        self.reset_port()
        # the port as an environment setting too: a daemon may write another computer's prefs.js, with a port that is
        # taken, between the line above and Firefox reading it, and then Firefox quits at once (code 0)
        env = dict(self.env(), MOZ_HEADLESS="1", MOZ_REMOTE_ALLOW_SYSTEM_ACCESS="1", MOZ_MARIONETTE_PREF_STATE_ACROSS_RESTARTS='{"marionette.port":0}',
                   MOZ_DISABLE_AUTO_SAFE_MODE="1", HOME=self.w.dir + "/ffhome-" + self.name)
        os.makedirs(env["HOME"], exist_ok=True)
        self.ff = subprocess.Popen([self.firefox, "--headless", "--no-remote", "--marionette", "--remote-allow-system-access",
                                    "--profile", self.profile, "about:blank"], env=env, stdout=open(self.home + "/firefox.log", "a"),
                                   stderr=subprocess.STDOUT, start_new_session=True)
        for _ in range(600):
            if os.path.exists(portfile) and open(portfile).read().strip():
                break
            if self.ff.poll() is not None and not self.alive():  # (Firefox may replace itself with a new process)
                raise Finding("Firefox exits at start (code %s) on %s (%s), %s" % (self.ff.returncode, self.name, open(self.home + "/firefox.log").read()[-150:].replace("\n", " "), self.w.last_apply(self)))
            time.sleep(0.1)
        else:
            raise Finding("Firefox does not come up on %s" % self.name)
        self.m = Marionette(int(open(portfile).read()))
        self.m.cmd("WebDriver:SetTimeouts", {"script": 30000})
        self.m.cmd("WebDriver:Navigate", {"url": self.w.url})

    def alive(self):
        try:
            os.killpg(self.ff.pid, 0)
            return True
        except ProcessLookupError:
            return False

    def stop(self):
        if not self.ff:
            return
        try:  # quit the way a user does; SIGTERM right after a save loses website localStorage in a plain Firefox
            self.m.cmd("Marionette:SetContext", {"value": "chrome"})
            self.m.cmd("Marionette:Quit", {"flags": ["eAttemptQuit"]})
        except (OSError, RuntimeError, AttributeError):
            pass
        for _ in range(300):
            self.ff.poll()
            if not self.alive():
                break
            time.sleep(0.1)
        else:
            os.killpg(self.ff.pid, signal.SIGKILL); self.ff.wait()
        if self.m:
            self.m.s.close()
        self.ff = self.m = None
        self.reset_port()

    def addon(self, op, v=None):
        r = self.m.js("content", BRIDGE, {"op": op, "v": v})
        if "err" in r:
            self.broken("add-on %s: %s" % (op, r["err"]))
        return r.get("ok")

    def site(self, v=None):
        r = self.m.js("content", SITE, v)
        errs = [r[k] for k in ("lsErr", "idbErr", "cacheErr") if k in r]
        if errs:
            self.broken("website cannot use storage: " + errs[0])
        return r

    def broken(self, what):
        raise Finding("STORAGE %s on %s (agent %s), %s" % (what[:160], self.name, self.version, self.w.last_apply(self)))

    def chrome(self, op="read", **a):
        r = self.m.js("chrome", CHROME, op, dict(a, guids=self.w.guids, prefs=PREFS))
        self.m.cmd("Marionette:SetContext", {"value": "content"})
        if "err" in r:
            raise Finding("browser cannot do %s on %s: %s" % (op, self.name, r["err"][:160]))
        return r

    def stop_daemon(self, hard=False):
        if self.daemon:
            self.daemon.send_signal(signal.SIGKILL if hard else signal.SIGTERM)
            try:
                self.daemon.wait(20)
            except subprocess.TimeoutExpired:
                self.daemon.kill(); self.daemon.wait()
                raise Finding("daemon does not stop on SIGTERM (%s)" % self.version)
            self.daemon = None


class World:
    def __init__(self, seed, lane, args):
        self.seed, self.lane, self.args = seed, lane, args
        self.dir = os.path.join(ROOT, "w%d-%d" % (lane, seed))
        self.rng = random.Random(seed)
        self.n = 0
        self.anc, self.content = {}, {}   # token -> ancestors; database token -> keys
        self.synced, self.waived = {}, set()  # unit -> tokens that reached the server; tokens a conflict accounts for
        self.concurrent = set()
        self.written = {}                 # unit -> tokens
        self.guids, self.ct = [], []
        self.applies = {}
        self.actions = 0
        self.checks = 0
        self.soft, self.applied_by, self.seen_cids = [], {}, set()

    def log(self, s):
        with open(self.dir + "/actions.log", "a") as f:
            f.write(s + "\n")

    def trace(self, s):
        with open(self.dir + "/agent.log", "a") as f:
            f.write(s + "\n")

    def last_apply(self, c):
        return "after " + self.applies.get(c.name, "no sync")

    # ---- setup ----
    def worker(self, what):
        env = dict(os.environ, FOXSYNC_E2E_DIR=self.dir, FOXSYNC_E2E_PORT=str(BASE + self.lane),
                   FOXSYNC_E2E_WRANGLER_STATE=self.dir + "/wstate", FOXSYNC_E2E_TEMPLATE=ROOT + "/template")
        r = subprocess.run(["bash", H + "/e2e-worker.sh", what], env=env, capture_output=True, text=True, timeout=180)
        if what == "start" and r.returncode:
            raise RuntimeError("worker: " + r.stdout + r.stderr)

    def api(self, method, path, body=None):
        url = "http://127.0.0.1:%d" % (BASE + self.lane)
        q = urllib.request.Request(url + path, data=None if body is None else json.dumps(body).encode(), method=method,
                                   headers={"X-Dev-Email": ADMIN, "Content-Type": "application/json", "Origin": url})
        try:
            return json.load(urllib.request.urlopen(q, timeout=60))
        except urllib.error.HTTPError as e:
            return {"status": e.code}

    def enroll(self, c, key):
        args = [c.bin, "enroll", "--server", "http://127.0.0.1:%d" % (BASE + 200 + self.lane), "--name", "machine-" + c.name, "--poll-interval", "1s"]
        env = c.env()
        if key:
            env["FOXSYNC_RECOVERY_KEY"] = key
        out = c.home + "/enroll.log"
        p = subprocess.Popen(args, env=env, stdout=open(out, "w"), stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL)
        for _ in range(200):
            m = re.search(r"code:  ([A-Z0-9-]+)", open(out).read())
            if m:
                break
            time.sleep(0.2)
        else:
            p.kill(); raise RuntimeError("no enrollment code: " + open(out).read())
        self.api("POST", "/app/api/signup", {})
        self.api("POST", "/app/api/admin/signups/%s/approve" % ADMIN, {"name": ADMIN})
        self.api("POST", "/app/api/enrollments/approve", {"user_code": m.group(1)})
        if p.wait(90):
            raise RuntimeError("enroll: " + open(out).read())
        m = re.search(r"fsrk1[a-z0-9-]*", open(out).read())
        return m.group(0) if m else key

    def setup(self):
        shutil.rmtree(self.dir, ignore_errors=True)
        os.makedirs(self.dir)
        self.xpi = self.dir + "/addon.xpi"
        with zipfile.ZipFile(self.xpi, "w") as z:
            z.writestr("manifest.json", json.dumps({"manifest_version": 2, "name": "soak", "version": "1",
                "browser_specific_settings": {"gecko": {"id": ADDON}},
                "permissions": ["storage", "unlimitedStorage", "declarativeNetRequest", "http://127.0.0.1/*"],
                "background": {"scripts": ["b.js"]}, "content_scripts": [{"matches": ["http://127.0.0.1/*"], "js": ["c.js"]}]}))
            z.writestr("b.js", BG); z.writestr("c.js", CS)
        self.url = "http://127.0.0.1:%d/" % (BASE + 300)
        self.worker("start")
        self.proxy = Proxy(BASE + 200 + self.lane, BASE + self.lane)
        self.computers = [Computer(self, n, i + 1) for i, n in enumerate("ABC")]
        # some worlds start on a released version and update one computer at a time
        old = None
        if self.args.versions:
            old = self.rng.choice(self.args.versions)
        elif not self.args.current and self.rng.random() < 0.3:
            old = self.rng.choice(OLDVERSIONS)
        self.rollout = bool(old) and not self.args.no_upgrade
        self.old_mix = False
        for c in self.computers:
            if old:
                c.bin, c.version = old_agent(old), old
        self.log("world seed=%d start-version=%s upgrade=%s" % (self.seed, old or "current", self.rollout))
        for c in self.computers:
            c.start()
            self.local_write(c)
            if not self.rollout:
                t = self.token()
                c.addon("dnr", t)  # B's and C's are replaced by the synced profile's when they join
                if c.name == "A":
                    self.write(c, ("db", "dnr"), None, t)
            if c.name == "A":
                for op in ("local", "idb", "ls"):
                    t = self.token()
                    c.addon(op, {"rev": t, "keys": {"k0": t}})
                    self.write(c, ("db", op), None, t, {"k0": t})
            c.stop()
        key = None
        lid = None
        for c in self.computers:
            key = self.enroll(c, key if c.name != "A" else None) or key
            prof = "p%s.default" % c.name.lower()
            if lid is None:
                rc, out = c.agent("link", prof, "--new", "Main profile")
                lid = json.load(open(c.home + "/.config/foxsync/config.json"))["mappings"][0]["logical_id"]
            else:
                rc, out = c.agent("link", prof, "--to", lid)
            if rc:
                raise Finding("link failed (%s): %s" % (c.version, out.strip()[-200:]))
            self.sync(c)
        self.lid = lid

    def token(self):
        self.n += 1
        return "t%dx%d" % (self.seed % 10000, self.n)

    # ---- truth ----
    def write(self, c, unit, cur, tok, keys=None):
        self.anc[tok] = self.anc.get(cur, frozenset()) | {tok}
        if keys is not None:
            self.content[tok] = keys
        for other in self.written.setdefault(unit, []):
            if other not in self.anc[tok]:
                self.concurrent.add(unit)
        self.written[unit].append(tok)
        c.unsynced.add((unit, tok))

    def dbval(self, c, op):
        v = c.addon(op)
        if op == "dnr":
            return v
        if v is None:
            return None
        rev = v["rev"]
        if v.get("blobok") is False:
            raise Finding("add-on IndexedDB blob does not match its database on %s, %s" % (c.name, self.last_apply(c)))
        if rev in self.content and v["keys"] != self.content[rev]:
            raise Finding("add-on %s database content is mixed on %s: %s holds %s, saved %s" % (op, c.name, rev, v["keys"], self.content[rev]))
        return rev

    def observe(self, c):
        try:
            return self.observe_once(c)
        except Finding as e:
            if not (self.rollout and str(e).startswith("STORAGE") and self.applied_by.get(c.name, "current") != "current"):
                raise
            self.log("  known old-version damage on %s; updating it, the new version must repair it" % c.name)
            c.stop_daemon(); c.stop()
            self.proxy.cut(False)
            self.look_for_old_mix()
            c.bin, c.version = NEW, "current"
            c.clean = False  # an update may commit once: files brought to the new version's form
            self.sync(c)
            c.start()
            try:
                return self.observe_once(c)
            except Finding as again:
                if "add-on opfs" not in str(again):
                    raise
                self.note("updating after old-version damage does not repair the add-on's OPFS: " + str(again))
                c.opfs_dead = True
                return self.observe_once(c)

    def observe_once(self, c):
        """Ask the running browser for everything; checks that everything can save and read and that local data is intact."""
        self.checks += 1
        c.m.cmd("WebDriver:Navigate", {"url": self.url})
        s = c.site()
        for k in ("ls", "idb", "cache"):
            if s.get(k) != c.local.get(k):
                raise Finding("website %s data changed on %s: saved %s, reads %s, %s" % (k, c.name, c.local.get(k), s.get(k), self.last_apply(c)))
        if not c.opfs_dead:
            if c.local.get("opfs"):
                c.addon("opfs", c.local["opfs"])  # OPFS never syncs, so this is a harmless "can the add-on still save" probe
            got = c.addon("opfs")
            if got != c.local.get("opfs"):
                raise Finding("add-on opfs changed on %s: saved %s, reads %s, %s" % (c.name, c.local.get("opfs"), got, self.last_apply(c)))
        st = {("db", op): self.dbval(c, op) for op in ("local", "idb", "ls") + (() if self.rollout else ("dnr",))}
        r = c.chrome()
        for g in self.guids:
            st[("bm", g)] = r["bm"].get(g)
        for n in PREFS:
            st[("pref", n)] = r["prefs"].get(n) or None
        st[("ct", "names")] = tuple(sorted(r["ct"]))
        return st

    def local_write(self, c):
        t = self.token()
        c.site(t)
        if not c.opfs_dead:
            c.addon("opfs", t); c.local["opfs"] = t
        for k in ("ls", "idb", "cache"):
            c.local[k] = t

    # ---- foxsync ----
    def note_conflicts(self, c):
        rc, out = c.agent("conflicts")
        found = re.findall(r"^  ([0-9a-f]{16})\s+(\S+)\s+(\S+)\s+(.*)$", out, re.M)
        found = [f for f in found if "marionette" not in f[3].lower()]  # the harness's own pref and port file
        for cid, layer, kind, key in found:
            units = [u for u in self.written if self.names(kind, key, u)]
            for u in units:
                self.waived |= set(self.written[u])
            if not any(u in self.concurrent for u in units) and cid not in self.seen_cids:
                self.note("conflict without two concurrent changes: %s %s %s (on %s, %s)" % (layer, kind, key.strip(), c.name, c.version))
            self.seen_cids.add(cid)
        return found

    def look_for_old_mix(self):
        """A database and its blob files from different computers, made while an old version still ran, stays: by
        decision nothing repairs it, and a failure to save that follows from it is a known one."""
        if not self.old_mix and any(not c.ff and mixed_pair(c.profile) for c in self.computers):
            self.old_mix = True
            self.log("  an add-on database and its files are mixed while an old version is still in use")

    def note(self, what):
        self.log("NOTE " + what)
        self.soft.append(what)

    def names(self, kind, key, u):
        t, k = u
        if t == "db":
            if "moz-extension" not in key and ADDON not in key:
                return False
            local = "4294967295" in key
            return {"dnr": "extension-dnr/" in key, "ls": "|ls/" in key, "local": local and "|idb/" in key, "idb": not local and "|idb/" in key}[k]
        if t == "bm":
            return k in key or "bookmark" in kind
        if t == "pref":
            return k in key
        return "containers.json" in key

    def bases(self, c):
        try:
            b = json.load(open(c.home + "/.local/share/foxsync/bases.json"))
        except (OSError, ValueError):
            return {}
        return {k.rsplit("/", 1)[1]: v for k, v in b.items() if re.fullmatch(r"[^|]+/(common|firefox)", k)}

    def changed(self, c, before):
        """What differs between the snapshots a computer was on before and after a sync."""
        names = set()
        for layer, new in self.bases(c).items():
            old = before.get(layer)
            if old and old != new:
                x, y = ({l for l in c.agent("inspect", self.lid, "--snapshot", s)[1].splitlines() if l.startswith("  ")} for s in (old, new))
                names |= {l.split()[1] for l in x ^ y}
        return ", ".join(sorted(re.sub(r"[0-9a-f]{8}-[0-9a-f-]{27}", "..", n) for n in names)[:6]) or "same content"

    def sync(self, c, quiet=False):
        closed = not c.ff
        before = self.bases(c)
        rc, out = c.agent("sync")
        ups = sum(int(x) for x in re.findall(r"(\d+) uploaded", out))
        if c.clean and closed and not c.daemon and c.version == "current" and ups:
            old = sorted({x.version for x in self.computers} - {"current"})
            self.note("commit without a cause on %s: %s (%s)%s" % (c.name, " ".join(re.findall(r"uploaded: (.*)", out)), self.changed(c, before),
                                                                   " beside " + ", ".join(old) if old else ""))
        c.clean = rc == 0 and closed and not c.daemon and not self.proxy.down
        if closed:
            self.applied_by[c.name] = c.version
        self.applies[c.name] = "a sync by %s with the browser %s" % (c.version, "closed" if closed else "open")
        if rc and not self.proxy.down:
            line = next((l for l in out.splitlines() if re.search(r"error|fail|cannot|denied|refus", l, re.I)), out.strip()[-200:])
            if "another foxsync" not in line and "in use" not in line:
                raise Finding("sync fails (%s): %s" % (c.version, re.sub(r"01[0-9A-Z]{24}|/\S+", "..", line.strip())[:200]))
        if rc == 0 and closed and not c.daemon:
            for unit, tok in c.unsynced:
                self.synced.setdefault(unit, set()).add(tok)
            c.unsynced.clear()
        self.note_conflicts(c)
        return rc, out

    def settle(self):
        for c in self.computers:
            c.stop_daemon(); c.stop()
        self.proxy.cut(False)
        for _ in range(2):
            for c in self.computers:
                self.sync(c)
        quiet = []
        for c in self.computers:
            rc, out = self.sync(c)
            ups = [int(x) for x in re.findall(r"(\d+) uploaded", out)]
            if any(ups):
                quiet.append("%s (%s): %s" % (c.name, c.version, " ".join(l.strip() for l in out.splitlines() if "uploaded" in l)[:150]))
        states = {}
        for c in self.computers:
            if c.version == "current":
                rc, out = c.agent("doctor", "--json")
                try:
                    results = json.loads(out[out.index("{"):out.rindex("}") + 1])["results"]
                    bad = [x for x in results if x["status"] == "FAIL" and not x["id"].startswith("install.")]  # no service is installed here
                    for x in results:
                        if x["id"] == "profiles.unknown_files":  # a new browser file: name it in policy/default.json
                            self.note("unknown browser file: " + x["message"].split(": ", 1)[1])
                except ValueError:
                    raise Finding("doctor gives no report: " + out[:200])
            else:
                bad = []
            if bad and bad[0]["id"].startswith("server."):  # once more: the proxy was just brought back
                rc, out = c.agent("doctor", "--json")
                bad = [x for x in json.loads(out[out.index("{"):out.rindex("}") + 1])["results"] if x["status"] == "FAIL" and not x["id"].startswith("install.")
                       and not (POLICY_UNSIGNED and x["id"] == "server.policy_signature")]
            c.start()
            try:
                states[c.name] = self.observe(c)
            except Finding as e:
                if c.version == "current" and not bad:
                    raise Finding("%s; doctor reports no failure" % e)
                raise
            if bad:
                raise Finding("doctor FAIL on a computer the browser says is fine: %s %s" % (bad[0]["id"], bad[0]["message"][:150]))
            c.stop()
        for u in sorted(states["A"]):
            vals = {n: s.get(u) for n, s in states.items()}
            conflicted = any(t in self.waived for t in self.written.get(u, []))
            if len(set(vals.values())) > 1 and not conflicted and u in self.synced:
                raise Finding("computers disagree after settling: %s %s = %s (versions %s)" % (u[0], u[1], vals, self.versions()))
            if u[0] == "ct":
                continue
            for tok in self.synced.get(u, set()) - self.waived:
                # lost when no computer has it or anything written on top of it
                if not any(v is not None and tok in self.anc.get(v, ()) for v in vals.values()) and not tok.startswith("del"):
                    if all(v is None for v in vals.values()) and any(t.startswith("del") and tok in self.anc[t] for t in self.written[u]):
                        continue
                    raise Finding("LOST %s %s: %s was synced, no conflict names it, now %s (versions %s)" % (u[0], u[1], tok, vals, self.versions()))
        if quiet and not any(c.version != "current" for c in self.computers):
            self.note("quiet sync uploads: " + quiet[0])
        # container names: a created one stays until it is renamed or deleted
        names = states["A"][("ct", "names")]
        if ("ct", "names") in self.synced and ("ct", "names") not in self.concurrent:
            gone = [n for n in self.ct if n not in names]
            if gone:
                raise Finding("containers lost without a concurrent change: %s (have %s)" % (gone, list(names)))
        self.ct = list(names)

    def versions(self):
        return "/".join(c.version.replace("v0.11.0-", "") for c in self.computers)

    # ---- random actions ----
    def step(self):
        r = self.rng
        c = r.choice(self.computers)
        a = r.choices(["open", "close", "db", "bm", "pref", "ct", "local", "sync", "daemon", "net", "kill", "restore", "current", "resolve", "settle", "upgrade"],
                      [10, 10, 22, 10, 6, 5, 6, 24, 3, 3, 4, 2, 1.5, 3, 4, 4 if self.rollout else 0])[0]
        sub, pick = r.randrange(1000), r.random()
        self.actions += 1
        self.log("%d %s %s %d %.3f" % (self.actions, c.name, a, sub, pick))
        if a == "open" or (a in ("db", "bm", "pref", "ct", "local") and not c.ff):
            c.start()
            self.observe(c)
        if a == "close":
            c.stop()
        elif a == "local":
            self.local_write(c)
        elif a == "db":
            op = ("local", "idb", "ls", "dnr")[sub % (3 if self.rollout else 4)]
            cur = self.dbval(c, op)
            keys = dict(self.content.get(cur, {}))
            k = "k%d" % (sub // 3 % 4)
            tok = self.token()
            if pick < 0.2 and k in keys:
                del keys[k]
            else:
                keys[k] = tok
            if op == "dnr":
                keys = None
                c.addon(op, tok)
            else:
                c.addon(op, {"rev": tok, "keys": keys})
            self.write(c, ("db", op), cur, tok, keys)
            if self.dbval(c, op) != tok:
                c.broken("add-on %s did not keep what it saved" % op)
        elif a == "bm":
            have = c.chrome()["bm"]
            if have and pick < 0.5:
                g = sorted(have)[sub % len(have)]
                if pick < 0.15:
                    tok = "del" + self.token()
                    c.chrome("bm_del", guid=g)
                    self.write(c, ("bm", g), have[g], tok)
                else:
                    tok = self.token()
                    c.chrome("bm_set", guid=g, v=tok)
                    self.write(c, ("bm", g), have[g], tok)
            else:
                tok = self.token()
                g = ("bm" + tok + "____________")[:12]
                self.guids.append(g)
                c.chrome("bm_add", guid=g, v=tok)
                self.write(c, ("bm", g), None, tok)
        elif a == "pref":
            n = PREFS[sub % len(PREFS)]
            cur = c.chrome()["prefs"].get(n)
            tok = self.token()
            c.chrome("pref", name=n, v=tok)
            self.write(c, ("pref", n), cur, tok)
        elif a == "ct":
            names = sorted(c.chrome()["ct"])
            tok = "ct-" + self.token()
            old = names[sub % len(names)] if names else None
            op = "ct_add" if not old or pick > 0.5 else ("ct_set" if pick > 0.2 else "ct_del")
            c.chrome(op, v=tok, old=old)
            if op != "ct_add" and old in self.ct:
                self.ct.remove(old)
            if op != "ct_del":
                self.ct.append(tok)
            prev = next((t for t in self.written.get(("ct", "names"), [])[::-1] if (("ct", "names"), t) in c.unsynced), None)
            self.write(c, ("ct", "names"), prev, tok)
        elif a == "sync":
            if pick < 0.6:
                c.stop()
            self.sync(c)
            if not c.ff and pick < 0.45:
                c.start(); self.observe(c)
        elif a == "daemon":
            if c.daemon:
                c.stop_daemon(hard=pick < 0.3)
            else:
                c.clean = False
                c.daemon = subprocess.Popen([c.bin, "daemon", "--tick", "1s", "--push-every", "3s", "--poll-every", "2s"], env=c.env(),
                                            stdout=open(c.home + "/daemon.log", "a"), stderr=subprocess.STDOUT)
                time.sleep(2 + pick * 4)
        elif a == "net":
            self.proxy.cut(not self.proxy.down)
        elif a == "kill":
            if pick < 0.5:
                c.stop()
            c.clean = False
            p = subprocess.Popen([c.bin, "sync"], env=c.env(), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            time.sleep(0.02 + sub / 1000 * 0.8)
            p.kill(); p.wait()
            self.applies[c.name] = "a killed sync by " + c.version
        elif a == "restore":
            c.stop(); c.stop_daemon()
            if not self.proxy.down:
                c.agent("restore")
                c.clean = False
                self.applies[c.name] = "a restore by " + c.version
                c.unsynced.clear()
        elif a == "current":
            if not self.proxy.down and c.version == "current":
                rc, out = c.agent("history", "p%s.default" % c.name.lower())
                ids = [m.group(0) for l in out.splitlines() if "common" in l for m in [re.search(r"01[0-9A-Z]{24}", l)] if m]
                if ids:
                    c.clean = False
                    rc, out = c.agent("make-current", self.lid, "--layer", "common", "--snapshot", ids[sub % len(ids)], "--yes")
                    if rc == 0:  # an older version was asked for: nothing written so far is owed any more
                        for u in self.written:
                            self.waived |= set(self.written[u])
                        self.concurrent |= set(self.written)
                        self.ct = []
        elif a == "resolve":
            if not self.proxy.down and self.note_conflicts(c):
                c.clean = False
                rc, out = c.agent("conflicts", "resolve", self.lid, "--keep", "other" if pick < 0.5 else "current", "--all", "--yes")
                # a value that changed after it was shown is left alone and said so: that is right, not a failure
                stale = re.search(r"\d+ conflict\(s\) changed meanwhile", out) and "not resolved:" not in out
                if rc and "nothing" not in out and not stale:
                    raise Finding("conflicts resolve fails (%s): %s" % (c.version, out.strip()[-200:]))
                self.concurrent |= set(self.written)
        elif a == "settle":
            self.settle()
        elif a == "upgrade":
            old = [x for x in self.computers if x.version != "current"]
            if old:
                x = r.choice(old)
                x.stop_daemon()
                x.clean = False
                self.look_for_old_mix()
                x.bin, x.version = NEW, "current"
                x.clean = False  # an update may commit once: files brought to the new version's form
                self.log("  upgraded " + x.name)

    def close(self):
        for c in getattr(self, "computers", []):
            try:
                c.stop_daemon(hard=True)
                c.stop()
            except Exception:
                pass
        if hasattr(self, "proxy"):
            self.proxy.close()
        self.worker("stop")


build_lock = threading.Lock()


def old_agent(rev):
    d = os.path.join(ROOT, "old", rev)
    out = d + "/foxsync"
    with build_lock:
        if not os.path.exists(out):
            os.makedirs(d + "/src", exist_ok=True)
            a = subprocess.Popen(["git", "-C", REPO, "archive", rev, "agent"], stdout=subprocess.PIPE)
            subprocess.run(["tar", "-x", "-C", d + "/src"], stdin=a.stdout, check=True)
            # The release order of DESIGN section 72: the server serves the new signed policy before a new agent commits, so
            # an older agent runs with it. The local Worker's copy is unsigned, so it is built in here.
            shutil.copy(REPO + "/agent/internal/policy/default.json", d + "/src/agent/internal/policy/default.json")
            go = shutil.which("go") or os.path.expanduser("~/.local/go/bin/go")
            subprocess.run([go, "build", "-o", out, "./cmd/foxsync"], cwd=d + "/src/agent", env=dict(os.environ, CGO_ENABLED="0"), check=True)
    return out


class Web(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def do_GET(self):
        self.send_response(200); self.send_header("content-type", "text/html"); self.end_headers(); self.wfile.write(PAGE)


def policy_unsigned():
    """The policy of this tree was changed after it was last signed; the release signs it (release.sh)."""
    when = [subprocess.run(["git", "log", "-1", "--format=%ct", "--", f], cwd=os.path.join(REPO, "policy"), capture_output=True, text=True).stdout.strip()
            for f in ("default.json", "default.json.sig")]
    if os.path.getsize(os.path.join(REPO, "policy", "default.json.sig")) == 0:
        return True
    return all(when) and int(when[0]) > int(when[1])


POLICY_UNSIGNED = policy_unsigned()
SEEN = {}
results_soft = []


def signature(reason):
    return re.sub(r"t\d+x\d+|bm\w{10}|\d+", "N", reason)[:70]


def lane(k, args, deadline, results):
    i = 0
    while time.time() < deadline and not STOP.is_set():
        seed = args.seed if args.seed is not None else args.base + 1000 * k + i
        i += 1
        w = World(seed, k, args)
        t0 = time.time()
        reason = None
        try:
            w.setup()
            while time.time() < deadline and not STOP.is_set() and w.actions < args.steps:
                w.step()
            if not STOP.is_set():
                w.settle()
        except Finding as e:
            reason = str(e)
            if getattr(w, "old_mix", False) and ("add-on idb" in reason or "IndexedDB" in reason):
                w.note("add-on database and files mixed by b.5/b.6 before the update, not repaired: " + reason)
                reason = None
        except Exception as e:
            reason = "HARNESS %s: %s" % (type(e).__name__, str(e)[:200])
            w.log(traceback.format_exc())
        finally:
            w.close()
        results.append((seed, reason, w.actions, w.checks, time.time() - t0))
        for n in w.soft:
            sig = signature(n)
            results_soft.append((seed, n))
            if sig not in SEEN:
                SEEN[sig] = 1
                print("NOTE seed=%d %.0fs: %s" % (seed, time.time() - t0, n), flush=True)
                dst = os.path.join(args.out, "note-%d" % seed)
                if os.path.isdir(w.dir):
                    shutil.copytree(w.dir, dst, symlinks=True, dirs_exist_ok=True, ignore=shutil.ignore_patterns("lock", ".parentlock", "cache2", "startupCache", "ffhome-*", "*.sock", "wstate"))
        if reason and not STOP.is_set():
            w.log("FAIL " + reason)
            sig = signature(reason)
            SEEN[sig] = SEEN.get(sig, 0) + 1
            dst = os.path.join(args.out, "seed-%d" % seed)
            shutil.rmtree(dst, ignore_errors=True)
            heavy = ["lock", ".parentlock", "cache2", "startupCache", "ffhome-*", "*.sock"]
            if SEEN[sig] > 2:  # logs only: the seed replays it
                heavy += ["machine-*", "wstate"]
            shutil.copytree(w.dir, dst, symlinks=True, ignore=shutil.ignore_patterns(*heavy))
            open(dst + "/reason.txt", "w").write(reason + "\n")
            print("FAIL seed=%d after %d actions, %.0fs: %s" % (seed, w.actions, time.time() - t0, reason), flush=True)
        shutil.rmtree(w.dir, ignore_errors=True)
        if args.seed is not None:
            return


# Problems that are known and not fixed yet: always listed, but only a note that is NOT here makes the run red. Remove a
# line together with the fix, so that the problem cannot come back unnoticed.
KNOWN = [
    r"^add-on database and files mixed by b\.5/b\.6 before the update",
    r"without two concurrent changes: common extension-file \S+\|idb/\S+\.sqlite \(on \w, v0\.11\.0-b\.6\)",
    r"without two concurrent changes: firefox file permissions\.sqlite .*\(on \w, v0\.11\.0-b\.[67]\)",   # old versions stay as they are
    r"without two concurrent changes: firefox file places\.sqlite \(on \w, v0\.11\.0-b\.[67]\)",   # histories of two Firefox versions merge since b.8
    r"without two concurrent changes: common pref browser\.startup\.couldRestoreSession\.count \(on \w, v0\.11\.0-b\.6\)",
    r"without two concurrent changes: common pref browser\.uiCustomization\.state \(on \w, v0\.11\.0-b\.[67]\)",   # fixed in b.8
    r"without two concurrent changes: firefox file search\.json\.mozlz4 \(on \w, v0\.11\.0-b\.[67]\)",   # fixed in b.8
    r"without two concurrent changes: common extension-file \S+\|idb/\S+\.sqlite \(on \w, v0\.11\.0-b\.7\)",   # fixed in b.8
    # b.6/b.7 drop the labels of the containers when they merge; the next upload puts them back, once
    r"^commit without a cause on \w: common \(containers\.json\) beside .*v0\.11\.0-b\.[67]",
    r"without two concurrent changes: .*\(on \w, v0\.11\.0-b\.5\)",   # fixed in b.6; old versions stay as they are
]


def known(note):
    return any(re.search(k, note) for k in KNOWN)


def free_gb():
    with open("/proc/meminfo") as f:
        return next(int(l.split()[1]) for l in f if l.startswith("MemAvailable")) / 1048576


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--minutes", type=float, default=10)
    p.add_argument("--worlds", type=int, default=max(1, (os.cpu_count() or 3) // 3))
    p.add_argument("--seed", type=int, help="replay one world")
    p.add_argument("--versions", type=lambda s: s.split(","), help="every world starts on one of these tags")
    p.add_argument("--current", action="store_true", help="every world starts on the current version")
    p.add_argument("--no-upgrade", action="store_true", help="old versions are never updated")
    p.add_argument("--steps", type=int, default=150, help="actions per world before it is replaced")
    p.add_argument("--out", default=ROOT + "/failures")
    args = p.parse_args()
    if args.seed is not None:
        args.worlds = 1
    if free_gb() < 2 * args.worlds:  # three browsers and a Worker each; short of memory, every timeout is a false alarm
        sys.exit("soak: %d worlds need about %d GB of free memory, there are %.0f: use fewer worlds or clear /tmp if it is kept in memory" % (args.worlds, 2 * args.worlds, free_gb()))
    args.base = random.SystemRandom().randrange(1, 10**6) * 1000
    os.makedirs(args.out, exist_ok=True)
    tpl = ROOT + "/template"
    shutil.rmtree(tpl, ignore_errors=True)
    os.makedirs(tpl + "/v3/do/foxsync-ProfileDO")
    subprocess.run(["node_modules/.bin/wrangler", "d1", "migrations", "apply", "DB", "--local", "--persist-to", tpl], cwd=REPO + "/worker",
                   env=dict(os.environ, WRANGLER_SEND_METRICS="false", CI="1"), check=True, capture_output=True)
    for v in (args.versions or OLDVERSIONS):
        old_agent(v)
    http.server.ThreadingHTTPServer.allow_reuse_address = True
    web = http.server.ThreadingHTTPServer(("127.0.0.1", BASE + 300), Web)
    threading.Thread(target=web.serve_forever, daemon=True).start()
    for s in (signal.SIGINT, signal.SIGTERM):
        signal.signal(s, lambda *a: STOP.set())
    print("soak: %d worlds, %.1f min, base seed %d, failures in %s" % (args.worlds, args.minutes, args.base, args.out), flush=True)
    results, start = [], time.time()
    deadline = start + args.minutes * 60
    ts = [threading.Thread(target=lane, args=(k, args, deadline, results), daemon=True) for k in range(args.worlds)]
    for t in ts:
        t.start()
        time.sleep(0.3)
    while any(t.is_alive() for t in ts):
        time.sleep(1)
    fails = [r for r in results if r[1]]
    groups = {}
    for seed, reason, *_ in fails:
        groups.setdefault(signature(reason), []).append((seed, reason))
    print("== %d worlds, %d actions, %d browser checks, %d failed, %.0fs" % (len(results), sum(r[2] for r in results), sum(r[3] for r in results), len(fails), time.time() - start))
    for g in sorted(groups.values(), key=len, reverse=True):
        print("  %dx seed %s: %s" % (len(g), ",".join(str(s) for s, _ in g[:3]), g[0][1][:300]))
    notes = {}
    for seed, n in results_soft:
        notes.setdefault((known(n), signature(n)), []).append((seed, n))  # an unknown note is never hidden behind a known one
    for g in sorted(notes.values(), key=len, reverse=True):
        print("  %s %dx seed %s: %s" % ("known" if known(g[0][1]) else "NEW", len(g), ",".join(str(s) for s, _ in g[:3]), g[0][1][:250]))
    new = [n for _, n in results_soft if not known(n)]
    print("soak result: %d failed, %d new problem(s), %d known note(s)" % (len(fails), len(new), len(results_soft) - len(new)))
    sys.exit(1 if fails or new else 0)


if __name__ == "__main__":
    main()
