#!/usr/bin/env python3
"""Reads the finished installers back and says what is wrong with them (DESIGN section 102.8).

  python3 -I agent/scripts/check-installers.py <folder with the release programs> <folder with the installers>
                                               <version> <public key>

wixl ignores what it does not know, so the files are checked, not their sources. Nothing is installed or run.
"""
import base64, hashlib, json, os, re, shutil, stat, subprocess, sys, tempfile

ROOT = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", ".."))
sys.path.insert(0, os.path.join(ROOT, "packaging"))
from versions import numbers  # noqa: E402

UPGRADE_CODE = "{6E81F985-8E6B-47E2-BDF0-3B04B89776D6}"
COMPONENTS = {
    "Program": "{CBB16A13-E71E-4CDD-B64A-1E49C76A63E6}",
    "Marker": "{3E83AE19-8D40-446A-8496-5CAC644CF78C}",
    "Menu": "{421F6E70-C579-4805-8CD1-1CEC6BAD8167}",
    "Link": "{CD2C9D89-1FD4-410D-B3BB-097BA6C69C1C}",
    "Server": "{BA266198-F38E-4CB4-84E4-A9C7B2619826}",
}
# the MSI for one person (DESIGN section 120)
USER_UPGRADE_CODE = "{2B7C1F0D-3A64-4E0B-9C1E-7A5D4F2B8E31}"
USER_COMPONENTS = {
    "Program": "{7D1E2A93-5C0B-4F7E-8A26-91B3C4D5E6F7}",
    "Console": "{0E5B7C21-6D49-4A8F-B3D2-5F6A7B8C9D01}",
    "Marker": "{4A9C3E55-1B72-4D06-9F84-2C3D4E5F6A7B}",
    "Menu": "{C3F1A8B4-72D5-4E19-AB60-3D4E5F6A7B8C}",
    "Link": "{8B2D6F40-E3A1-4C97-95F8-4E5F6A7B8C9D}",
    "Server": "{F6E4B2D8-9A07-4B35-8C1D-5F6A7B8C9D0E}",
}
ARCHES = {"amd64": "amd64", "arm64": "arm64", "armhf": "armv7"}
DEB_FILES = {
    "usr/lib/foxsync/foxsync": 0o755,
    "usr/lib/foxsync/foxsync.system": 0o644,
    "usr/share/applications/foxsync.desktop": 0o644,
    "usr/share/applications/foxsync-link.desktop": 0o644,
    "usr/share/icons/hicolor/48x48/apps/foxsync.png": 0o644,
    "usr/share/icons/hicolor/128x128/apps/foxsync.png": 0o644,
    "usr/share/icons/hicolor/256x256/apps/foxsync.png": 0o644,
    "usr/share/icons/hicolor/scalable/apps/foxsync.svg": 0o644,
    "usr/share/doc/foxsync/copyright": 0o644,
    "usr/share/doc/foxsync/changelog.gz": 0o644,
}
problems = []


def need(ok, what):
    if not ok:
        problems.append(what)


