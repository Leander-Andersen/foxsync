#!/usr/bin/env bash
# Repair and Remove with the Linux package (DESIGN section 114), with the real program and a local Worker: the program
# of the .deb (a starter) looks after the person's own foxsync, which is broken here one point after the other.
# The package's files are laid out in scratch by hand (e2e-installers checks the package itself).
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-debrepair.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
REPO="$(cd "$H/../.." && pwd)"
UI="$REPO/ui"
source "$H/e2e-release-lib.sh"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=$FOXSYNC_E2E_DIR/wstate
export XDG_DATA_HOME= XDG_CONFIG_HOME= FOXSYNC_NO_BROWSER=1
cd /
bash "$H/e2e-worker.sh" start >/dev/null || exit 1
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin ${FOXSYNC_E2E_DIR}/shots
FS=$SCR/bin/foxsync
X=$SCR/pkg; ST=$X/usr/bin/foxsync; OWN=$HOMEA/.local/bin/foxsync; HOMEN=$SCR/newperson
# only processes of programs in the scratch folder
stop_scratch() { for f in $HOMEA $HOMEN; do
  for p in $(cat $f/.local/share/foxsync/daemon.pid 2>/dev/null) $(python3 -I -c "import json;print(json.load(open('$f/.local/share/foxsync/ui-session.json'))['pid'])" 2>/dev/null); do
    case "$(readlink /proc/$p/exe 2>/dev/null)" in "$SCR"/*) kill -TERM $p ;; esac
  done; done; }
trap 'stop_scratch; bash "$H/e2e-worker.sh" stop >/dev/null' EXIT
rel_init && rel_build 0.2.0 $FS && rel_publish 0.2.0 $FS 0.1.5 1 && rel_worker || { echo "release setup failed"; exit 1; }
export FOXSYNC_E2E_EXTRA_VARS="--var RELEASE_PUBKEY:$(grep -v '^-----' "$RELD/pub.pem" | tr -d '\n') --var POLICY_SIG:$(rel_policy_sig)"
two_machines || { echo "setup failed"; exit 1; }
export FOXSYNC_HOME=$HOMEA

mkdir -p $X/usr/lib/foxsync $X/usr/bin $X/usr/share/applications $HOMEA/.local/bin $HOMEN
cp $FS $X/usr/lib/foxsync/foxsync; : > $X/usr/lib/foxsync/foxsync.system
ln -s ../lib/foxsync/foxsync $ST
cp $REPO/packaging/deb/foxsync.desktop $REPO/packaging/deb/foxsync-link.desktop $X/usr/share/applications/
cp $FS $OWN
export PATH=$HOMEA/.local/bin:$PATH
menu_exec() { sed -n '/^\[Desktop Action repair\]/,$s/^Exec=\/usr\/bin\/foxsync //p' $X/usr/share/applications/foxsync.desktop; }
repair() { timeout 120 $ST repair </dev/null >$SCR/repair.out 2>&1; rc=$?; }
says() { grep -q "^$1: $2\. " $SCR/repair.out; }
point() { # "what" name result exit-status
  if says "$2" "$3" && [ $rc = $4 ]; then ok "$1"; else bad "$1 (status $rc)"; cat $SCR/repair.out; fi; }
keep() { (cd $HOMEA && find .config/foxsync .local/share/foxsync .mozilla -type f \( -name 'config.json' -o -name '*cred*' -o -name '*key*' -o -name 'device*' -o -path '.mozilla/*' \) 2>/dev/null | sort | xargs sha256sum); }

echo "##### a foxsync that was never started in the background"
keep > $SCR/kept.before
check "there is something to leave alone" test -s $SCR/kept.before
repair
point "program: the released file" Program fine 0
point "background sync: put back and started" "Background sync" fixed 0
point "the menu entries are put back" "Menu entry" fixed 0
point "settings can be read" Settings fine 0
point "the command is found" Command fine 0
check "the background sync runs" wait_for 20 bash -c "FOXSYNC_HOME=$HOMEA $OWN status | grep -q 'foxsync on this computer works'"
repair
for n in Program "Background sync" "Menu entry"; do point "nothing to do the second time: $n" "$n" fine 0; done

echo "##### the program"
rm $OWN; repair
point "missing: fetched again" Program fixed 0
check "and it is the released file" cmp $OWN $FS
printf damaged >> $OWN; repair
point "changed (it still starts): replaced" Program fixed 0
check "and it is the released file again" cmp $OWN $FS
echo nonsense > $OWN; repair
point "not a program at all: replaced" Program fixed 0
check "and it is the released file again" cmp $OWN $FS
chmod 644 $OWN; repair
point "not allowed to run: put right" Program fixed 0
check "it may be run" test -x $OWN

echo "##### the menu entry, the command and the background sync"
rm $HOMEA/.local/share/applications/foxsync-link.desktop; repair
point "the link entry removed: back" "Menu entry" fixed 0
check "it is there" test -f $HOMEA/.local/share/applications/foxsync-link.desktop
mv $X/usr/share/applications/foxsync.desktop $SCR/entry.away; repair
point "the package's entry removed: said, not repaired" "Menu entry" failed 2
mv $SCR/entry.away $X/usr/share/applications/foxsync.desktop
PATH=/usr/bin:/bin timeout 120 $ST repair </dev/null >$SCR/repair.out 2>&1; rc=$?
if command -v foxsync >/dev/null && ! env PATH=/usr/bin:/bin bash -c 'command -v foxsync' >/dev/null; then point "not in PATH: said" Command failed 2; fi
kill_daemon() { p=$(cat $HOMEA/.local/share/foxsync/daemon.pid); case "$(readlink /proc/$p/exe)" in "$SCR"/*) kill -TERM $p ;; esac; wait_for 20 bash -c "! kill -0 $p 2>/dev/null"; }
kill_daemon; repair
point "the background sync stopped: started" "Background sync" fixed 0
kill_daemon
rm -f $HOMEA/.config/systemd/user/foxsync.service $HOMEA/.config/autostart/foxsync.desktop; repair
point "the start at sign-in removed: back" "Background sync" fixed 0
check "it is there" bash -c "ls $HOMEA/.config/systemd/user/foxsync.service $HOMEA/.config/autostart/foxsync.desktop 2>/dev/null | grep -q ."
keep > $SCR/kept.after
check "settings, keys, enrolment and the browser profile are as before" cmp $SCR/kept.before $SCR/kept.after

echo "##### settings that cannot be read"
CFG=$HOMEA/.config/foxsync/config.json; cp $CFG $SCR/config.good; echo '{' > $CFG; repair
point "said, and the rest is still looked at" Settings failed 2
check "they are not changed" test "$(cat $CFG)" = "{"
cp $SCR/config.good $CFG

echo "##### the menu action, the person's own command, and no display"
env -u DISPLAY -u WAYLAND_DISPLAY timeout 120 $ST $(menu_exec) </dev/null >$SCR/repair.out 2>&1; rc=$?
point "the menu entry's Repair without a window: text" Program fine 0
timeout 120 $OWN repair </dev/null >$SCR/repair.out 2>&1; rc=$?
point "foxsync repair of the person's own program does the same" Program fine 0

echo "##### without a network"
bash "$H/e2e-worker.sh" stop >/dev/null
repair
point "a program that starts: could not be compared" Program failed 2
check "said plainly" grep -q "starts (version 0.2.0), but it could not be compared" $SCR/repair.out
mv $OWN $SCR/own.away; rm $HOMEA/.local/share/applications/foxsync-link.desktop; repair
point "missing: could not be fetched" Program failed 2
point "what can be repaired is" "Menu entry" fine 2
mv $SCR/own.away $OWN
rel_worker || bad "the server again"

echo "##### the page"
export DEB_STARTER=$ST DEB_FS=$FS DEB_HOME=$HOMEA DEB_NEW=$HOMEN DEB_SERVER=$SERVER DEB_SHOTS=${FOXSYNC_E2E_DIR}/shots
[ -f "$UI/dist/index.html" ] || (cd "$UI" && npm run build >/dev/null)
node "$UI/tests/debrepair.mjs"; rc=$?
[ $rc -eq 0 ] && ok "pages" || bad "pages"
finish
