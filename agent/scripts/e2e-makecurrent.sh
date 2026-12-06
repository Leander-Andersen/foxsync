#!/usr/bin/env bash
# A web restore (the server moves a layer's head back to an older snapshot) is refused by every device as a rollback.
# The way out is device-side: `use-local` makes this computer's copy current, `make-current` makes an old snapshot
# current again; both commit a NEW snapshot with a newer generation, so every device accepts it (DESIGN section 43).
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB
two_machines || { echo "setup failed"; exit 1; }
setpref() { sed -i "s|^user_pref(\"$2\", .*);|user_pref(\"$2\", $3);|" "$1"; grep -q "\"$2\"" "$1" || echo "user_pref(\"$2\", $3);" >> "$1"; }
head_of() { app_api $ADMIN_EMAIL GET "/app/api/profiles/$LID/layers/common/snapshots" | json_get head; }

echo "##### A pushes v2, B syncs it and pushes v3 (both devices see v3)"
export FOXSYNC_HOME=$HOMEA
setpref $PA/prefs.js browser.startup.homepage '"https://v2.example/"'; $FS push | sc
V2=$(head_of)
export FOXSYNC_HOME=$HOMEB; $FS sync >/dev/null
setpref $PB/prefs.js browser.startup.homepage '"https://v3.example/"'; $FS push | sc
export FOXSYNC_HOME=$HOMEA; $FS sync >/dev/null
check "A has v3" grep -q 'https://v3.example/' $PA/prefs.js

echo "##### the web app moves the head back to v2 (what a web 'Make current' did before 0.10.3)"
app_api $ADMIN_EMAIL POST "/app/api/profiles/$LID/layers/common/head" "{\"snapshot\":\"$V2\"}" | sc
check "the head is v2 again" test "$(head_of)" = "$V2"
$FS sync > $SCR/refused.out 2>&1; sc < $SCR/refused.out
check "A refuses it as a rollback" grep -q 'older snapshot as current' $SCR/refused.out
app_api $ADMIN_EMAIL GET /app/api/admin/audit > $SCR/audit.json
check "the web head move is in the audit log" grep -q '"profile.set_head"' $SCR/audit.json

echo "##### use-local on A: A's copy (v3) becomes current as a new snapshot"
setpref $PA/prefs.js browser.startup.homepage '"https://a-local.example/"'
$FS use-local default-release > $SCR/ul.out 2>&1; sc < $SCR/ul.out
check "use-local without --yes off a terminal is refused" grep -q 'add --yes' $SCR/ul.out
$FS use-local default-release --yes > $SCR/ul.out 2>&1; sc < $SCR/ul.out
check "use-local committed the common layer" grep -q '^common' $SCR/ul.out
NEW=$(head_of)
check "the head is a new snapshot (not v2)" bash -c "[ -n '$NEW' ] && [ '$NEW' != '$V2' ]"
$FS sync > $SCR/a2.out 2>&1
check "A syncs normally again" bash -c "! grep -q 'older snapshot' $SCR/a2.out"
export FOXSYNC_HOME=$HOMEB; $FS sync > $SCR/b.out 2>&1; sc < $SCR/b.out
check "B accepts the new head (no rollback refusal)" bash -c "! grep -q 'older snapshot' $SCR/b.out"
check "B now has A's copy" grep -q 'https://a-local.example/' $PB/prefs.js

echo "##### make-current from B: v2 becomes current again, as a new snapshot both accept"
$FS make-current $LID --layer common --snapshot $V2 --yes > $SCR/mc.out 2>&1; sc < $SCR/mc.out
check "make-current reports the new snapshot" grep -q 'is current again, as new snapshot' $SCR/mc.out
MC=$(head_of)
check "the head is a new snapshot, not v2 itself" bash -c "[ -n '$MC' ] && [ '$MC' != '$V2' ] && [ '$MC' != '$NEW' ]"
$FS sync > $SCR/b2.out 2>&1
check "B applies v2's content" grep -q 'https://v2.example/' $PB/prefs.js
export FOXSYNC_HOME=$HOMEA; $FS sync > $SCR/a3.out 2>&1; sc < $SCR/a3.out
check "A accepts it and has v2's content" bash -c "! grep -q 'older snapshot' $SCR/a3.out && grep -q 'https://v2.example/' $PA/prefs.js"
$FS make-current $LID --layer common --snapshot 01ZZZZZZZZZZZZZZZZZZZZZZZZ --yes > $SCR/mc2.out 2>&1
check "an unknown snapshot is refused" bash -c "! grep -q 'is current again' $SCR/mc2.out"
finish
