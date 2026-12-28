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
    if d.get("options"):  # a page's controls give strings; the value has the setting's own type
        def own(o):
            if isinstance(o, str) and isinstance(dflt, bool):
                return o == "true"
            if isinstance(o, str) and isinstance(dflt, int):
                return int(o) if o.lstrip("-").isdigit() else None
            return o
        return [o for o in map(own, d["options"]) if o is not None and o != dflt]
    if t in ("boolean", "bool") and isinstance(dflt, bool):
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


def stored_in(drive, family, b, name):
    """what the closed browser's file holds"""
    if family == "chromium":
        return read_file(B.profile_dir(drive.home, b) + "/Preferences", name)
    root = ".mozilla/firefox" if b == "firefox" else ".waterfox"
    with open(drive.homes[b] + "/" + root + "/p.default/prefs.js") as f:
        for line in f:
            if line.startswith('user_pref("%s", ' % name):
                return json.loads(line.rstrip()[len(name) + 15:-2])
    return None


def trace(drive, family, fam, batch, source, when):
    """TRACE=1: what every closed browser's file holds, to follow one setting through a round"""
    if os.environ.get("TRACE"):
        for n, names, v in batch:
            have = {b: stored_in(drive, family, b, names[b]) for b in fam if b in names}
            print("  trace %s=%r from %s, %s: %s" % (n, v, source, when, have), flush=True)


def protected(prefs, name):
    """whether this very file guards the setting with a MAC (foxsync then neither reads nor writes it)"""
    parts = name.split(".")
    for f in (prefs, os.path.join(os.path.dirname(prefs), "Secure Preferences")):
        if os.path.exists(f):
            with open(f) as h:
                cur = json.load(h).get("protection", {}).get("macs", {})
            for p in parts:
                if not isinstance(cur, dict) or p not in cur:
                    break
                cur = cur[p]
                if isinstance(cur, str):
                    return True
            else:
                return True
    return False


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
        for part in (live, {}):  # a value that takes the browser down with it is written into the file below
            try:
                br = B.start(b, self.home)
                try:
                    s = br.page("chrome://settings/")
                    for n, v in part.items():
                        if br.js(s, """(async(k,v)=>{try{return await new Promise(r=>chrome.settingsPrivate.setPref(k,v,'',r))}catch(e){return false}})(%s,%s)""" % (json.dumps(n), json.dumps(v))):
                            done.add(n)
                    if reads:
                        got = br.js(s, """(async(n)=>{const o={};for(const p of await chrome.settingsPrivate.getAllPrefs())if(n.includes(p.key))o[p.key]=p.value;return o})(%s)""" % json.dumps(reads))
                finally:
                    br.quit()
                break
            except (OSError, ValueError, RuntimeError) as e:
                print("  %s stopped during a session (%s): %s" % (b, type(e).__name__, sorted(part)[len(done):len(done) + 1]), flush=True)
        prefs = B.profile_dir(self.home, b) + "/Preferences"
        for n, v in writes.items():
            if n not in done:  # not reachable through the settings API: written as the browser would store it
                write_file(prefs, n, v)
                done.add(n)
        return done, got, prefs


class Gecko:
    def __init__(self, homes):
        self.homes = homes  # browser -> home

    JS = """const [writes,reads]=arguments;const p=Services.prefs;const set=[],def=[];
      for(const [k,v] of Object.entries(writes)){try{if(typeof v==='boolean')p.setBoolPref(k,v);else if(typeof v==='number')p.setIntPref(k,v);else p.setStringPref(k,v);set.push(k);if(!p.prefHasUserValue(k))def.push(k)}catch(e){}}
      p.savePrefFile(null);const got={};
      for(const n of reads){try{const t=p.getPrefType(n);got[n]=t===128?p.getBoolPref(n):t===64?p.getIntPref(n):t===32?p.getStringPref(n):null}catch(e){}}
      return {set,got,def}"""

    def run(self, b, writes, reads):
        br = B.Fox(b, self.homes[b])
        try:
            r = br.js(self.JS, writes, reads)
        finally:
            br.quit()
        self.defaults = set(r["def"])  # equal to that browser's own default: nothing is stored
        return set(r["set"]), r["got"], None


