#!/usr/bin/env python3
"""The settings map against the real browsers (DESIGN section 119), driven by e2e-settingsmap-browsers.sh.

One computer, one synced profile per family, every installed browser of the family linked to it. For each setting of the
map and each of its values: set in one browser (through its own settings API while it runs), sync, start the others and
read the value back from the running browser and from its file. Prints counts and the failures only.

  run.py <foxsync> <foxsync home> <family: chromium|gecko> <result.json>"""
import json, os, subprocess, sys, zlib
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import browsers as B

AGENT = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "../.."))
DATA = AGENT + "/internal/policy/testdata/settings/"
ROUNDS = int(os.environ.get("ROUNDS", "3"))
# switching these in a RUNNING browser closes it; they are written into the file instead
BY_FILE = {("brave", "brave.tabs.vertical_tabs_enabled"), ("brave", "vertical_tabs.enabled")}


def load(b):
    with open(DATA + b + ".json") as f:
        return json.load(f)


def values(d):
    """the values to try: everything but the default, one per round"""
    t, dflt = d["type"], d["default"]
    if d.get("options"):
        return [o for o in d["options"] if o != dflt and str(o) != str(dflt)]
    if t == "boolean" and isinstance(dflt, bool):
        return [not dflt, dflt, not dflt]
    if t in ("number", "integer", "int", "double") and isinstance(dflt, (int, float)):
        return [dflt + 1]
    return []


def doc_sections(path):
    """docs/SETTINGS.md is the table the run walks: section key -> {name: browsers}"""
    keys = {"shared by every browser of the family": "family", "shared between the browsers that have it": "some",
            "Chrome family: one browser's own": "one", "Firefox and Waterfox: shared between both": "fx"}
    out, cur = {}, None
    with open(path) as f:
        for line in f:
            if line.startswith("## "):
                cur = next((v for k, v in keys.items() if k in line), None)
            elif cur and line.startswith("| `"):
                c = [x.strip() for x in line.split("|")]
                out.setdefault(cur, {})[c[1].strip("`")] = c[2].split()
    return out


def read_file(path, name):
    with open(path) as f:
        cur = json.load(f)
    for p in name.split("."):
        if not isinstance(cur, dict) or p not in cur:
            return None
        cur = cur[p]
    return cur


def write_file(path, name, value):
    with open(path) as f:
        d = json.load(f)
    cur = d
    for p in name.split(".")[:-1]:
        cur = cur.setdefault(p, {})
    cur[name.split(".")[-1]] = value
    with open(path, "w") as f:
        json.dump(d, f, separators=(",", ":"))


class Chromium:
    def __init__(self, home):
        self.home = home

    def run(self, b, writes, reads):
        """one session: writes {name: value}, then reads [name] -> {name: value}; returns (set, got)"""
        done, got = set(), {}
        live = {n: v for n, v in writes.items() if (b, n) not in BY_FILE}
        br = B.start(b, self.home)
        try:
            s = br.page("chrome://settings/")
            if live:
                r = br.js(s, """(async(w)=>{const ok=[];for(const [k,v] of Object.entries(w)){
                  try{if(await new Promise(r=>chrome.settingsPrivate.setPref(k,v,'',r)))ok.push(k)}catch(e){}}return ok})(%s)""" % json.dumps(live))
                done.update(r)
            if reads:
                got = br.js(s, """(async(n)=>{const o={};for(const p of await chrome.settingsPrivate.getAllPrefs())if(n.includes(p.key))o[p.key]=p.value;return o})(%s)""" % json.dumps(reads))
        finally:
            br.quit()
        prefs = B.profile_dir(self.home, b) + "/Preferences"
        for n, v in writes.items():
            if n not in done:  # not reachable through the settings API: written as the browser would store it
                write_file(prefs, n, v)
                done.add(n)
        return done, got, prefs


