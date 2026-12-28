#!/usr/bin/env python3
"""One table from the pieces of a split run of run.py: merge.py <out.json> <result.json>..."""
import collections, json, sys


def main(out, pieces):
    res = {}
    for p in pieces:
        with open(p) as f:
            res.update(json.load(f))
    with open(out, "w") as f:
        json.dump(res, f, indent=1, sort_keys=True)
    words = {"ok": "works", "fail": "does not", "overruled": "changed back by the browser", "outside": "outside the profile",
             "protected": "guarded by the browser", "untested": "not tested"}
    table, bad = collections.defaultdict(collections.Counter), collections.defaultdict(list)
    for key, v in res.items():
        kind = v.split(":")[0]
        name, _, way = key.partition(" ")
        to = way.split(">")[-1] if way else "-"
        table[to][kind] += 1
        table["all"][kind] += 1
        if kind in ("fail", "overruled"):
            bad[kind, name].append(way)
    print("| into | " + " | ".join(words.values()) + " |\n|---" * 1 + "|---" * len(words) + "|")
    for to in sorted(table, key=lambda t: (t == "all", t)):
        print("| %s | %s |" % (to, " | ".join(str(table[to][k]) for k in words)))
    for kind, name in sorted(bad):
        print("%s %s (%d): %s" % (words[kind], name, len(bad[kind, name]), " ".join(bad[kind, name][:6])))


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2:])
