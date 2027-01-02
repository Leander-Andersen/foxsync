#!/usr/bin/env python3
"""Every setting a person can choose, per browser: name, type, label, allowed values, default. Read from the RUNNING
browsers' own settings pages (and Vivaldi's prefs_definitions.json), on scratch profiles.

  python3 -I agent/scripts/settingsmap/inventory.py <out folder> [browser ...]

writes <out>/<browser>.json: {name: {type, default, label?, options?: [[value, label]], from}}. Run it again for a new
browser version and compare (settingsmap.py new)."""
import concurrent.futures as cf, json, os, shutil, sys, tempfile, time
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import browsers as B

ROUTES = ["", "people", "appearance", "search", "defaultBrowser", "onStartup", "languages", "downloads", "accessibility",
          "system", "privacy", "security", "cookies", "performance", "autofill", "fonts", "searchEngines", "content",
          "content/all", "siteData", "clearBrowserData", "passwords", "payments", "addresses", "safetyCheck", "ai", "reset",
          "privacy/thirdPartyCookies", "content/notifications", "content/location", "content/popups", "content/automaticDownloads",
          "content/pdfDocuments", "content/sound", "content/images", "content/javascript", "trackingProtection", "shields",
          "braveContent", "newTab", "extensions", "helpTips", "web3", "tabs", "sidebar"]

SCRAPE = """(async()=>{
 const out={};const api=chrome.settingsPrivate;
 if(api)for(const p of await api.getAllPrefs())out[p.key]={type:p.type,default:p.value,fixed:!!p.enforcement,from:'settingsPrivate'};
 const els=[];const walk=n=>{for(const e of n.querySelectorAll('*')){els.push(e);if(e.shadowRoot)walk(e.shadowRoot)}};walk(document);
 const text=e=>(e&&(e.label||e.getAttribute&&e.getAttribute('label')||e.textContent)||'').trim().replace(/\\s+/g,' ').slice(0,120);
 const page={};
 for(const e of els){const p=e.pref;if(!p||!p.key)continue;const o=page[p.key]||(page[p.key]={});
  const l=text(e);if(l&&!o.label)o.label=l;
  if(Array.isArray(e.menuOptions))o.options=e.menuOptions.map(x=>[x.value,x.name]);
  if(e.tagName==='SETTINGS-RADIO-GROUP'){const r=[...e.querySelectorAll('[name]')].concat(e.shadowRoot?[...e.shadowRoot.querySelectorAll('[name]')]:[]);
   if(r.length)o.options=r.map(x=>[x.getAttribute('name'),text(x)])}
  if(Array.isArray(e.ticks))o.options=e.ticks.map(x=>[typeof x==='object'?x.value:x,typeof x==='object'?x.label:'']);}
 return {api:out,page}})()"""


def chromium(name, home):
    b = B.start(name, home)
    got = {}
    try:
        for r in ROUTES:
            try:
                s = b.page("chrome://settings/" + r)
                v = b.js(s, SCRAPE)

            except RuntimeError:
                continue
            for k, x in v["api"].items():
                got.setdefault(k, x)
            for k, x in v["page"].items():
                got.setdefault(k, {"from": "page"}).update({a: c for a, c in x.items() if c})
    finally:
        b.quit()
    if name == "vivaldi":
        vivaldi(got)
    return got


def vivaldi(got):
    f = B.BR + "/vivaldi/opt/vivaldi/resources/vivaldi/prefs_definitions.json"
    with open(f) as h:
        d = json.load(h)

    def walk(prefix, v):
        if isinstance(v, dict) and "type" in v and isinstance(v["type"], str):
            x = got.setdefault(prefix, {})
            x.update(type=v["type"], default=v.get("default", v.get("default_linux")), syncable=bool(v.get("syncable")), **{"from": x.get("from", "definitions")})
            if "enum_values" in v:
                e = v["enum_values"]
                x["options"] = [[n, label] for label, n in e.items()] if isinstance(e, dict) else [[i, i] for i in e]
        elif isinstance(v, dict):
            for k, c in v.items():
                walk(prefix + "." + k, c)
    for root in ("vivaldi",):
        walk(root, d.get(root, {}))


