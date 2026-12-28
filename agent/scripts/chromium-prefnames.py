#!/usr/bin/env python3
"""Writes the setting names Chromium's source knows (internal/policy/chromium_names.txt). A name in that list means the
same in every browser of the family, so it travels in the shared layer (DESIGN section 118).

  python3 -I agent/scripts/chromium-prefnames.py <chromium checkout> <version> [out]

The checkout needs only the files that declare names (pref_names*, pref_constants.h, *_prefs.h/.cc). Read as text,
nothing of it is run."""
import os, re, sys

FILE = re.compile(r"(pref(erence)?_?names[a-z_]*\.(h|cc|inc)|pref_constants\.h|_prefs\.(h|cc))$")
# a string constant: k<Name>[] = "..."  or  std::string_view k<Name> = "..."
CONST = re.compile(r'\bk[A-Za-z0-9_]+(?:\[\])?\s*=\s*"((?:[^"\\\n]|\\.)*)"')
NAME = re.compile(r"^[a-z][a-z0-9_]*(\.[A-Za-z0-9_]+)*$")


def names(root):
    out = set()
    for d, dirs, files in os.walk(root):
        dirs[:] = [x for x in dirs if x not in (".git", "ios", "android", "test")]
        for f in files:
            if FILE.search(f) and "test" not in f:
                with open(os.path.join(d, f), encoding="utf-8", errors="replace") as h:
                    out.update(n for n in CONST.findall(h.read()) if NAME.match(n) and len(n) < 200)
    return out


if __name__ == "__main__":
    src, version = sys.argv[1], sys.argv[2]
    out = sys.argv[3] if len(sys.argv) > 3 else os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "internal", "policy", "chromium_names.txt")
    got = sorted(names(src))
    with open(out, "w", encoding="utf-8") as h:
        h.write("# Setting names Chromium %s declares. Made by scripts/chromium-prefnames.py; do not edit.\n" % version)
        h.write("".join(n + "\n" for n in got))
    print(len(got), "names ->", out)
