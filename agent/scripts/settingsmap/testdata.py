#!/usr/bin/env python3
"""Turns an inventory (inventory.py) into the committed test data of the settings map, without anything of the
machine that made it, and says what is new.

  python3 -I agent/scripts/settingsmap/testdata.py <inventory folder> [--write]"""
import json, os, re, sys

OUT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../internal/policy/testdata/settings")
BROWSERS = "chromium chrome edge brave vivaldi opera operagx firefox waterfox".split()
LOCAL = re.compile(r"(^|\")(/|~/|[a-zA-Z]:\\\\|file:)|/tmp/|/home/|[0-9a-f]{8}-[0-9a-f]{4}-")


def clean(x):
    d = x.get("default")
    if LOCAL.search(json.dumps(d)) or len(json.dumps(d)) > 200:
        d = None
    y = {"type": str(x.get("type", "")).lower(), "default": d}
    if x.get("options"):
        y["options"] = [o[0] for o in x["options"]]
    return y


def main(inv, write):
    os.makedirs(OUT, exist_ok=True)
    for b in BROWSERS:
        src = os.path.join(inv, b + ".json")
        if not os.path.exists(src):
            print(b + ": not in this inventory")
            continue
        with open(src) as f:
            new = {n: clean(x) for n, x in json.load(f).items() if not n.startswith(("generated.", "synthetic.", "fake"))}
        path = os.path.join(OUT, b + ".json")
        old = {}
        if os.path.exists(path):
            with open(path) as f:
                old = json.load(f)
        added, gone = sorted(set(new) - set(old)), sorted(set(old) - set(new))
        print("%s: %d settings, %d new, %d gone" % (b, len(new), len(added), len(gone)))
        if old:
            for n in added[:40]:
                print("  new " + n)
        if write:
            with open(path, "w") as f:
                f.write("{\n" + ",\n".join("%s: %s" % (json.dumps(n), json.dumps(new[n], sort_keys=True)) for n in sorted(new)) + "\n}\n")


if __name__ == "__main__":
    main(sys.argv[1], "--write" in sys.argv[2:])