# the settings page of Firefox and Waterfox: what it registers, with the choices its controls offer
FOX = """
 const win=Services.wm.getMostRecentWindow('navigator:browser');
 const tab=win.gBrowser.addTab('about:preferences',{triggeringPrincipal:Services.scriptSecurityManager.getSystemPrincipal()});
 win.gBrowser.selectedTab=tab;
 let w;for(let i=0;i<150;i++){w=tab.linkedBrowser.contentWindow;if(w&&w.Preferences&&w.document.readyState==='complete')break;await new Promise(r=>win.setTimeout(r,200))}
 for(const pane of ['paneGeneral','paneHome','paneSearch','panePrivacy','paneSync','paneAppearance','paneWaterfox','paneDownloads','paneTabs','paneTabsBrowsing','paneLanguages','paneAccessibility','paneAi']){
  try{await w.gotoPref(pane)}catch(e){}await new Promise(r=>win.setTimeout(r,800))}
 const out={};const def=Services.prefs.getDefaultBranch('');
 const read=(b,n)=>{switch(b.getPrefType(n)){case 32:return b.getStringPref(n);case 64:return b.getIntPref(n);case 128:return b.getBoolPref(n)}return null};
 for(const p of w.Preferences.getAll()){let d=null;try{d=read(def,p.id)}catch(e){}out[p.id]={type:p.type,default:d,from:'settingsPage'}}
 const all=[];const walk=n=>{for(const e of n.querySelectorAll('*')){all.push(e);if(e.shadowRoot)walk(e.shadowRoot)}};walk(w.document);
 for(const t of w.document.querySelectorAll('template'))walk(t.content);
 const text=e=>(e.getAttribute('label')||e.textContent||e.getAttribute('data-l10n-id')||'').trim().replace(/\\s+/g,' ').slice(0,120);
 for(const e of all){const id=e.getAttribute&&e.getAttribute('preference');if(!id||!out[id])continue;
  if(!out[id].label)out[id].label=text(e);
  const items=[...e.querySelectorAll('menuitem[value],radio[value],option[value],moz-radio[value]')];
  if(items.length)out[id].options=items.map(x=>[x.getAttribute('value'),text(x)])}
 const names=Services.prefs.getChildList('');
 return {settings:out,all:Object.fromEntries(names.map(n=>{let v=null;try{v=read(Services.prefs,n)}catch(e){}return [n,v]}))};
"""


def fox(name, home):
    b = B.Fox(name, home)
    try:
        v = b.js(FOX, wait=True)
        if isinstance(v, str):
            raise RuntimeError(v[:300])
        return v
    finally:
        b.quit()


def one(name, out, root):
    home = root + "/" + name
    if name in B.FOXES:
        v = fox(name, home)
        with open(out + "/" + name + ".all.json", "w") as f:
            json.dump(v["all"], f, indent=0, sort_keys=True)
        v = v["settings"]
    else:
        v = chromium(name, home)
    with open(out + "/" + name + ".json", "w") as f:
        json.dump(v, f, indent=1, sort_keys=True)
    return "%s: %d settings, %d with choices" % (name, len(v), sum(1 for x in v.values() if x.get("options")))


def main(out, names):
    os.makedirs(out, exist_ok=True)
    root = tempfile.mkdtemp(prefix="settingsmap-")
    names = names or list(B.CHROMIUM_BINS) + list(B.FOXES)
    for n in [n for n in names if not B.have(n)]:
        print(n + ": not installed here, skipped")
    screen = B.screen()
    try:
        with cf.ThreadPoolExecutor(int(os.environ.get("JOBS", "3"))) as ex:
            jobs = {ex.submit(one, n, out, root): n for n in names if B.have(n)}
            for j in cf.as_completed(jobs):
                print(j.result() if not j.exception() else "%s FAILED: %s" % (jobs[j], str(j.exception())[:300]), flush=True)
    finally:
        screen.terminate()
        shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2:])
