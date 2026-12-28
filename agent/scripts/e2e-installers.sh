#!/usr/bin/env bash
# Installers (DESIGN section 102): built from stand-in programs with a THROWAWAY key, read back, built a second time,
# spoiled on purpose so that the check must notice, and downloaded from a local Worker. Nothing is installed or run.
# Needs wixl and msitools.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-lib.sh"
source "$H/e2e-release-lib.sh"
REPO="$(cd "$H/../.." && pwd)"
cd /
rm -rf $SCR && mkdir -p $SCR && rel_init || exit 1
export SOURCE_DATE_EPOCH=1790000000
D=$RELD/dist/agent

# programs <folder> <size>: stand-ins for the release programs, large enough to travel in many pieces
programs() {
  mkdir -p "$1"
  for f in foxsync-linux-amd64 foxsync-linux-arm64 foxsync-linux-armv7 foxsync-windows-amd64.exe foxsyncw-windows-amd64.exe; do
    case $f in *.exe) printf 'MZ' ;; *) printf '\177ELF' ;; esac > "$1/$f"
    head -c "$2" /dev/urandom >> "$1/$f"
  done
}
make_installers() { bash "$H/installers.sh" "$D/$1" "$1" "$RELD/sign.pem" "$RELD/pub.pem"; }

V=0.13.0
programs $D/$V 3000000
check "installers are built, checked and signed" make_installers $V
check "they are all there" bash -c "cd $D/$V && ls foxsync-$V.msi foxsync-all-users-$V.msi foxsync_${V}_amd64.deb foxsync_${V}_arm64.deb foxsync_${V}_armhf.deb installers.json installers.json.sig"

