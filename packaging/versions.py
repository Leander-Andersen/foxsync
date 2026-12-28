#!/usr/bin/env python3
"""The version numbers of the installers of one release, as shell assignments (DESIGN section 102.3, 102.4).

  python3 -I packaging/versions.py 0.13.0-b.2

Only x.y.z and x.y.z-b.N are release versions. Windows Installer compares three numbers, so ProductVersion (TRIPLE) is
x.y.z for every build of it; ORDER (b.N = N, the release = 65535) says which of two builds with the same x.y.z is newer.
"""
import re, sys, uuid

NAMESPACE = uuid.UUID("9c0f7a52-3b1e-4d7a-9a43-5f0e2c8d6b19")  # fixed for ever: product codes and ids come from it
RELEASE = 65535


def numbers(version):
    m = re.fullmatch(r"(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-b\.([1-9]\d*))?", version)
    if not m:
        raise ValueError(f"not a release version (x.y.z or x.y.z-b.N): {version!r}")
    major, minor, patch = (int(m[i]) for i in (1, 2, 3))
    order = RELEASE if m[4] is None else int(m[4])
    if major > 255 or minor > 255 or patch > 65535 or (m[4] is not None and order >= RELEASE):
        raise ValueError(f"version {version}: Windows allows 255.255.65535 and b.{RELEASE - 1} at most")
    triple = f"{major}.{minor}.{patch}"
    guid = lambda what: str(uuid.uuid5(NAMESPACE, what)).upper()
    return {
        "TRIPLE": triple,
        "ORDER": str(order),
        # the File table's version: always at or above the program's own resource (x.y.z.N, the release x.y.z.0)
        "FILEVERSION": f"{triple}.{order}",
        "PRODUCTCODE": guid("product:" + version),
        "USERPRODUCTCODE": guid("user-product:" + version),
        "BUILDCOMPONENT": guid("build:" + triple),
        "DEBVERSION": version.replace("-", "~"),
        # the lowest file version that is newer than this build (the release is 65535: the next patch)
        "NEWERVERSION": f"{triple}.{order + 1}" if order < RELEASE else f"{major}.{minor}.{patch + 1}.0",
    }


if __name__ == "__main__":
    try:
        for k, v in numbers(sys.argv[1]).items():
            print(f"{k}={v}")
    except (ValueError, IndexError) as e:
        sys.exit(f"versions: {e}")
