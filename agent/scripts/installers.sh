#!/usr/bin/env bash
# Builds, checks and signs the installers of one release (DESIGN section 102.7).
#   bash agent/scripts/installers.sh <folder with the release programs> <version> <signing key> <public key>
# The folder is dist/agent/<version>: foxsync-linux-{amd64,arm64,armv7} and foxsyncw-windows-amd64.exe. Into the same
# folder go foxsync-<version>.msi, foxsync_<version>_{amd64,arm64,armhf}.deb, installers.json and installers.json.sig,
# and only when check-installers.py finds everything right. The key is always named: there is no default.
# The same input gives the same files. SOURCE_DATE_EPOCH sets their times (else the time of the last commit).
set -eu
H="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$H/../.." && pwd)"
PKG="$REPO/packaging"
die() { echo "installers: $*" >&2; exit 1; }
[ $# -eq 4 ] || die "usage: installers.sh <release folder> <version> <signing key> <public key>"
DIR="$(cd "$1" && pwd)" || die "no folder $1"
VERSION=$2 KEY=$3 PUB=$4
# LINUX_ONLY=1 (release.sh --linux-only): the .debs and their list, no MSI
LINUX_ONLY=${LINUX_ONLY:-0}; export LINUX_ONLY
TOOLS="dpkg-deb openssl python3 gzip"; [ "$LINUX_ONLY" = 1 ] || TOOLS="wixl msibuild msiinfo msiextract $TOOLS"
for t in $TOOLS; do
  command -v "$t" >/dev/null || die "$t is missing (apt install wixl msitools dpkg openssl)"
done
NUMBERS="$(python3 -I "$PKG/versions.py" "$VERSION")" || exit 1
eval "$NUMBERS"
PROGRAMS="foxsync-linux-amd64 foxsync-linux-arm64 foxsync-linux-armv7"; [ "$LINUX_ONLY" = 1 ] || PROGRAMS="$PROGRAMS foxsync-windows-amd64.exe foxsyncw-windows-amd64.exe"
for f in $PROGRAMS; do
  [ -s "$DIR/$f" ] || die "$DIR/$f is missing"
done
[ -s "$KEY" ] || die "signing key $KEY not found"
EPOCH="${SOURCE_DATE_EPOCH:-$(git -C "$REPO" log -1 --format=%ct 2>/dev/null || true)}"
case "$EPOCH" in ''|*[!0-9]*) die "set SOURCE_DATE_EPOCH: there is no commit to take the time from" ;; esac
export SOURCE_DATE_EPOCH="$EPOCH" TZ=UTC LC_ALL=C.UTF-8
umask 022
T="$(mktemp -d)"; trap 'rm -rf "$T"' EXIT
mkdir "$T/out" "$T/msi"
chmod g-s "$T" "$T/out" "$T/msi"
ICONS="$REPO/agent/internal/desktop/icons"

# --- Windows ---
MSI=""
if [ "$LINUX_ONLY" != 1 ]; then
cp "$DIR/foxsyncw-windows-amd64.exe" "$T/msi/foxsyncw.exe"
echo "installed for all users of this computer" > "$T/msi/foxsync.system"
python3 -I - "$T/msi/foxsync.ico" "$ICONS/foxsync-48.png" "$ICONS/foxsync-256.png" <<'PY'
import struct, sys
pngs = [open(p, "rb").read() for p in sys.argv[2:]]
head, body, at = struct.pack("<HHH", 0, 1, len(pngs)), b"", 6 + 16 * len(pngs)
for p in pngs:
    w, h = struct.unpack(">II", p[16:24])
    head += struct.pack("<BBBBHHII", w % 256, h % 256, 0, 0, 1, 32, len(p), at + len(body))
    body += p
open(sys.argv[1], "wb").write(head + body)
PY
touch -d "@$EPOCH" "$T/msi/"*
# two MSIs: the one the pages offer installs foxsync itself for one person; the one for all users of a computer (a
# starter) stays for administrators
MSI="foxsync-$VERSION.msi foxsync-all-users-$VERSION.msi"
mkdir "$T/user"
cp "$DIR/foxsyncw-windows-amd64.exe" "$T/user/foxsyncw.exe"
cp "$DIR/foxsync-windows-amd64.exe" "$T/user/foxsync.exe"
cp "$T/msi/foxsync.ico" "$T/user/"
echo "installed by the foxsync MSI: remove it in Windows Settings > Apps" > "$T/user/foxsync.installed"
touch -d "@$EPOCH" "$T/user/"*
wixl --ext ui -a x64 -D "Version=$VERSION" -D "Triple=$TRIPLE" -D "FileVersion=$FILEVERSION" \
  -D "ProductCode=$USERPRODUCTCODE" -D "Stage=$T/user" \
  -o "$T/out/foxsync-$VERSION.msi" "$PKG/windows/foxsync-user.wxs" > "$T/wixl.log" 2>&1 || { cat "$T/wixl.log" >&2; die "wixl failed"; }
