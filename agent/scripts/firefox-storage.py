#!/usr/bin/env python3
"""Can a REAL Firefox still save data with this profile? Used by e2e-addonstorage.sh (DESIGN section 63).

  firefox-storage.py addon <xpi> <port>                          write the test add-on
  firefox-storage.py run <firefox> <profile> <port> [new value]  start Firefox headless, print one JSON line:
     {"site": {"ls","idb","cache"}, "addon": {"had": <value found>, "set": "ok"|error, "idb": ...}}
  With "dnr:<value>" as the new value the add-on saves a blocking rule (none when <value> is empty) and "addon" is
  {"rules": <the rule saved now>}.
"""
import http.server, json, os, shutil, signal, subprocess, sys, tempfile, threading, zipfile

ID = "storage-test@example.org"
PAGE = b"""<script>(async()=>{const o={};
try{localStorage.setItem('a','1');o.ls='ok'}catch(e){o.ls=String(e)}
o.idb=await new Promise(r=>{try{const q=indexedDB.open('x',1);q.onsuccess=()=>r('ok');q.onerror=()=>r(String(q.error))}catch(e){r(String(e))}});
try{await caches.open('c');o.cache='ok'}catch(e){o.cache=String(e)}
fetch('/site',{method:'POST',body:JSON.stringify(o)})})()</script>"""
SCRIPT = """(async()=>{const o={},S='http://127.0.0.1:%d';const want=await (await fetch(S+'/want')).text();
if(want.startsWith('dnr:')){const D=browser.declarativeNetRequest,v=want.slice(4);try{if(v){await D.updateDynamicRules({removeRuleIds:(await D.getDynamicRules()).map(r=>r.id),addRules:[{id:1,condition:{urlFilter:v},action:{type:'block'}}]})}
const r=await D.getDynamicRules();o.rules=r.length?r[0].condition.urlFilter:null}catch(e){o.rules=String(e)}return fetch(S+'/addon',{method:'POST',body:JSON.stringify(o)})}
try{o.had=(await browser.storage.local.get()).k||null;if(want){await browser.storage.local.set({k:want})}else{await browser.storage.local.set({probe:1});await browser.storage.local.remove('probe')}o.set='ok'}catch(e){o.set=String(e)}
o.idb=await new Promise(r=>{try{const q=indexedDB.open('v',1);q.onsuccess=()=>r('ok');q.onerror=()=>r(String(q.error))}catch(e){r(String(e))}});
fetch(S+'/addon',{method:'POST',body:JSON.stringify(o)})})()"""

if sys.argv[1] == "addon":
    with zipfile.ZipFile(sys.argv[2], "w") as z:
        z.writestr("manifest.json", json.dumps({"manifest_version": 2, "name": "storage test", "version": "1", "browser_specific_settings": {"gecko": {"id": ID}},
                   "permissions": ["storage", "unlimitedStorage", "declarativeNetRequest", "http://127.0.0.1/*"], "background": {"scripts": ["b.js"]}}))
        z.writestr("b.js", SCRIPT % int(sys.argv[3]))
    sys.exit(0)

firefox, profile, port = sys.argv[2], sys.argv[3], int(sys.argv[4])
want = sys.argv[5] if len(sys.argv) > 5 else ""
got, done = {}, threading.Event()

class H(http.server.BaseHTTPRequestHandler):
    def log_message(self, *a): pass
    def reply(self, body=b""):
        self.send_response(200); self.send_header("content-type", "text/html"); self.end_headers(); self.wfile.write(body)
    def do_GET(self): self.reply(PAGE if self.path == "/" else want.encode() if self.path == "/want" else b"")
    def do_POST(self):
        got[self.path[1:]] = json.loads(self.rfile.read(int(self.headers["content-length"]))); self.reply()
        if len(got) == 2: done.set()

http.server.ThreadingHTTPServer.allow_reuse_address = True
srv = http.server.ThreadingHTTPServer(("127.0.0.1", port), H)
threading.Thread(target=srv.serve_forever, daemon=True).start()
home = tempfile.mkdtemp(prefix="ffhome-")
env = dict(os.environ, HOME=home, XDG_CACHE_HOME=home + "/c", MOZ_HEADLESS="1", MOZ_DISABLE_AUTO_SAFE_MODE="1")
p = subprocess.Popen([firefox, "--headless", "--no-remote", "--profile", profile, f"http://127.0.0.1:{port}/"], env=env,
                     stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, start_new_session=True)
done.wait(40)
threading.Event().wait(1)
os.killpg(p.pid, signal.SIGTERM)
try: p.wait(15)
except subprocess.TimeoutExpired: os.killpg(p.pid, signal.SIGKILL); p.wait()
shutil.rmtree(home, ignore_errors=True)
print(json.dumps(got, sort_keys=True))