def main(foxsync, fshome, family, result):
    sections = doc_sections(AGENT + "/../docs/SETTINGS.md")
    with open(AGENT + "/internal/policy/settings_map.json") as f:
        smap = json.load(f)
    fam = [b for b in (B.CHROMIUM_BINS if family == "chromium" else B.FOXES) if B.have(b)]
    inv = {b: load(b) for b in fam}
    drive = Chromium(fshome) if family == "chromium" else Gecko({b: fshome for b in fam})

    def sync():
        for _ in range(3):  # a browser listed before the one that sent takes it in the next round
            r = subprocess.run([foxsync, "sync"], env=dict(os.environ, FOXSYNC_HOME=fshome, FOXSYNC_TEST="1", FOXSYNC_NO_BROWSER="1"),
                               stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=300, text=True)
            with open(result + ".sync.log", "a") as log:
                log.write(r.stdout)
            if r.returncode:
                print("  sync said: " + " | ".join(r.stdout.strip().splitlines()[-3:])[:300], flush=True)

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
    only = os.environ.get("ONLY", "").split()  # these settings alone, to look at a failure again
    if only:
        entries = [e for e in entries if e[0] in only]
    targets = os.environ.get("TARGETS", "").split()  # one piece of a run split by receiving browser (merge.py)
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
            done, _, srcfile = drive.run(s, {names[s]: v for n, names, v in batch}, [])
            # a setting the browser does not keep in the profile's file cannot travel with the profile
            kept = {n for n, names, v in batch if not srcfile or read_file(srcfile, names[s]) == v}
            reset = set(drive.defaults) if family == "gecko" else set()
            trace(drive, family, fam, batch, s, "after its session")
            sync()
            trace(drive, family, fam, batch, s, "after the sync")
            for t in fam:
                if t == s or (targets and t not in targets):
                    continue
                here = [(n, names, v) for n, names, v in batch if t in names]
                if not here:
                    continue
                arrived = {n for n, names, v in here if stored_in(drive, family, t, names[t]) == v}  # before it starts
                _, got, prefs = drive.run(t, {}, [names[t] for n, names, v in here])
                for n, names, v in here:
                    key, local = "%s %s>%s" % (n, s, t), names[t]
                    if names[s] not in done:
                        res[key] = "untested: the source would not take the value"
                        continue
                    if n not in kept:
                        res[key] = "outside: %s does not keep it in the profile (%s)" % (s, names[s])
                        continue
                    if prefs and (protected(prefs, local) or protected(srcfile, names[s])):
                        res[key] = "protected: the browser guards it against outside changes, so it is left alone"
                        continue
                    if names[s] in reset and got.get(local) != v:
                        res[key] = "untested: the value is the source's own default, the other browser keeps its own default"
                        continue
                    api = got.get(local)
                    stored = read_file(prefs, local) if prefs else api
                    if stored == v and (api is None or api == v):
                        res.setdefault(key, "ok")
                    else:
                        res[key] = "%s: set %r, file %r, running %r" % ("overruled" if n in arrived else "fail", v, stored, api)
            print("round %d, %s: %d set" % (rnd + 1, s, len(batch)), flush=True)
    with open(result, "w") as f:
        json.dump(res, f, indent=1, sort_keys=True)
    ok = sum(1 for v in res.values() if v == "ok")
    bad = {k: v for k, v in res.items() if v.startswith("fail")}
    outside = sum(1 for v in res.values() if v.startswith("outside"))
    guarded = sum(1 for v in res.values() if v.startswith("protected"))
    over = {k: v for k, v in res.items() if v.startswith("overruled")}
    print("== %s: %d works, %d does not, %d arrived and were changed back by the browser, %d kept outside the profile, %d guarded by the browser, %d not tested (%d entries, %d browsers)"
          % (family, ok, len(bad), len(over), outside, guarded, len(res) - ok - len(bad) - len(over) - outside - guarded, len(entries), len(fam)))
    for k, v in sorted(over.items())[:40]:
        print("  " + k + "  " + v[:120])
    for k, v in sorted(bad.items())[:60]:
        print("  " + k + "  " + v[:120])
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(main(*sys.argv[1:]))
