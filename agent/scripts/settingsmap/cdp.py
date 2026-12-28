"""Starts a Chromium-family browser on a scratch user-data dir, drives it over the DevTools port, closes it as a person does."""
import base64, json, os, socket, struct, subprocess, time, urllib.parse


class Browser:
    def __init__(self, exe, udd, extra=()):
        self.udd, self.n = udd, 0
        port = os.path.join(udd, "DevToolsActivePort")
        os.makedirs(udd, exist_ok=True)
        if os.path.exists(port):
            os.remove(port)
        self.proc = subprocess.Popen([exe, "--remote-debugging-port=0", "--user-data-dir=" + udd, "--no-first-run",
                                      "--no-default-browser-check", *extra, "about:blank"],
                                     stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        end = time.time() + 45
        while time.time() < end and not (os.path.exists(port) and len(open(port).read().split()) == 2):
            time.sleep(0.5)
        try:
            p, path = open(port).read().split()
        except (OSError, ValueError):
            self.proc.terminate()   # the process started here, by handle
            raise RuntimeError("the browser gave no DevTools port (exit %s)" % self.proc.poll())
        self.s = socket.create_connection(("127.0.0.1", int(p)), 30)
        key = base64.b64encode(os.urandom(16)).decode()
        self.s.sendall(("GET %s HTTP/1.1\r\nHost: 127.0.0.1:%s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
                        "Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n" % (path, p, key)).encode())
        self.f = self.s.makefile("rb")
        if b"101" not in self.f.readline():
            raise RuntimeError("no websocket")
        while self.f.readline() not in (b"\r\n", b""):
            pass

    def send(self, data):
        n, mask = len(data), os.urandom(4)
        head = bytes([0x81, 0x80 | n]) if n < 126 else bytes([0x81, 0xfe]) + struct.pack(">H", n)
        self.s.sendall(head + mask + bytes(c ^ mask[i % 4] for i, c in enumerate(data)))

    def recv(self):
        msg = b""
        while True:
            b0, b1 = self.f.read(2)
            n = b1 & 0x7f
            if n == 126:
                n = struct.unpack(">H", self.f.read(2))[0]
            elif n == 127:
                n = struct.unpack(">Q", self.f.read(8))[0]
            msg += self.f.read(n)
            if b0 & 0x80:
                return json.loads(msg)

    def cmd(self, method, params=None, session=None):
        self.n += 1
        m = {"id": self.n, "method": method, "params": params or {}}
        if session:
            m["sessionId"] = session
        self.send(json.dumps(m).encode())
        end = time.time() + 90  # a browser that only ever sends events would be waited for without end
        while True:
            if time.time() > end:
                raise OSError("no answer to %s" % method)
            r = self.recv()
            if r.get("id") == self.n:
                if "error" in r:
                    raise RuntimeError("%s: %s" % (method, r["error"]))
                return r["result"]

    def page(self, url):
        t = self.cmd("Target.createTarget", {"url": url})["targetId"]
        time.sleep(4)
        return self.cmd("Target.attachToTarget", {"targetId": t, "flatten": True})["sessionId"]

    def js(self, session, expr):
        r = self.cmd("Runtime.evaluate", {"expression": expr, "awaitPromise": True, "returnByValue": True}, session)
        if "exceptionDetails" in r:
            raise RuntimeError(r["exceptionDetails"].get("exception", {}).get("description", "script error")[:300])
        return r["result"].get("value")

    def add(self, items):
        """items: (folder or None, title, url) on the bookmarks bar; folder None also allows 'other'."""
        s = self.page("chrome://bookmarks/")
        return self.js(s, """(async(items)=>{const t=(await chrome.bookmarks.getTree())[0],bar=t.children[0],other=t.children[1];
          for(const [where,title,url] of items){let p=bar.id;
            if(where==="other")p=other.id;
            else if(where){const c=(await chrome.bookmarks.getChildren(bar.id)).find(x=>x.title===where&&!x.url);
              p=c?c.id:(await chrome.bookmarks.create({parentId:bar.id,title:where})).id;}
            await chrome.bookmarks.create({parentId:p,title,url});}
          return true})(%s)""" % json.dumps(items))

    def tree(self):
        s = self.page("chrome://bookmarks/")
        return self.js(s, """(async()=>{const out=[];const walk=(n,p)=>{if(n.url){out.push(p+n.title)}else{
          for(const c of n.children||[])walk(c,p+(n.parentId?n.title+"/":""))}};
          walk((await chrome.bookmarks.getTree())[0],"");return out.sort()})()""")

    def quit(self):
        try:
            self.cmd("Browser.close")
        except (RuntimeError, OSError, ValueError):
            pass
        self.s.close()
        try:
            self.proc.wait(30)
        except subprocess.TimeoutExpired:
            self.proc.terminate()
        time.sleep(3)