python3 -I "$PKG/windows/finish-msi.py" "$T/out/foxsync-$VERSION.msi" "$ORDER" "$EPOCH" "$NEWERVERSION" || die "could not finish the MSI"
# wixl prints a harmless GLib warning for -a x64; anything that matters makes it exit with an error
wixl --ext ui -a x64 -D "Version=$VERSION" -D "Triple=$TRIPLE" -D "Order=$ORDER" -D "FileVersion=$FILEVERSION" \
  -D "ProductCode=$PRODUCTCODE" -D "BuildComponent=$BUILDCOMPONENT" -D "Stage=$T/msi" \
  -o "$T/out/foxsync-all-users-$VERSION.msi" "$PKG/windows/foxsync.wxs" > "$T/wixl.log" 2>&1 || { cat "$T/wixl.log" >&2; die "wixl failed"; }
python3 -I "$PKG/windows/finish-msi.py" "$T/out/foxsync-all-users-$VERSION.msi" "$ORDER" "$EPOCH" || die "could not finish the MSI"
fi

# --- Debian ---
DATE="$(date -u -R -d "@$EPOCH")"
for pair in amd64:amd64 arm64:arm64 armv7:armhf; do
  src=${pair%:*} arch=${pair#*:}
  root="$T/deb-$arch"
  mkdir -p "$root/DEBIAN" "$root/usr/lib/foxsync" "$root/usr/bin" "$root/usr/share/applications" "$root/usr/share/doc/foxsync"
  cp "$DIR/foxsync-linux-$src" "$root/usr/lib/foxsync/foxsync"
  echo "installed for all users of this computer" > "$root/usr/lib/foxsync/foxsync.system"
  ln -s ../lib/foxsync/foxsync "$root/usr/bin/foxsync"
  cp "$PKG/deb/foxsync.desktop" "$PKG/deb/foxsync-link.desktop" "$root/usr/share/applications/"
  for n in 48 128 256; do
    mkdir -p "$root/usr/share/icons/hicolor/${n}x$n/apps"
    cp "$ICONS/foxsync-$n.png" "$root/usr/share/icons/hicolor/${n}x$n/apps/foxsync.png"
  done
  mkdir -p "$root/usr/share/icons/hicolor/scalable/apps"
  cp "$ICONS/foxsync.svg" "$root/usr/share/icons/hicolor/scalable/apps/foxsync.svg"
  {
    cat "$REPO/NOTICE"; echo; cat "$REPO/LICENSE"
    for f in "$REPO"/third_party/*.txt; do printf '\n\n---- %s ----\n\n' "$(basename "$f")"; cat "$f"; done
  } > "$root/usr/share/doc/foxsync/copyright"
  printf 'foxsync (%s) stable; urgency=medium\n\n  * Release %s.\n\n -- Leander Thormodsrud Andersen <support@andersen-it.no>  %s\n' \
    "$DEBVERSION" "$VERSION" "$DATE" | gzip -9 -n > "$root/usr/share/doc/foxsync/changelog.gz"
  # the builder's umask and folder bits must not end up in the package
  find "$root" -type d -exec chmod u=rwx,go=rx,a-s {} +
  find "$root" -type f -exec chmod 0644 {} +
  chmod 0755 "$root/usr/lib/foxsync/foxsync"
  (cd "$root" && find usr -type f -print0 | sort -z | xargs -0 md5sum) > "$root/DEBIAN/md5sums"
  size=$(( ($(find "$root/usr" -type f -printf '%s+' )0 + 1023) / 1024 ))
  sed -e "s/@VERSION@/$DEBVERSION/" -e "s/@ARCH@/$arch/" -e "s/@SIZE@/$size/" "$PKG/deb/control.in" > "$root/DEBIAN/control"
  chmod 0644 "$root/DEBIAN/control" "$root/DEBIAN/md5sums"
  find "$root" -exec touch -h -d "@$EPOCH" {} +
  dpkg-deb --root-owner-group --threads-max=1 -Zxz --build "$root" "$T/out/foxsync_${VERSION}_$arch.deb" >/dev/null || die "dpkg-deb failed for $arch"
done

# --- the signed list ---
python3 -I - "$T/out" "$VERSION" "$PRODUCTCODE" "$USERPRODUCTCODE" <<'PY'
import hashlib, json, os, sys
out, version, product, user = sys.argv[1:]
files = {}
for name in sorted(os.listdir(out)):
    data = open(os.path.join(out, name), "rb").read()
    files[name] = {"sha256": hashlib.sha256(data).hexdigest(), "size": len(data)}
    if name.endswith(".msi"):
        files[name]["product_code"] = "{%s}" % (product if "-all-users-" in name else user)
with open(os.path.join(out, "installers.json"), "w") as f:
    f.write(json.dumps({"kind": "installers", "version": version, "files": files}, separators=(",", ":")) + "\n")
PY
openssl pkeyutl -sign -rawin -inkey "$KEY" -in "$T/out/installers.json" -out "$T/sig.bin" || die "signing failed"
openssl base64 -A -in "$T/sig.bin" > "$T/out/installers.json.sig"; echo >> "$T/out/installers.json.sig"

python3 -I "$H/check-installers.py" "$DIR" "$T/out" "$VERSION" "$PUB" || die "the installers are not as they should be; nothing was written"
rm -f "$DIR/installers.json" "$DIR/installers.json.sig"
# the list last: a list never names a file that is not there
for f in $MSI "foxsync_${VERSION}_amd64.deb" "foxsync_${VERSION}_arm64.deb" "foxsync_${VERSION}_armhf.deb" installers.json.sig installers.json; do
  cp "$T/out/$f" "$DIR/$f"
done
echo "built and signed the installers of $VERSION in $DIR"
