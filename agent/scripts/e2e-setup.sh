#!/usr/bin/env bash
# `foxsync setup` end to end (DESIGN section 102): the setup program of an older release installs the version the server
# wants into the person's own folder, registers it and opens the page; a second run repairs; a computer connected to
# another server is not changed; nothing is installed from a release that is not signed.
# A throwaway signing key and the scratch Worker, as in e2e-update.sh; the real key and home are never read.
#   FOXSYNC_E2E_DIR=<scratch> bash scripts/e2e-setup.sh
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-release-lib.sh"; RELD=$SCR
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
curl -fsS "$SERVER/policy" >/dev/null 2>&1 || { bash "$H/e2e-worker.sh" start || exit 1; OWN_WORKER=1; }
rm -rf "$SCR"; HOMEU=$SCR/machU; mkdir -p "$HOMEU" "$SCR/Downloads" "$SCR/dist"
BIN=$HOMEU/.local/bin/foxsync

# every program this run started lives in the scratch folder: exactly those are ended
ours() { local p e; for p in /proc/[0-9]*; do e=$(readlink "$p/exe" 2>/dev/null) || continue; case "$e" in "$SCR"/*) echo "${p#/proc/}";; esac; done; }
cleanup() {
  local p; for p in $(ours); do kill -TERM "$p" 2>/dev/null; done
  [ -n "${OWN_WORKER:-}" ] && bash "$H/e2e-worker.sh" stop
}
trap cleanup EXIT

openssl genpkey -algorithm ed25519 -out $SCR/sign.pem 2>/dev/null && chmod 600 $SCR/sign.pem && openssl pkey -in $SCR/sign.pem -pubout -out $SCR/pub.pem || { echo "openssl ed25519 failed"; exit 1; }
printf '{"Replace":{"%s":"%s"}}' "$AGENT/internal/release/pubkey.pem" "$SCR/pub.pem" > $SCR/overlay.json
build() { (cd "$AGENT" && CGO_ENABLED=0 go build -overlay $SCR/overlay.json -trimpath -ldflags "-X main.version=$1 -X main.commit=e2e" -o "$2" ./cmd/foxsync); }
# the file name a download would have; a loopback address cannot be in a name, so --server is given
SETUP=$SCR/Downloads/foxsync-setup-sync.example.org
build 0.1.0 $SETUP && build 0.1.1 $SCR/foxsync-0.1.1 || { echo "build failed"; exit 1; }
case $(uname -m) in x86_64) ARCH=amd64;; aarch64) ARCH=arm64;; *) ARCH=armv7;; esac
rel_worker || { echo "worker restart failed"; exit 1; }

publish() { # <version> <program>
  local d=$SCR/dist/$1; mkdir -p "$d"
  printf '{"version":"%s","files":{"foxsync-linux-%s":{"sha256":"%s","size":%s}},"published_at":"2026-12-03T00:00:00Z"}\n' "$1" $ARCH "$(sha256sum "$2" | cut -d' ' -f1)" "$(stat -c %s "$2")" > "$d/manifest.json"
  openssl pkeyutl -sign -rawin -inkey $SCR/sign.pem -in "$d/manifest.json" -out "$d/sig.bin" && openssl base64 -A -in "$d/sig.bin" > "$d/manifest.json.sig" && echo >> "$d/manifest.json.sig"
  node "$H/r2put.mjs" "$AGENT/../worker" "$FOXSYNC_E2E_WRANGLER_STATE" \
    agent/$1/foxsync-linux-$ARCH "$2" application/octet-stream \
    agent/manifest.json.sig "$d/manifest.json.sig" text/plain agent/manifest.json "$d/manifest.json" application/json \
    >$SCR/r2put.log 2>&1 || { echo "R2 upload failed"; cat $SCR/r2put.log; exit 1; }
}
publish 0.1.1 $SCR/foxsync-0.1.1
check "the scratch worker serves the signed manifest" bash -c "curl -fsS $SERVER/agent/manifest.json | grep -q '\"version\":\"0.1.1\"'"

setupU() { FOXSYNC_HOME=$HOMEU "$SETUP" setup "$@" </dev/null; }
ver() { "$BIN" version 2>/dev/null | awk '{print $2}'; }

echo "##### without --yes and without a terminal nothing happens"
setupU --server $SERVER > $SCR/ask.out 2>&1; RC=$?
check "it asks for --yes" bash -c "[ $RC = 2 ] && grep -q -- '--yes' $SCR/ask.out"
check "nothing was made" bash -c "[ ! -e $BIN ] && [ ! -e $HOMEU/.local/share/foxsync ] && [ ! -e $HOMEU/.config/foxsync ]"

echo "##### a first install"
setupU --server $SERVER --yes > $SCR/first.out 2>&1; RC=$?
cat $SCR/first.out | sc
check "setup succeeds" test $RC = 0
check "the installed program is the server's version, not the setup file's" test "$(ver)" = 0.1.1
check "it is the release file" cmp -s $BIN $SCR/foxsync-0.1.1
check "the application menu entry starts the installed program" grep -q "Exec=\"$BIN\" gui" $HOMEU/.local/share/applications/foxsync.desktop
check "the tray starts at sign-in" test -f $HOMEU/.config/autostart/foxsync-tray.desktop
check "the background sync is registered" bash -c "ls $HOMEU/.config/autostart/foxsync*.desktop $HOMEU/.config/systemd/user/foxsync*.service 2>/dev/null | grep -v tray"
check "the server is remembered" grep -q "\"server\": *\"$SERVER\"" $HOMEU/.config/foxsync/config.json
check "the page is running from the installed program" bash -c "[ \"\$(readlink /proc/\$(python3 -I -c \"import json;print(json.load(open('$HOMEU/.local/share/foxsync/ui-session.json'))['pid'])\")/exe)\" = $BIN ]"

echo "##### a second run repairs"
rm -f $HOMEU/.local/share/applications/foxsync.desktop; printf 'damaged' > $SCR/damaged; cp $SCR/damaged $BIN.new && mv -f $BIN.new $BIN; chmod 755 $BIN
setupU --server $SERVER --yes > $SCR/repair.out 2>&1; RC=$?
check "repair succeeds" test $RC = 0
check "the program is whole again" cmp -s $BIN $SCR/foxsync-0.1.1
check "the menu entry is back" test -f $HOMEU/.local/share/applications/foxsync.desktop

echo "##### a connected computer and another server"
export FOXSYNC_HOME=$HOMEU
FS=$BIN enroll_with_approval $HOMEU machine-U > $SCR/enroll.out 2>&1 || { cat $SCR/enroll.out; exit 1; }
unset FOXSYNC_HOME
cp $HOMEU/.config/foxsync/config.json $SCR/config.before
setupU --server https://other.example.org --yes > $SCR/other.out 2>&1; RC=$?
check "setup refuses another server" bash -c "[ $RC != 0 ] && grep -q 'Nothing was changed' $SCR/other.out"
check "the computer's settings are unchanged" cmp -s $SCR/config.before $HOMEU/.config/foxsync/config.json
setupU --yes > $SCR/own.out 2>&1; RC=$?
check "without --server it repairs from its own server" bash -c "[ $RC = 0 ] && grep -q '0.1.1 is installed' $SCR/own.out"

echo "##### a foxsync:// link only asks"
UI="$AGENT/../ui"; SHOTS=$SCR/shots; mkdir -p "$SHOTS"
page() { CONNECT_URL=$(grep -o 'http://127.0.0.1:[0-9]*/#c=.*' "$1" | head -1) CONNECT_CASE=$2 CONNECT_SERVER=$SERVER CONNECT_SHOTS=$SHOTS node "$UI/tests/connect-to.mjs"; }
entry=$HOMEU/.local/share/applications/foxsync-link.desktop
check "the link is registered for the installed program" bash -c "grep -qF 'Exec=\"$BIN\" link %u' $entry && grep -q '^x-scheme-handler/foxsync=foxsync-link.desktop' $HOMEU/.config/mimeapps.list"
cp $HOMEU/.config/foxsync/config.json $SCR/config.before
FOXSYNC_HOME=$HOMEU $BIN link foxsync://connect/other.example.org </dev/null > $SCR/link-other.out 2>&1
check "a link to another server says so and offers no change" page $SCR/link-other.out other
FOXSYNC_HOME=$HOMEU $BIN link 'foxsync://connect/evil.example.org" --unlink "' </dev/null > $SCR/link-bad.out 2>&1
check "a bad link says so without repeating it" page $SCR/link-bad.out bad
check "neither changed the computer's settings" cmp -s $SCR/config.before $HOMEU/.config/foxsync/config.json

echo "##### a computer-wide foxsync (the package's starter)"
mkdir -p $SCR/system $SCR/usrbin; cp "$SETUP" $SCR/system/foxsync; : > $SCR/system/foxsync.system; ln -s $SCR/system/foxsync $SCR/usrbin/foxsync
HOMES=$SCR/machS; mkdir -p $HOMES
starter() { FOXSYNC_HOME=$HOMES $SCR/usrbin/foxsync "$@" </dev/null; }
check "it syncs nothing by itself" bash -c "! FOXSYNC_HOME=$HOMES $SCR/usrbin/foxsync daemon </dev/null"
starter link foxsync://connect/sync.example.org > $SCR/starter-link.out 2>&1
check "a link asks to install, and Cancel installs nothing" page $SCR/starter-link.out cancel
check "...nothing" bash -c "[ ! -e $HOMES/.local/bin ] && [ ! -e $HOMES/.config/foxsync/config.json ]"
sleep 1
starter gui > $SCR/starter-gui.out 2>&1
check "opened from the menu it installs from the typed address" page $SCR/starter-gui.out install
check "the person has the server's version now" bash -c "[ \"\$($HOMES/.local/bin/foxsync version | awk '{print \$2}')\" = 0.1.1 ]"
check "the page is served by the person's own copy" bash -c "sleep 1; [ \"\$(readlink /proc/\$(python3 -I -c \"import json;print(json.load(open('$HOMES/.local/share/foxsync/ui-session.json'))['pid'])\")/exe)\" = $HOMES/.local/bin/foxsync ]"
starter update --check > $SCR/starter-update.out 2>&1
check "the starter hands over to the own copy" bash -c "grep -q 'server target: 0.1.1' $SCR/starter-update.out"
check "the starter itself was never replaced" cmp -s $SCR/system/foxsync "$SETUP"

echo "##### never an older version"
publish 0.1.0 "$SETUP"; sleep 31   # the Worker keeps the list of releases for 30 s
setupU --yes > $SCR/older.out 2>&1; RC=$?
check "a server with an older version changes no program" bash -c "[ $RC = 0 ] && [ \"$(ver)\" = 0.1.1 ]"

echo "##### a release that is not signed with the key"
HOMEV=$SCR/machV; mkdir -p $HOMEV
printf 'x' >> $SCR/dist/0.1.0/manifest.json
node "$H/r2put.mjs" "$AGENT/../worker" "$FOXSYNC_E2E_WRANGLER_STATE" agent/manifest.json $SCR/dist/0.1.0/manifest.json application/json >>$SCR/r2put.log 2>&1
sleep 31
FOXSYNC_HOME=$HOMEV "$SETUP" setup --server $SERVER --yes </dev/null > $SCR/bad.out 2>&1; RC=$?
check "setup fails" test $RC != 0
check "nothing is installed" bash -c "[ ! -e $HOMEV/.local/bin ]"
finish