echo "##### the same input gives the same files, whatever the builder's umask and folders"
mkdir -p $SCR/again $SCR/tmp2 && cp $D/$V/foxsync-linux-* $D/$V/*.exe $SCR/again/ && chmod 0700 $SCR/again/*
( umask 077; sleep 1; TMPDIR=$SCR/tmp2 bash "$H/installers.sh" $SCR/again $V $RELD/sign.pem $RELD/pub.pem ) >$SCR/again.log 2>&1
for f in foxsync-$V.msi foxsync-all-users-$V.msi foxsync_${V}_amd64.deb foxsync_${V}_arm64.deb foxsync_${V}_armhf.deb installers.json installers.json.sig; do
  check "identical: $f" cmp $D/$V/$f $SCR/again/$f
done
code() { msiinfo suminfo "$1" | grep 'Revision number'; }
cp -r $SCR/again $SCR/other && printf x >> $SCR/other/foxsyncw-windows-amd64.exe
bash "$H/installers.sh" $SCR/other $V $RELD/sign.pem $RELD/pub.pem >/dev/null 2>&1
check "another content has another package code" bash -c "[ -s $SCR/other/foxsync-$V.msi ] && [ '$(code $SCR/other/foxsync-$V.msi)' != '$(code $D/$V/foxsync-$V.msi)' ]"

echo "##### builds follow each other: newer upgrades, older is refused"
list=()
for v in 0.12.9 0.13.0-b.1 0.13.0-b.2 0.13.0-b.10 0.13.0 0.13.1-b.1 0.13.1 0.14.0 1.0.0; do
  if [ $v != $V ]; then programs $D/$v 100; make_installers $v >$SCR/build-$v.log 2>&1 || { bad "build $v"; cat $SCR/build-$v.log; }; fi
  list+=($D/$v/foxsync-all-users-$v.msi)
done
python3 -I "$H/installer-versions.py" "${list[@]}" > $SCR/pairs.log 2>&1; rc=$?; cat $SCR/pairs.log
[ $rc = 0 ] && ok "every pair of versions upgrades or is refused as it should" || bad "version order"
check "and the test itself says so when the order is wrong" bash -c "! python3 -I $H/installer-versions.py $D/0.13.0-b.2/foxsync-all-users-0.13.0-b.2.msi $D/0.13.0-b.1/foxsync-all-users-0.13.0-b.1.msi"
debv() { dpkg-deb -f "$D/$1/foxsync_${1}_amd64.deb" Version; }
prev=0.12.9; order=1
for v in 0.13.0-b.1 0.13.0-b.2 0.13.0-b.10 0.13.0 0.13.1-b.1 0.13.1; do
  dpkg --compare-versions "$(debv $prev)" lt "$(debv $v)" || { order=0; echo "$prev is not below $v for dpkg"; }
  prev=$v
done
[ $order = 1 ] && ok "dpkg orders the package versions the same way" || bad "dpkg version order"
for v in 0.13.0-rc.1 0.13 256.0.0 0.13.0-b.65535 0.13.0-dev; do
  check "no installers for version $v" bash -c "python3 -I $REPO/packaging/versions.py $v 2>&1 | grep -q '^versions: '"
done

echo "##### the check notices a spoiled file"
CHECK="python3 -I $H/check-installers.py"
check "the finished files pass" $CHECK $D/$V $D/$V $V $RELD/pub.pem
spoil_msi() { # <description> <word the check must say> <sql>
  rm -rf $SCR/bad && cp -r $D/$V $SCR/bad && msibuild $SCR/bad/foxsync-all-users-$V.msi -q "$3" || { bad "$1: could not spoil"; return; }
  if $CHECK $SCR/bad $SCR/bad $V $RELD/pub.pem >$SCR/bad.log 2>&1; then bad "$1 goes unnoticed"
  elif grep -q "$2" $SCR/bad.log; then ok "noticed: $1"; else bad "$1: another complaint"; cat $SCR/bad.log; fi
}
spoil_msi "SERVER not secure" "SERVER is not in SecureCustomProperties" "UPDATE \`Property\` SET \`Value\`='WIX_UPGRADE_DETECTED' WHERE \`Property\`='SecureCustomProperties'"
spoil_msi "a program that runs while installing" "custom actions" "INSERT INTO \`CustomAction\` (\`Action\`, \`Type\`, \`Source\`, \`Target\`) VALUES ('Run', 3090, 'foxsyncw.exe', 'x')"
spoil_msi "the program started while installing" "starts a program" "INSERT INTO \`InstallExecuteSequence\` (\`Action\`, \`Sequence\`) VALUES ('RepairOwn', 6000)"
spoil_msi "another start from the window" "the window starts" "INSERT INTO \`ControlEvent\` (\`Dialog_\`, \`Control_\`, \`Event\`, \`Argument\`, \`Condition\`, \`Ordering\`) VALUES ('FxWelcomeDlg', 'Install', 'DoAction', 'RepairOwn', '1', 9)"
spoil_msi "a Run key" "registry values" "INSERT INTO \`Registry\` (\`Registry\`, \`Root\`, \`Key\`, \`Name\`, \`Value\`, \`Component_\`) VALUES ('r', 2, 'Software\\Microsoft\\Windows\\CurrentVersion\\Run', 'foxsync', 'x', 'Menu')"
spoil_msi "another upgrade code" "upgrade code" "UPDATE \`Property\` SET \`Value\`='{11111111-1111-1111-1111-111111111111}' WHERE \`Property\`='UpgradeCode'"
spoil_msi "no downgrade condition" "launch conditions" "DELETE FROM \`LaunchCondition\`"
spoil_user() { # <description> <word the check must say> <sql>
  rm -rf $SCR/bad && cp -r $D/$V $SCR/bad && msibuild $SCR/bad/foxsync-$V.msi -q "$3" || { bad "$1: could not spoil"; return; }
  check "$1 is refused" bash -c "! $CHECK $SCR/bad $SCR/bad $V $RELD/pub.pem >$SCR/spoil.log 2>&1 && grep -q '$2' $SCR/spoil.log"
}
spoil_user "a startup entry from the installer" "startup entry" "INSERT INTO \`Registry\` (\`Registry\`, \`Root\`, \`Key\`, \`Name\`, \`Value\`, \`Component_\`) VALUES ('r', 1, 'Software\\Microsoft\\Windows\\CurrentVersion\\Run', 'foxsync', 'x', 'Menu')"
spoil_user "an installer that asks for an administrator" "installs for all users" "INSERT INTO \`Property\` (\`Property\`, \`Value\`) VALUES ('ALLUSERS', '1')"
spoil_user "a newer program that would be replaced" "launch conditions" "DELETE FROM \`LaunchCondition\` WHERE \`Condition\`='Installed OR NOT NEWERFOXSYNC'"
spoil_user "a program started while installing" "custom actions" "INSERT INTO \`CustomAction\` (\`Action\`, \`Type\`, \`Source\`, \`Target\`) VALUES ('Run', 3090, 'foxsyncw.exe', 'x')"
spoil_deb() { # <description> <word the check must say> <shell command run in the unpacked package>
  rm -rf $SCR/bad $SCR/unpacked && cp -r $D/$V $SCR/bad && dpkg-deb -R $SCR/bad/foxsync_${V}_amd64.deb $SCR/unpacked &&
    (cd $SCR/unpacked && sh -c "$3") && dpkg-deb --root-owner-group --build $SCR/unpacked $SCR/bad/foxsync_${V}_amd64.deb >/dev/null || { bad "$1: could not spoil"; return; }
  if $CHECK $SCR/bad $SCR/bad $V $RELD/pub.pem >$SCR/bad.log 2>&1; then bad "$1 goes unnoticed"
  elif grep -q "$2" $SCR/bad.log; then ok "noticed: $1"; else bad "$1: another complaint"; cat $SCR/bad.log; fi
}
spoil_deb "a maintainer script" "no maintainer scripts" "printf '#!/bin/sh\n' > DEBIAN/postinst && chmod 755 DEBIAN/postinst"
spoil_deb "another program" "not the release file" "printf x >> usr/lib/foxsync/foxsync"
spoil_deb "a service file" "files or modes differ" "mkdir -p usr/lib/systemd/user && touch usr/lib/systemd/user/foxsync.service"
spoil_deb "a set-user-id program" "files or modes differ" "chmod u+s usr/lib/foxsync/foxsync"
rm -rf $SCR/bad && cp -r $D/$V $SCR/bad && sed -i 's/"size":/"size":1/' $SCR/bad/installers.json
check "a changed installers.json is refused" bash -c "! $CHECK $SCR/bad $SCR/bad $V $RELD/pub.pem"

echo "##### the build itself stops, and writes nothing"
# a copy of the tree in which the MSI is not finished, as if wixl's silence about Secure had been believed
mkdir -p $SCR/tree/agent/internal $SCR/tree/agent/scripts && cp -r $REPO/packaging $REPO/third_party $REPO/NOTICE $REPO/LICENSE $SCR/tree/
cp -r $REPO/agent/internal/desktop $REPO/agent/internal/release $SCR/tree/agent/internal/
cp $H/installers.sh $H/check-installers.py $SCR/tree/agent/scripts/
sed -i 's/\["SERVER", \*secure\]/secure/' $SCR/tree/packaging/windows/finish-msi.py
programs $SCR/nothing 100
( bash $SCR/tree/agent/scripts/installers.sh $SCR/nothing $V $RELD/sign.pem $RELD/pub.pem ) >$SCR/tree.log 2>&1; rc=$?
check "the build fails when SERVER is not secure" bash -c "[ $rc != 0 ] && grep -q 'SERVER is not in SecureCustomProperties' $SCR/tree.log"
check "and leaves no installer behind" bash -c "! ls $SCR/nothing | grep -E 'msi|deb|installers'"
mkdir -p $SCR/tools && for t in bash python3 openssl git dirname; do ln -sf "$(command -v $t)" $SCR/tools/$t; done
check "without wixl it says what to install" bash -c "PATH=$SCR/tools bash $H/installers.sh $SCR/nothing $V $RELD/sign.pem $RELD/pub.pem 2>&1 | grep -q 'wixl is missing'"
check "without a key there is nothing to fall back on" bash -c "bash $H/installers.sh $SCR/nothing $V 2>&1 | grep -q '^installers: usage'"

echo "##### downloaded from a Worker"
rel_worker || { bad "worker"; finish; exit 1; }
# the pages of a person and of an administrator (ui/tests/install.mjs): first on a server without installers
UI="$REPO/ui"
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null) || { bad "cannot build the GUI"; finish; exit 1; }
ensure_account $ADMIN_EMAIL Admin >/dev/null || bad "no account"
pages() { INS_SERVER=$SERVER INS_SHOTS=$SCR/shots INS_VERSION=$V INS_PHASE=$1 node "$UI/tests/install.mjs"; }
pages none || bad "the pages of a server without installers"
sum() { sha256sum "$1" | cut -d' ' -f1; }
entry() { printf '"%s":{"sha256":"%s","size":%s}' "$1" "$(sum $D/$V/$1)" "$(stat -c %s $D/$V/$1)"; }
FILES=""
for f in foxsync-linux-amd64 foxsync-linux-arm64 foxsync-linux-armv7 foxsync-windows-amd64.exe foxsyncw-windows-amd64.exe; do FILES="${FILES:+$FILES,}$(entry $f)"; done
printf '{"version":"%s","files":{%s},"published_at":"2026-12-27T00:00:00Z"}\n' $V "$FILES" > $D/$V/manifest.json
openssl pkeyutl -sign -rawin -inkey $RELD/sign.pem -in $D/$V/manifest.json -out $RELD/sig.bin && openssl base64 -A -in $RELD/sig.bin > $D/$V/manifest.json.sig
puts=()
for f in foxsyncw-windows-amd64.exe foxsync-$V.msi foxsync-all-users-$V.msi foxsync_${V}_amd64.deb foxsync_${V}_arm64.deb foxsync_${V}_armhf.deb installers.json.sig installers.json manifest.json.sig manifest.json; do
  puts+=(agent/$V/$f $D/$V/$f application/octet-stream)
done
puts+=(agent/manifest.json.sig $D/$V/manifest.json.sig text/plain agent/manifest.json $D/$V/manifest.json application/json)
r2() { node "$H/r2put.mjs" "$REPO/worker" "$FOXSYNC_E2E_WRANGLER_STATE" "$@" >$SCR/r2put.log 2>&1; }
check "the release is in the bucket" r2 "${puts[@]}"
HOSTPART=${SERVER#*://}; EXE=foxsync-setup-${HOSTPART/:/_}.exe
mkdir -p $SCR/dl
get() { rm -f $SCR/dl/body $SCR/dl/head; curl -sS --max-time 60 -D $SCR/dl/head -o $SCR/dl/body "$@"; }
header() { grep -i "^$1:" $SCR/dl/head | cut -d' ' -f2- | tr -d '\r'; }
for pair in windows.exe:foxsyncw-windows-amd64.exe windows.msi:foxsync-$V.msi windows-all-users.msi:foxsync-all-users-$V.msi linux-amd64.deb:foxsync_${V}_amd64.deb linux-arm64.deb:foxsync_${V}_arm64.deb linux-armhf.deb:foxsync_${V}_armhf.deb; do
  route=${pair%:*} file=${pair#*:}
  name=$file; [ $route = windows.exe ] && name=$EXE; [ $route = windows.msi ] && name=${EXE%.exe}.msi
  for pass in first second; do
    check "$route, $pass time: the file, whole" bash -c "curl -sSf --max-time 60 -o $SCR/dl/$route $SERVER/agent/setup/$route && cmp $SCR/dl/$route $D/$V/$file"
  done
  get -I $SERVER/agent/setup/$route
  check "$route: HEAD names it $name, with its length" test "$(header content-disposition)|$(header content-length)" = "attachment; filename=\"$name\"|$(stat -c %s $D/$V/$file)"
  get $SERVER/agent/setup/$route
  check "$route: a download says its length too" test "$(header content-length)" = "$(stat -c %s $D/$V/$file)"
done
get -r 5-9 $SERVER/agent/setup/windows.msi
check "a range request gets the whole file" bash -c "head -1 $SCR/dl/head | grep -q ' 200' && cmp $SCR/dl/body $D/$V/foxsync-$V.msi"
get $SERVER/agent/setup/info.json
check "info.json has the version, the names and the sums" python3 -I -c "
import json
i = json.load(open('$SCR/dl/body'))
assert i['version'] == '$V' and i['files']['windows.exe']['name'] == '$EXE'
assert i['files']['windows.msi']['sha256'] == '$(sum $D/$V/foxsync-$V.msi)' and i['files']['windows.msi']['product_code'].startswith('{')"
pages all || bad "the pages of a server with installers"
if [ -n "${FOXSYNC_E2E_SHOTS:-}" ]; then mkdir -p "$FOXSYNC_E2E_SHOTS" && cp $SCR/shots/*.png "$FOXSYNC_E2E_SHOTS"/; fi
cp $D/$V/foxsync-$V.msi $SCR/tampered.msi && printf 'X' | dd of=$SCR/tampered.msi bs=1 seek=4000 conv=notrunc status=none
check "a changed byte goes into the bucket" r2 agent/$V/foxsync-$V.msi $SCR/tampered.msi application/octet-stream
get $SERVER/agent/setup/windows.msi; rc=$?
check "the download of a changed file breaks off (curl says so)" bash -c "[ $rc != 0 ] && [ \$(stat -c %s $SCR/dl/body 2>/dev/null || echo 0) -lt $(stat -c %s $SCR/tampered.msi) ]"
check "and the Worker logs it" grep -q installer_damaged $FOXSYNC_E2E_DIR/wrangler.log
echo "##### the .deb with the real program: a starter, the link and the handover (DESIGN section 102.4)"
case $(uname -m) in x86_64) deb=amd64 rel=amd64;; aarch64) deb=arm64 rel=arm64;; *) deb=armhf rel=armv7;; esac
programs $SCR/real 100 && cp "$FS" $SCR/real/foxsync-linux-$rel
check "installers of the real program" bash "$H/installers.sh" $SCR/real $V $RELD/sign.pem $RELD/pub.pem
X=$SCR/unpacked-real HOMEP=$SCR/person; mkdir -p $X $HOMEP
dpkg-deb -x $SCR/real/foxsync_${V}_$deb.deb $X
starter() { FOXSYNC_HOME=$HOMEP timeout 30 $X/usr/bin/foxsync "$@" </dev/null 2>&1; }
exec_of() { sed -n 's/^Exec=\/usr\/bin\/foxsync \(.*\)$/\1/p' $X/usr/share/applications/$1 | head -1; } # the entry's own, not an action's
check "the program knows it is a starter: it does nothing but offer to install" bash -c "FOXSYNC_HOME=$HOMEP $X/usr/bin/foxsync $(exec_of foxsync.desktop | sed 's/gui/sync/') </dev/null 2>&1 | grep -q 'not installed for your account'"
check "and made nothing by saying so" bash -c "[ ! -e $HOMEP/.local/bin ] && [ ! -e $HOMEP/.config/foxsync/config.json ]"
starter $(exec_of foxsync-link.desktop | sed 's/%u/foxsync:\/\/connect\/sync.example.org/') > $SCR/link.out
check "the packaged link entry's command opens the question" grep -q 'http://127.0.0.1:[0-9]*/#c=' $SCR/link.out
PID=$(python3 -I -c "import json;print(json.load(open('$HOMEP/.local/share/foxsync/ui-session.json'))['pid'])" 2>/dev/null)
check "served by the starter itself, which saved no address" bash -c "[ \"\$(readlink /proc/$PID/exe)\" = $X/usr/lib/foxsync/foxsync ] && ! grep -qs sync.example.org $HOMEP/.config/foxsync/config.json"
case "$(readlink /proc/$PID/exe 2>/dev/null)" in "$SCR"/*) kill -TERM $PID ;; esac
mkdir -p $HOMEP/.local/bin && printf '#!/bin/sh\necho "own $*"\n' > $HOMEP/.local/bin/foxsync && chmod 755 $HOMEP/.local/bin/foxsync
check "with an own copy, the menu entry goes to it" test "$(starter $(exec_of foxsync.desktop))" = "own gui"
check "so does the link" test "$(starter link foxsync://connect/sync.example.org)" = "own link foxsync://connect/sync.example.org"
# the released 0.12 only prints its help when started without a command (the Windows Start menu entry starts it so)
if git -C "$REPO" rev-parse -q --verify v0.12.0-b.7 >/dev/null; then
  mkdir -p $SCR/b7 && git -C "$REPO" archive v0.12.0-b.7 agent | tar -x -C $SCR/b7
  rm -f $HOMEP/.local/bin/foxsync   # go build does not write over a script
  check "the released 0.12.0-b.7 builds" rel_build 0.12.0-b.7 $HOMEP/.local/bin/foxsync $SCR/b7/agent
  starter >$SCR/b7.out
  check "started without a command, the starter opens the window of an own 0.12.0-b.7" grep -q 'http://127.0.0.1:[0-9]*/#c=' $SCR/b7.out
  PID=$(python3 -I -c "import json;print(json.load(open('$HOMEP/.local/share/foxsync/ui-session.json'))['pid'])" 2>/dev/null)
  case "$(readlink /proc/$PID/exe 2>/dev/null)" in "$SCR"/*) kill -TERM $PID ;; esac
else
  echo "  NOTE: no tag v0.12.0-b.7 here, not tried with the released program"
fi
check "version stays the starter's" bash -c "FOXSYNC_HOME=$HOMEP $X/usr/bin/foxsync version | grep -q '^foxsync '"

echo "##### the MSI test for a Windows computer (not run here)"
check "its steps and guards, against a pretend Windows" python3 -I $H/windows/msi_test.py
check "it prepares from two releases" bash -c "python3 -I $H/check-windows-msi.py --dry-run $D/0.13.0-b.1 $D/0.13.0-b.2 $D/0.13.0 | grep -q '\"build\": \"65535\"'"
check "and wants the newer one second" bash -c "python3 -I $H/check-windows-msi.py --dry-run $D/0.13.0 $D/0.13.0-b.2 2>&1 | grep -q 'is not newer'"
finish
