#!/usr/bin/env python3
"""Keeps the setting NAMES (never a value) of a browser's profile as a test fixture for the block list
(internal/policy/testdata/chromium-names/<browser>.txt). Keys that are web addresses, ids or numbers are replaced.

  python3 -I agent/scripts/chromium-profile-names.py <browser> <Preferences file made by a test run> ...

Only for profiles a test run made: never for a person's own."""
import json, os, re, sys

OUT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "policy", "testdata", "chromium-names")


def key(k):
    if "://" in k or "," in k:
        return "https://example%2Eorg:443,*"
    k = re.sub(r"[a-p]{32}", "a" * 32, k)
    k = re.sub(r"[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}", "00000000-0000-0000-0000-000000000000", k)
    k = re.sub(r"[0-9A-Fa-f]{24,}", "0" * 32, k)
    return k.replace("%", "%25").replace(".", "%2E") if "." in k else k


def walk(prefix, v, out):
    if isinstance(v, dict):
        for k, x in v.items():
            walk(prefix + "." + key(k) if prefix else key(k), x, out)
    elif prefix:
        out.add(prefix)


if __name__ == "__main__":
    out = set()
    for f in sys.argv[2:]:
        with open(f, encoding="utf-8") as h:
            walk("", json.load(h), out)
    os.makedirs(OUT, exist_ok=True)
    with open(os.path.join(OUT, sys.argv[1] + ".txt"), "w", encoding="utf-8") as h:
        h.write("".join(n + "\n" for n in sorted(out)))
    print(sys.argv[1], len(out))