class Gecko:
    def __init__(self, homes):
        self.homes = homes  # browser -> home

    JS = """const [writes,reads]=arguments;const p=Services.prefs;const set=[];
      for(const [k,v] of Object.entries(writes)){try{if(typeof v==='boolean')p.setBoolPref(k,v);else if(typeof v==='number')p.setIntPref(k,v);else p.setStringPref(k,v);set.push(k)}catch(e){}}
      p.savePrefFile(null);const got={};
      for(const n of reads){try{const t=p.getPrefType(n);got[n]=t===128?p.getBoolPref(n):t===64?p.getIntPref(n):t===32?p.getStringPref(n):null}catch(e){}}
      return {set,got}"""

    def run(self, b, writes, reads):
        br = B.Fox(b, self.homes[b])
        try:
            r = br.js(self.JS, writes, reads)
        finally:
            br.quit()
        return set(r["set"]), r["got"], None


def main(foxsync, fshome, family, result):
    sections = doc_sections(AGENT + "/../docs/SETTINGS.md")
    with open(AGENT + "/internal/policy/settings_map.json") as f:
        smap = json.load(f)
    fam = [b for b in (B.CHROMIUM_BINS if family == "chromium" else B.FOXES) if B.have(b)]
    inv = {b: load(b) for b in fam}
    drive = Chromium(fshome) if family == "chromium" else Gecko({b: fshome for b in fam})

    def sync():
        for _ in range(2):
            subprocess.run([foxsync, "sync"], env=dict(os.environ, FOXSYNC_HOME=fshome, FOXSYNC_TEST="1", FOXSYNC_NO_BROWSER="1"),
                           stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=300)

    # entries: (label, {browser: its name}, definition)
    entries = []
    for t in smap["translations"]:
        if family == "chromium":
            names = {b: t["local"].get(b, t["shared"]) for b in fam if b in t["local"] or t["shared"] in inv[b]}
            d = next((inv[b][n] for b, n in names.items() if n in inv[b]), None)
            entries.append((t["shared"], names, d))
    translated = {n for t in smap["translations"] for n in t["local"].values()} | {t["shared"] for t in smap["translations"]}
    for sec in ("family", "some", "fx"):
        for n, who in sections.get(sec, {}).items():
            names = {b: n for b in fam if b in who}
            if names and n not in translated:
                entries.append((n, names, inv[next(iter(names))][n]))
    res = {}  # "name from>to" -> "ok" | "fail: ..." | "untested: ..."
    for n, names, d in entries:
        if len(names) < 2:
            res[n] = "untested: fewer than two browsers with it installed here"
        elif not values(d):
            res[n] = "untested: no value to choose by script (%s)" % d["type"]
    for rnd in range(ROUNDS):
        todo = [(n, names, values(d)[rnd]) for n, names, d in entries if len(names) > 1 and len(values(d)) > rnd]
        if not todo:
            break
        # every entry gets one source browser per round, so every browser is a source across entries and rounds
        src = {n: sorted(names)[(zlib.crc32(n.encode()) + rnd) % len(names)] for n, names, _ in todo}
        for s in fam:
            batch = [(n, names, v) for n, names, v in todo if src[n] == s]
            if not batch:
                continue
            sync()  # the source holds what was last agreed
            done, _, _ = drive.run(s, {names[s]: v for n, names, v in batch}, [])
            sync()
            for t in fam:
                if t == s:
                    continue
                here = [(n, names, v) for n, names, v in batch if t in names]
                if not here:
                    continue
                _, got, prefs = drive.run(t, {}, [names[t] for n, names, v in here])
                for n, names, v in here:
                    key, local = "%s %s>%s" % (n, s, t), names[t]
                    if names[s] not in done:
                        res[key] = "untested: the source would not take the value"
                        continue
                    api = got.get(local)
                    stored = read_file(prefs, local) if prefs else api
                    if stored == v and (api is None or api == v):
                        res.setdefault(key, "ok")
                    else:
                        res[key] = "fail: set %r, file %r, running %r" % (v, stored, api)
            print("round %d, %s: %d set" % (rnd + 1, s, len(batch)), flush=True)
    with open(result, "w") as f:
        json.dump(res, f, indent=1, sort_keys=True)
    ok = sum(1 for v in res.values() if v == "ok")
    bad = {k: v for k, v in res.items() if v.startswith("fail")}
    print("== %s: %d works, %d does not, %d not tested (%d entries, %d browsers)" % (family, ok, len(bad), len(res) - ok - len(bad), len(entries), len(fam)))
    for k, v in sorted(bad.items())[:60]:
        print("  " + k + "  " + v[:120])
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
