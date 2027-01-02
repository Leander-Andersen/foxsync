#!/usr/bin/env python3
"""What wixl cannot do, done to the finished MSI (DESIGN section 102.3). Used by agent/scripts/installers.sh.

  python3 -I finish-msi.py <file.msi> <build order> <unix time>                     the MSI for all users
  python3 -I finish-msi.py <file.msi> <build order> <unix time> <file version>     the MSI for one person (section 120):
     also refuses to go over a program newer than <file version> (one that updated itself)

1. SERVER into SecureCustomProperties: wixl ignores Secure="yes", and without it the address is lost when an ordinary
   person installs with an administrator's password.
2. A launch condition that refuses an older build of the same x.y.z (Windows Installer sees them as the same version).
3. The old version is removed after the new one is in place, so no file goes missing in an upgrade.
4. What `wixl --ext ui` adds although nothing uses it goes away again: its pictures (Binary streams) and its own
   cancel question. KeepServer is put back right after the registry search: the window reads SERVER.
5. The same input gives the same file: the package code comes from the content, the times from <unix time>.
"""
import hashlib, os, struct, subprocess, sys, tempfile, uuid

END = 0xFFFFFFFE


def msi(*args):
    subprocess.run(["msibuild", *args], check=True)


def query(path, sql):
    msi(path, "-q", sql)


def prop(path, name):
    out = subprocess.run(["msiinfo", "export", path, "Property"], check=True, capture_output=True, text=True).stdout
    for line in out.splitlines()[3:]:
        k, _, v = line.partition("\t")
        if k == name:
            return v
    return ""


def rows(path, table):
    """The first column of every row."""
    with tempfile.TemporaryDirectory() as tmp:   # msiinfo writes the streams of a table into the current folder
        out = subprocess.run(["msiinfo", "export", os.path.abspath(path), table], check=True, capture_output=True,
                             text=True, cwd=tmp).stdout
    return [line.split("\t")[0] for line in out.splitlines()[3:]]


