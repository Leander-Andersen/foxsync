#!/usr/bin/env python3
"""What Windows Installer would do for every pair of the given MSIs, decided from their own tables (DESIGN section 102.3).

  python3 -I agent/scripts/installer-versions.py <msi oldest> ... <msi newest>

A newer build over an older one must be an upgrade that removes the old product and replaces the program; an older one
over a newer one must be refused. Exit status 1 names the pairs that are not so. Used by e2e-installers.sh.
"""
import subprocess, sys


def rows(msi, table):
    out = subprocess.run(["msiinfo", "export", msi, table], check=True, capture_output=True).stdout.decode().replace("\r\n", "\n").split("\n")
    return [dict(zip(out[0].split("\t"), l.split("\t"))) for l in out[3:] if l]


def num(v):
    return tuple(int(x) for x in v.split("."))


def read(msi):
    prop = {r["Property"]: r["Value"] for r in rows(msi, "Property")}
    search = next(r["Signature_"] for r in rows(msi, "AppSearch") if r["Property"] == "SAVEDBUILD")
    name = next(r["Name"] for r in rows(msi, "RegLocator") if r["Signature_"] == search)
    build = next(r["Value"] for r in rows(msi, "Registry") if r["Name"].startswith("Build-"))
    cond = next(r["Condition"] for r in rows(msi, "LaunchCondition") if "SAVEDBUILD" in r["Condition"])
    head = "Installed OR NOT SAVEDBUILD OR SAVEDBUILD <= "
    assert cond.startswith(head), cond
    file = next(r["Version"] for r in rows(msi, "File") if r["FileName"] == "foxsyncw.exe")
    return {"name": msi.rsplit("/", 1)[-1], "version": num(prop["ProductVersion"]), "code": prop["ProductCode"],
            "upgrade": rows(msi, "Upgrade"), "value": "Build-" + prop["ProductVersion"], "build": int(build),
            "search": name, "limit": int(cond[len(head):]), "file": num(file)}


def found(row, version):
    """Does this row of the Upgrade table detect an installed product of this version?"""
    bits = int(row["Attributes"])
    lo, hi = row["VersionMin"], row["VersionMax"]
    if lo and not (version > num(lo) or bits & 256 and version == num(lo)):
        return False
    return not hi or version < num(hi) or bool(bits & 512) and version == num(hi)


def outcome(new, old):
    hits = [r for r in new["upgrade"] if found(r, old["version"])]
    if any(int(r["Attributes"]) & 2 for r in hits):  # detect only: a newer product
        return "refused"
    saved = old["build"] if old["value"] == new["search"] else None
    if saved is not None and saved > new["limit"]:
        return "refused"
    if new["code"] == old["code"]:
        return "same product"
    return "upgrade" if hits else "beside"


def resource(msi):
    """The file version the program itself carries (cmd/foxsync/gen): x.y.z.N for b.N, x.y.z.0 for the release."""
    return msi["version"] + (msi["build"] if msi["build"] != 65535 else 0,)


def main():
    ms = [read(p) for p in sys.argv[1:]]
    wrong = []
    for i, old in enumerate(ms):
        for j, new in enumerate(ms):
            want = "same product" if i == j else "upgrade" if j > i else "refused"
            got = outcome(new, old)
            if got != want:
                wrong.append(f"{new['name']} over {old['name']}: {got}, not {want}")
            if j > i and not new["file"] > resource(old):
                wrong.append(f"{new['name']} over {old['name']}: the program would be kept ({new['file']} is not above {resource(old)})")
    print("\n".join(wrong) or f"{len(ms) * len(ms)} pairs as they should be")
    sys.exit(1 if wrong else 0)


if __name__ == "__main__":
    main()