def sha(path):
    with open(path, "rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def run(*cmd):
    return subprocess.run(cmd, check=True, capture_output=True, text=True).stdout


def rows(msi, table):
    """The rows of a table as dictionaries; [] when there is none."""
    r = subprocess.run(["msiinfo", "export", msi, table], capture_output=True)
    if r.returncode:
        return []
    lines = r.stdout.decode().replace("\r\n", "\n").split("\n")
    if len(lines) < 3:
        return []
    return [dict(zip(lines[0].split("\t"), l.split("\t"))) for l in lines[3:] if l]


def check_msi(msi, program, version, tmp):
    n = numbers(version)
    prop = {r["Property"]: r["Value"] for r in rows(msi, "Property")}
    need(prop.get("UpgradeCode") == UPGRADE_CODE, f"msi: upgrade code is {prop.get('UpgradeCode')}")
    need(prop.get("ProductVersion") == n["TRIPLE"], f"msi: ProductVersion is {prop.get('ProductVersion')}, not {n['TRIPLE']}")
    need(prop.get("ProductCode") == "{%s}" % n["PRODUCTCODE"], "msi: the product code is not the one of this version")
    need(prop.get("ALLUSERS") == "1", "msi: not installed for all users")
    need(prop.get("REBOOT") == "ReallySuppress", "msi: a restart is not suppressed")
    need("SERVER" in prop.get("SecureCustomProperties", "").split(";"), "msi: SERVER is not in SecureCustomProperties")
    need("SERVER" not in prop, "msi: SERVER has a value of its own")

    summary = run("msiinfo", "suminfo", msi)
    need("Template: x64;1033" in summary, "msi: not a 64-bit package")

    # nothing runs while it installs: one custom action copies a property; the two that start the installed program are
    # in no sequence, only the window's last page calls them, as the person who runs the window (210 = an installed
    # program, not waited for)
    actions = sorted((r["Action"], r["Type"], r["Source"], r["Target"]) for r in rows(msi, "CustomAction"))
    need(actions == [("KeepServer", "51", "SERVER", "[SAVEDSERVER]"), ("OpenFoxsync", "210", "foxsyncw.exe", ""),
                     ("RepairOwn", "210", "foxsyncw.exe", "repair")], f"msi: custom actions are {actions}")
    for t in ("InstallExecuteSequence", "InstallUISequence", "AdminExecuteSequence", "AdminUISequence", "AdvtExecuteSequence"):
        need(not [r for r in rows(msi, t) if r["Action"] in ("OpenFoxsync", "RepairOwn")], f"msi: {t} starts a program")
    starts = sorted((r["Dialog_"], r["Control_"], r["Argument"]) for r in rows(msi, "ControlEvent") if r["Event"] == "DoAction")
    need(starts == [("FxExitDialog", "Finish", "OpenFoxsync"), ("FxExitDialog", "Finish", "RepairOwn")],
         f"msi: the window starts {starts}")
    dialogs = sorted(r["Dialog"] for r in rows(msi, "Dialog"))
    need(dialogs == sorted("Fx" + n for n in ("ErrorDlg", "ExitDialog", "FatalError", "FilesInUse", "MaintenanceDlg", "ProgressDlg",
                                              "StopDlg", "UserExit", "WelcomeDlg", "WelcomeSetDlg")), f"msi: dialogs are {dialogs}")
    shown = {r["Action"]: (int(r["Sequence"]), r["Condition"]) for r in rows(msi, "InstallUISequence")}
    need(shown.get("FxMaintenanceDlg", (0, ""))[1] == 'Installed AND REMOVE<>"ALL"', "msi: when Repair and Remove are offered")
    need(not [r for r in rows(msi, "Binary")], "msi: it carries a Binary stream (code that could run)")
    for t in ("ServiceInstall", "ServiceControl", "Environment", "IniFile", "RemoveFile", "RemoveIniFile"):
        need(not rows(msi, t), f"msi: the table {t} is not empty")

    seq = {r["Action"]: (int(r["Sequence"]), r["Condition"]) for r in rows(msi, "InstallExecuteSequence")}
    for name in ("InstallExecuteSequence", "InstallUISequence"):
        s = {r["Action"]: (int(r["Sequence"]), r["Condition"]) for r in rows(msi, name)}
        order = [s.get(a, (0, ""))[0] for a in ("AppSearch", "KeepServer", "LaunchConditions", "CostFinalize")]
        need(all(order) and order == sorted(set(order)), f"msi: {name}: search, address and conditions are out of order")
        need(s.get("KeepServer", (0, ""))[1] == "NOT SERVER AND SAVEDSERVER", f"msi: {name}: a given SERVER would be overwritten")
    need(seq.get("RemoveExistingProducts", (0, ""))[0] > seq.get("InstallFinalize", (1 << 30, ""))[0],
         "msi: the old version is removed before the new one is in place")

    cond = sorted(r["Condition"] for r in rows(msi, "LaunchCondition"))
    need(cond == sorted(["NOT WIX_DOWNGRADE_DETECTED", "Installed OR NOT SAVEDBUILD OR SAVEDBUILD <= %s" % n["ORDER"]]),
         f"msi: launch conditions are {cond}")
    upgrade = {(r["VersionMin"], r["VersionMax"], int(r["Attributes"])) for r in rows(msi, "Upgrade")}
    need(upgrade == {("", n["TRIPLE"], 1), (n["TRIPLE"], n["TRIPLE"], 769), (n["TRIPLE"], "", 2)}, f"msi: upgrade table is {upgrade}")
    need({r["UpgradeCode"] for r in rows(msi, "Upgrade")} == {UPGRADE_CODE}, "msi: the upgrade table names another code")

    comps = {r["Component"]: r for r in rows(msi, "Component")}
    want = dict(COMPONENTS, Build="{%s}" % n["BUILDCOMPONENT"])
    need({k: v["ComponentId"] for k, v in comps.items()} == want, "msi: the component ids changed")
    need(all(int(c["Attributes"]) & 256 for c in comps.values()), "msi: a component is not 64-bit")
    need({k: v["Condition"] for k, v in comps.items() if v["Condition"]} == {"Server": "SERVER"}, "msi: component conditions changed")

    dirs = {r["Directory"]: (r["Directory_Parent"], r["DefaultDir"]) for r in rows(msi, "Directory")}
    need(dirs.get("INSTALLDIR") == ("ProgramFiles64Folder", "foxsync"), "msi: not installed in Program Files\\foxsync")

    reg = sorted((r["Root"], r["Key"].rstrip("\\"), r["Name"], r["Value"]) for r in rows(msi, "Registry"))
    need(reg == sorted([
        ("2", "Software\\foxsync", "ServerUrl", "[SERVER]"),
        ("2", "Software\\foxsync", "StartMenu", "1"),
        ("2", "Software\\foxsync", "Build-" + n["TRIPLE"], n["ORDER"]),
        ("2", "Software\\Classes\\foxsync", "", "URL:foxsync"),
        ("2", "Software\\Classes\\foxsync", "URL Protocol", ""),
        ("2", "Software\\Classes\\foxsync\\shell\\open\\command", "", '"[INSTALLDIR]foxsyncw.exe" link "%1"'),
    ]), f"msi: registry values are {reg}")

    search = {r["Property"]: r["Signature_"] for r in rows(msi, "AppSearch")}
    loc = {r["Signature_"]: (r["Root"], r["Key"], r["Name"], r["Type"]) for r in rows(msi, "RegLocator")}
    need({p: loc.get(s) for p, s in search.items()} == {
        "SAVEDSERVER": ("2", "Software\\foxsync", "ServerUrl", "18"),
        "SAVEDBUILD": ("2", "Software\\foxsync", "Build-" + n["TRIPLE"], "18"),
        "POLICYSERVER": ("2", "Software\\Policies\\foxsync", "ServerUrl", "18"),
        "USERPOLICYSERVER": ("1", "Software\\Policies\\foxsync", "ServerUrl", "18"),
    }, "msi: the registry searches are wrong (18 = the 64-bit view)")

    cuts = [(r["Directory_"], r["Name"], r["Target"], r["Arguments"]) for r in rows(msi, "Shortcut")]
    need(cuts == [("ProgramMenuFolder", "foxsync", "[INSTALLDIR]foxsyncw.exe", "")], f"msi: shortcuts are {cuts}")

    files = {r["FileName"]: r for r in rows(msi, "File")}
    need(sorted(files) == ["foxsync.system", "foxsyncw.exe"], f"msi: files are {sorted(files)}")
    need(files.get("foxsyncw.exe", {}).get("Version") == n["FILEVERSION"], "msi: the program has no file version (upgrades would keep the old one)")
    out = os.path.join(tmp, "msi")
    os.mkdir(out)
    run("msiextract", "-C", out, msi)
    found = {f: os.path.join(d, f) for d, _, names in os.walk(out) for f in names}
    need(sorted(found) == ["foxsync.system", "foxsyncw.exe"], f"msi: it unpacks to {sorted(found)}")
    need("foxsyncw.exe" in found and sha(found["foxsyncw.exe"]) == sha(program), "msi: the program in it is not the release file")


def check_user_msi(msi, programs, version, tmp):
    n = numbers(version)
    prop = {r["Property"]: r["Value"] for r in rows(msi, "Property")}
    need(prop.get("UpgradeCode") == USER_UPGRADE_CODE, f"user msi: upgrade code is {prop.get('UpgradeCode')}")
    need(prop.get("ProductName") == "foxsync" and prop.get("ProductVersion") == n["TRIPLE"], "user msi: name or version")
    need(prop.get("ProductCode") == "{%s}" % n["USERPRODUCTCODE"], "user msi: the product code is not the one of this version")
    need(prop.get("ALLUSERS", "") == "", "user msi: installs for all users")
    need(prop.get("REBOOT") == "ReallySuppress", "user msi: a restart is not suppressed")
    need(prop.get("MSIRESTARTMANAGERCONTROL") == "Disable", "user msi: a quiet install over a running older version gives up")
    need("SERVER" in prop.get("SecureCustomProperties", "").split(";") and "SERVER" not in prop, "user msi: SERVER")
    summary = run("msiinfo", "suminfo", msi)
    need("Template: x64;1033" in summary, "user msi: not a 64-bit package")
    # bit 8 of the word count: Windows asks for no administrator rights
    words = re.search(r"Number of words: (\d+)|Source: (\d+)", summary)
    need(bool(words) and int(words[1] or words[2]) & 8, "user msi: it may ask for administrator rights")

    # what runs: the installed program, and nothing from a temporary folder or a script
    actions = sorted((r["Action"], r["Type"], r["Source"], r["Target"]) for r in rows(msi, "CustomAction"))
    need(actions == [
        ("FindProgram", "51", "FOXSYNCPROGRAM", "[LocalAppDataFolder]foxsync\\foxsyncw.exe"),
        ("KeepServer", "51", "SERVER", "[SAVEDSERVER]"),
        ("OpenFoxsync", "210", "foxsyncw.exe", 'welcome "[OriginalDatabase]"'),
        ("Quit", "114", "FOXSYNCPROGRAM", "quit --for-install"),
        ("RemoveOwn", "3154", "foxsyncw.exe", "msi-remove"),
        ("RepairOwn", "210", "foxsyncw.exe", "repair"),
        ("Resume", "210", "foxsyncw.exe", "msi-resume"),
    ], f"user msi: custom actions are {actions}")
    seq = {r["Action"]: (int(r["Sequence"]), r["Condition"]) for r in rows(msi, "InstallExecuteSequence")}
    for name in ("Quit", "FindProgram"):
        need(seq.get(name, (1 << 30, ""))[0] < seq.get("InstallValidate", (0, ""))[0] and seq.get(name, (0, ""))[1] == "NOT UPGRADINGPRODUCTCODE",
             f"user msi: {name} comes after the check for files in use")
    need(seq.get("InstallInitialize", (1 << 30, ""))[0] < seq.get("RemoveOwn", (0, ""))[0] < seq.get("RemoveFiles", (0, ""))[0]
         and seq.get("RemoveOwn", (0, ""))[1] == 'REMOVE="ALL" AND NOT UPGRADINGPRODUCTCODE', "user msi: when foxsync is asked to tidy up")
    need(seq.get("Resume", (0, ""))[0] > seq.get("InstallFinalize", (1 << 30, ""))[0], "user msi: foxsync is started again before the install is done")
    need(not [r for r in rows(msi, "Binary")], "user msi: it carries a Binary stream (code that could run)")
    for t in ("ServiceInstall", "ServiceControl", "Environment", "IniFile"):
        need(not rows(msi, t), f"user msi: the table {t} is not empty")
    removed = [(r["Root"], r["Key"], r["Name"]) for r in rows(msi, "RemoveRegistry")]
    need(removed == [("1", "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\foxsync", "-")],
         f"user msi: what it removes from the registry is {removed}")

    cond = sorted(r["Condition"] for r in rows(msi, "LaunchCondition"))
    need(cond == sorted(["NOT WIX_DOWNGRADE_DETECTED", "Installed OR NOT NEWERFOXSYNC"]), f"user msi: launch conditions are {cond}")
    search = {r["Signature"]: (r["FileName"], r["MinVersion"]) for r in rows(msi, "Signature")}
    need(search.get("NewerProgram") == ("foxsyncw.exe", n["FILEVERSION"]), f"user msi: the search for a newer program is {search}")
    need(("NewerProgram", "[LocalAppDataFolder]foxsync") in [(r["Signature_"], r["Path"]) for r in rows(msi, "DrLocator")], "user msi: where it looks")

    comps = {r["Component"]: r for r in rows(msi, "Component")}
    need({k: v["ComponentId"] for k, v in comps.items()} == USER_COMPONENTS, "user msi: the component ids changed")
    dirs = {r["Directory"]: (r["Directory_Parent"], r["DefaultDir"]) for r in rows(msi, "Directory")}
    need(dirs.get("INSTALLDIR") == ("LocalAppDataFolder", "foxsync"), "user msi: not installed in the person's own folder")

    # only the person's own part of the registry, and no startup entry
    reg = rows(msi, "Registry")
    need(all(r["Root"] == "1" for r in reg), "user msi: it writes outside the person's own registry")
    need(not [r for r in reg if "CurrentVersion\\Run" in r["Key"]], "user msi: it registers a startup entry")
    link = [r["Value"] for r in reg if r["Key"].rstrip("\\") == "Software\\Classes\\foxsync\\shell\\open\\command"]
    need(link == ['"[INSTALLDIR]foxsyncw.exe" link "%1"'], f"user msi: the foxsync:// link is {link}")
    cuts = [(r["Directory_"], r["Name"], r["Target"], r["Arguments"]) for r in rows(msi, "Shortcut")]
    need(cuts == [("ProgramMenuFolder", "foxsync", "[INSTALLDIR]foxsyncw.exe", "")], f"user msi: shortcuts are {cuts}")

    files = {r["FileName"]: r for r in rows(msi, "File")}
    need(sorted(files) == ["foxsync.exe", "foxsync.installed", "foxsyncw.exe"], f"user msi: files are {sorted(files)}")
    out = os.path.join(tmp, "usermsi")
    os.mkdir(out)
    run("msiextract", "-C", out, msi)
    found = {f: os.path.join(d, f) for d, _, names in os.walk(out) for f in names}
    for name, program in programs.items():
        need(files.get(name, {}).get("Version") == n["FILEVERSION"], f"user msi: {name} has no file version")
        need(name in found and sha(found[name]) == sha(program), f"user msi: {name} is not the release file")


def check_deb(deb, arch, program, version, tmp):
    n = numbers(version)
    what = f"deb {arch}"
    ctl, root = os.path.join(tmp, arch + "-ctl"), os.path.join(tmp, arch + "-root")
    run("dpkg-deb", "-e", deb, ctl)
    run("dpkg-deb", "-x", deb, root)
    need(sorted(os.listdir(ctl)) == ["control", "md5sums"], f"{what}: control files are {sorted(os.listdir(ctl))} (no maintainer scripts)")
    text = open(os.path.join(ctl, "control")).read()
    field = dict(re.findall(r"^([A-Za-z-]+): (.*)$", text, re.M))
    for k, v in {"Package": "foxsync", "Version": n["DEBVERSION"], "Architecture": arch, "Depends": "ca-certificates",
                 "Recommends": "xdg-utils",
                 "Maintainer": "Leander Thormodsrud Andersen <support@andersen-it.no>"}.items():
        need(field.get(k) == v, f"{what}: {k} is {field.get(k)!r}, not {v!r}")
    need(not {"Pre-Depends", "Conflicts", "Replaces", "Essential"} & set(field), f"{what}: unexpected relations")

    listing = run("dpkg-deb", "-c", deb).splitlines()
    need(all(l.split()[1] == "root/root" for l in listing), f"{what}: a file does not belong to root")
    files, links = {}, {}
    for d, dirs, names in os.walk(root):
        for f in names + dirs:
            p = os.path.join(d, f)
            rel, st = os.path.relpath(p, root), os.lstat(p)
            if stat.S_ISLNK(st.st_mode):
                links[rel] = os.readlink(p)
            elif stat.S_ISREG(st.st_mode):
                files[rel] = stat.S_IMODE(st.st_mode)
    for l in listing:
        perm = l.split()[0]
        if perm[0] == "d":
            need(perm == "drwxr-xr-x", f"{what}: a folder has the mode {perm}")
    need(files == DEB_FILES, f"{what}: files or modes differ: {sorted(set(files.items()) ^ set(DEB_FILES.items()))}")
    need(links == {"usr/bin/foxsync": "../lib/foxsync/foxsync"}, f"{what}: links are {links}")
    if files == DEB_FILES:
        need(sha(os.path.join(root, "usr/lib/foxsync/foxsync")) == sha(program), f"{what}: the program in it is not the release file")
        sums = dict(reversed(l.split("  ", 1)) for l in open(os.path.join(ctl, "md5sums")).read().splitlines())
        real = {f: hashlib.md5(open(os.path.join(root, f), "rb").read()).hexdigest() for f in files}
        need(sums == real, f"{what}: md5sums do not match")
        app = open(os.path.join(root, "usr/share/applications/foxsync.desktop")).read()
        link = open(os.path.join(root, "usr/share/applications/foxsync-link.desktop")).read()
        need("\nExec=/usr/bin/foxsync gui\n" in app, f"{what}: the menu entry does not open the page")
        need("\nActions=repair;\n" in app and "[Desktop Action repair]\nName=Repair foxsync\nExec=/usr/bin/foxsync repair --window\n" in app, f"{what}: the menu entry has no Repair")
        for line in ("Exec=/usr/bin/foxsync link %u", "NoDisplay=true", "MimeType=x-scheme-handler/foxsync;"):
            need("\n" + line + "\n" in link, f"{what}: the link entry lacks {line}")
        if shutil.which("desktop-file-validate"):
            for f in ("foxsync.desktop", "foxsync-link.desktop"):
                r = subprocess.run(["desktop-file-validate", os.path.join(root, "usr/share/applications", f)], capture_output=True, text=True)
                need(r.returncode == 0, f"{what}: {f}: {r.stdout.strip()}")


def check_list(release, packages, version, pub, tmp):
    n = numbers(version)
    names = ([] if LINUX_ONLY else [f"foxsync-{version}.msi", f"foxsync-all-users-{version}.msi"]) + [f"foxsync_{version}_{a}.deb" for a in ARCHES]
    raw = open(os.path.join(packages, "installers.json"), "rb").read()
    sig = os.path.join(tmp, "sig.bin")
    open(sig, "wb").write(base64.b64decode(open(os.path.join(packages, "installers.json.sig")).read()))
    r = subprocess.run(["openssl", "pkeyutl", "-verify", "-rawin", "-pubin", "-inkey", pub, "-in",
                        os.path.join(packages, "installers.json"), "-sigfile", sig], capture_output=True)
    need(r.returncode == 0, "installers.json: the signature does not verify")
    m = json.loads(raw)
    need(len(raw) <= 64 << 10, "installers.json is too large for the server")
    need(m.get("kind") == "installers" and m.get("version") == version, "installers.json: kind or version is wrong")
    need(sorted(m.get("files", {})) == sorted(names), f"installers.json names {sorted(m.get('files', {}))}")
    for name, e in m.get("files", {}).items():
        p = os.path.join(packages, name)
        need(os.path.isfile(p) and e.get("sha256") == sha(p) and e.get("size") == os.path.getsize(p), f"installers.json: {name} does not match the file")
        code = n["PRODUCTCODE" if "-all-users-" in name else "USERPRODUCTCODE"]
        want = "{%s}" % code if name.endswith(".msi") else None
        need(e.get("product_code") == want, f"installers.json: product code of {name}")
    # released agents refuse a whole manifest with a name they do not know: none of these may ever be in one
    source = open(os.path.join(ROOT, "agent/internal/release/release.go")).read()
    known = re.compile(re.search(r"fileRE\s*=\s*regexp\.MustCompile\(`([^`]+)`\)", source)[1])
    need(not [x for x in names if known.match(x)], "an installer has a name an agent accepts in manifest.json")
    for manifest in (os.path.join(release, "manifest.json"), os.path.join(release, "..", "manifest.json")):
        if os.path.isfile(manifest):
            listed = json.load(open(manifest)).get("files", {})
            need(all(known.match(x) for x in listed), f"{manifest} names an installer: every computer would stop updating")
            need(not LINUX_ONLY or not any("windows" in x for x in listed), f"{manifest} of a Linux-only release names a Windows program")


LINUX_ONLY = os.environ.get("LINUX_ONLY") == "1"  # release.sh --linux-only: no MSI and no Windows programs


def main():
    if len(sys.argv) != 5:
        sys.exit(__doc__)
    release, packages, version, pub = sys.argv[1:]
    with tempfile.TemporaryDirectory() as tmp:
        for step in (
            *([] if LINUX_ONLY else [
                lambda: check_msi(os.path.join(packages, f"foxsync-all-users-{version}.msi"),
                                  os.path.join(release, "foxsyncw-windows-amd64.exe"), version, tmp),
                lambda: check_user_msi(os.path.join(packages, f"foxsync-{version}.msi"),
                                       {x: os.path.join(release, x.replace(".exe", "-windows-amd64.exe")) for x in ("foxsync.exe", "foxsyncw.exe")},
                                       version, tmp)]),
            *[lambda a=a, s=s: check_deb(os.path.join(packages, f"foxsync_{version}_{a}.deb"), a,
                                         os.path.join(release, "foxsync-linux-" + s), version, tmp) for a, s in ARCHES.items()],
            lambda: check_list(release, packages, version, pub, tmp),
        ):
            try:
                step()
            except (OSError, ValueError, KeyError, subprocess.CalledProcessError) as e:
                problems.append(f"cannot be read: {e}")
    for p in problems:
        print("check-installers: " + p, file=sys.stderr)
    sys.exit(1 if problems else 0)


if __name__ == "__main__":
    main()