def summary_times(data):
    """File offsets of the 8 bytes of every time in the summary information stream of an OLE compound file."""
    u16 = lambda o: struct.unpack_from("<H", data, o)[0]
    u32 = lambda o: struct.unpack_from("<I", data, o)[0]
    size, mini, cutoff = 1 << u16(0x1E), 1 << u16(0x20), u32(0x38)
    sector = lambda n: (n + 1) * size
    difat = [u32(0x4C + 4 * i) for i in range(109)]
    nxt = u32(0x44)
    while nxt < END - 1:
        difat += [u32(sector(nxt) + 4 * i) for i in range(size // 4 - 1)]
        nxt = u32(sector(nxt) + size - 4)
    fat = [u32(sector(s) + 4 * i) for s in difat[: u32(0x2C)] for i in range(size // 4)]

    def chain(start, table):
        out = []
        while start != END:
            out.append(start)
            start = table[start]
            if len(out) > len(table):
                raise ValueError("broken chain")
        return out

    entries = [sector(s) + 128 * i for s in chain(u32(0x30), fat) for i in range(size // 128)]
    name = lambda e: data[e : e + max(u16(e + 64) - 2, 0)].decode("utf-16-le", "replace")
    stream = next(e for e in entries if name(e) == "\x05SummaryInformation")
    start, length = u32(stream + 116), u32(stream + 120)
    if length < cutoff:  # in the mini stream, which is the root entry's content
        minifat = [u32(sector(s) + 4 * i) for s in chain(u32(0x3C), fat) for i in range(size // 4)]
        root = chain(u32(entries[0] + 116), fat)
        where = []
        for m in chain(start, minifat):
            at = m * mini
            base = sector(root[at // size]) + at % size
            where += range(base, base + mini)
    else:
        where = [o for s in chain(start, fat) for o in range(sector(s), sector(s) + size)]
    where = where[:length]
    s = bytes(data[o] for o in where)
    section = struct.unpack_from("<I", s, 44)[0]
    found = []
    for i in range(struct.unpack_from("<I", s, section + 4)[0]):
        at = section + struct.unpack_from("<I", s, section + 8 + 8 * i + 4)[0]
        if struct.unpack_from("<I", s, at)[0] == 0x40:  # VT_FILETIME
            found.append([where[at + 4 + k] for k in range(8)])
    return found


def set_times(path, epoch):
    data = bytearray(open(path, "rb").read())
    times = summary_times(data)
    if len(times) < 2:
        raise ValueError("the summary information has no creation and save time")
    for offsets in times:
        for o, b in zip(offsets, struct.pack("<Q", (epoch + 11644473600) * 10_000_000)):
            data[o] = b
    open(path, "wb").write(data)
    return data


def newer_file(path, version):
    """The documented search for a file by its version (tables DrLocator, Signature, AppSearch): NEWERFOXSYNC is set when
    the program in the person's folder is newer than <version> (measured on Windows: MinVersion does not match a file of
    exactly that version). wixl cannot write these tables."""
    for table, columns in (("Signature", "`Signature` CHAR(72) NOT NULL, `FileName` CHAR(255) NOT NULL, `MinVersion` CHAR(20), "
                            "`MaxVersion` CHAR(20), `MinSize` LONG, `MaxSize` LONG, `MinDate` LONG, `MaxDate` LONG, "
                            "`Languages` CHAR(255) PRIMARY KEY `Signature`"),
                           ("DrLocator", "`Signature_` CHAR(72) NOT NULL, `Parent` CHAR(72), `Path` CHAR(255), `Depth` SHORT "
                            "PRIMARY KEY `Signature_`, `Parent`, `Path`")):
        if not has_table(path, table):
            query(path, "CREATE TABLE `%s` (%s)" % (table, columns))
    # an install by the older script or setup program wrote its own Settings > Apps entry: one entry, the MSI's
    if not has_table(path, "RemoveRegistry"):
        query(path, "CREATE TABLE `RemoveRegistry` (`RemoveRegistry` CHAR(72) NOT NULL, `Root` SHORT NOT NULL, `Key` CHAR(255) "
                    "NOT NULL LOCALIZABLE, `Name` CHAR(255) LOCALIZABLE, `Component_` CHAR(72) NOT NULL PRIMARY KEY `RemoveRegistry`)")
    query(path, "INSERT INTO `RemoveRegistry` (`RemoveRegistry`, `Root`, `Key`, `Name`, `Component_`) VALUES "
                "('OldEntry', 1, 'Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\foxsync', '-', 'Program')")
    if not rows(path, "InstallExecuteSequence").count("RemoveRegistryValues"):
        query(path, "INSERT INTO `InstallExecuteSequence` (`Action`, `Sequence`) VALUES ('RemoveRegistryValues', 2600)")
    query(path, "INSERT INTO `Signature` (`Signature`, `FileName`, `MinVersion`) VALUES ('NewerProgram', 'foxsyncw.exe', '%s')" % version)
    query(path, "INSERT INTO `DrLocator` (`Signature_`, `Parent`, `Path`, `Depth`) VALUES ('NewerProgram', '', '[LocalAppDataFolder]foxsync', 0)")
    query(path, "INSERT INTO `AppSearch` (`Property`, `Signature_`) VALUES ('NEWERFOXSYNC', 'NewerProgram')")
    query(path, "INSERT INTO `LaunchCondition` (`Condition`, `Description`) VALUES "
                "('Installed OR NOT NEWERFOXSYNC', 'A newer foxsync is already installed.')")


def has_table(path, table):
    out = subprocess.run(["msiinfo", "tables", path], check=True, capture_output=True, text=True).stdout
    return table in out.split()


def main():
    path, order, epoch = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
    secure = [p for p in prop(path, "SecureCustomProperties").split(";") if p and p != "SERVER"]
    query(path, "UPDATE `Property` SET `Value`='%s' WHERE `Property`='SecureCustomProperties'" % ";".join(["SERVER", *secure]))
    if len(sys.argv) > 4:
        newer_file(path, sys.argv[4])
        # wixl puts a custom action named by After/Before somewhere else from one build to the next: fixed places
        for action, condition, at in (("FindProgram", "NOT UPGRADINGPRODUCTCODE", 1398), ("Quit", "NOT UPGRADINGPRODUCTCODE", 1399),
                                      ("RemoveOwn", 'REMOVE="ALL" AND NOT UPGRADINGPRODUCTCODE', 3400),
                                      ("Resume", 'NOT REMOVE="ALL" AND NOT UPGRADINGPRODUCTCODE', 6602)):
            query(path, "INSERT INTO `InstallExecuteSequence` (`Action`, `Condition`, `Sequence`) VALUES ('%s', '%s', %d)"
                  % (action, condition, at))
    else:
        query(path, "INSERT INTO `LaunchCondition` (`Condition`, `Description`) VALUES "
                    "('Installed OR NOT SAVEDBUILD OR SAVEDBUILD <= %d', 'A newer foxsync is already installed.')" % order)
    query(path, "UPDATE `InstallExecuteSequence` SET `Sequence`=6601 WHERE `Action`='RemoveExistingProducts'")
    query(path, "UPDATE `InstallUISequence` SET `Sequence`=51 WHERE `Action`='KeepServer'")
    for name in rows(path, "Binary"):
        query(path, "DELETE FROM `Binary` WHERE `Name`='%s'" % name)
    for table, column in (("ControlCondition", "Dialog_"), ("ControlEvent", "Dialog_"), ("EventMapping", "Dialog_"),
                          ("Control", "Dialog_"), ("Dialog", "Dialog")):
        query(path, "DELETE FROM `%s` WHERE `%s`='CancelDlg'" % (table, column))
    stamp = lambda code: msi(path, "-s", "foxsync", "foxsync", "x64;1033", "{%s}" % code)
    stamp(str(uuid.UUID(int=0)))
    digest = hashlib.sha256(set_times(path, epoch)).hexdigest()
    stamp(str(uuid.uuid5(uuid.NAMESPACE_URL, "foxsync-package:" + digest)).upper())
    set_times(path, epoch)


if __name__ == "__main__":
    main()
