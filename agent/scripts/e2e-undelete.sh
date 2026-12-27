#!/usr/bin/env bash
# A deleted synced profile that is restored links itself again (DESIGN section 105): on two computers that unlinked
# their copy because of the deletion, with a change on one, on both and on none since. No conflict appears, both sides
# are kept, and it does not happen after "keep as a normal profile", after "move to the trash" or after a newer link.
# Only fake profile folders under the scratch home; no browser is ever started.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
py() { python3 -I -c "$@"; }
mappings_of() { py "import json;print(len(json.load(open('$1/.config/foxsync/config.json')).get('mappings') or []))"; }
on() { local h=$1; shift; FOXSYNC_HOME=$h $FS "$@"; }
web_delete() { app_api $ADMIN_EMAIL PATCH /app/api/profiles/$LID "{\"deleted\":$1}" >/dev/null; }
quiet() { FOXSYNC_HOME=$1 $FS conflicts 2>&1 | grep -qx 'no conflicts'; } # <home>: nothing is recorded there
settle() { for h in $HOMEA $HOMEB $HOMEA $HOMEB; do on $h sync >> $SCR/sync.out 2>&1; done; }
cycle() { # delete, both notice, <edit>, restore, both notice
  web_delete true || return 1
  on $HOMEA status >/dev/null 2>&1; on $HOMEB status >/dev/null 2>&1
  check "$1: both computers unlinked their copy" test "$(mappings_of $HOMEA)$(mappings_of $HOMEB)" = 00
  eval "$2"
  web_delete false || return 1
  on $HOMEA status >/dev/null 2>&1; on $HOMEB status >/dev/null 2>&1
  check "$1: both link it again by themselves" test "$(mappings_of $HOMEA)$(mappings_of $HOMEB)" = 11
  check "$1: the notices are closed" bash -c "FOXSYNC_HOME=$HOMEA $FS notices | grep -q 'no notices' && FOXSYNC_HOME=$HOMEB $FS notices | grep -q 'no notices'"
  settle
  check "$1: no conflict on A" quiet $HOMEA
  check "$1: no conflict on B" quiet $HOMEB
}
settle

echo "##### nothing changed on either computer"
SA=$(sha256sum < $PA/prefs.js); SB=$(sha256sum < $PB/prefs.js)
cycle "no change" true
check "no change: the settings are what they were" test "$(sha256sum < $PA/prefs.js)$(sha256sum < $PB/prefs.js)" = "$SA$SB"

echo "##### changed on one computer"
cycle "one side" "echo 'user_pref(\"test.only.a\", 1);' >> $PA/prefs.js"
check "one side: A keeps its change and B gets it" bash -c "grep -q test.only.a $PA/prefs.js && grep -q test.only.a $PB/prefs.js"

echo "##### changed on both computers, different things"
cycle "both sides" "echo 'user_pref(\"test.both.a\", 2);' >> $PA/prefs.js; echo 'user_pref(\"test.both.b\", 3);' >> $PB/prefs.js"
for p in $PA $PB; do check "both sides: $(basename $p) has both changes" bash -c "grep -q test.both.a $p/prefs.js && grep -q test.both.b $p/prefs.js"; done

echo "##### kept as a normal profile, moved to the trash, linked by hand meanwhile"
web_delete true; on $HOMEA status >/dev/null 2>&1; on $HOMEB status >/dev/null 2>&1
NID=$(on $HOMEA notices | sed -n 's/^NOTICE \([0-9a-f]*\): .*/\1/p' | head -1)
on $HOMEA notices --dismiss "$NID" >/dev/null
on $HOMEB link xyz789.default --new "Another" >/dev/null 2>&1
on $HOMEB link --unlink xyz789.default >/dev/null 2>&1
web_delete false; on $HOMEA status >/dev/null 2>&1; on $HOMEB status >/dev/null 2>&1
check "kept as a normal profile: A does not link it again" test "$(mappings_of $HOMEA)" = 0
check "a newer link of that browser profile: B does not link it again" test "$(mappings_of $HOMEB)" = 0
on $HOMEA link default-release --to $LID --merge >/dev/null 2>&1 || on $HOMEA link default-release --to $LID >/dev/null 2>&1
on $HOMEA sync >/dev/null 2>&1
web_delete true; on $HOMEA status >/dev/null 2>&1
on $HOMEA profile delete abc123.default-release --yes >/dev/null 2>&1
web_delete false; on $HOMEA status >/dev/null 2>&1
check "moved to the trash: it is not linked again" bash -c "[ $(mappings_of $HOMEA) = 0 ] && [ ! -e $PA ]"
finish
