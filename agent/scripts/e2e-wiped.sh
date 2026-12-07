#!/usr/bin/env bash
# 0.10.7 synced profiles added to WIPED browsers (the laptop on 2026-12-07, DESIGN section 41). On machine B every old
# profile folder of Firefox and Waterfox was deleted by hand: the Profile Groups stores still list the old folders,
# profiles.ini has no section pointing at a store, and the install defaults name deleted folders. Adding the synced
# profiles there must make them show up in the browsers' profile picker at once (pointer section with StoreID and
# ShowSelector=1, install defaults on a profile that exists), not only at the daemon's next check. The daemon repairs
# a pointer that goes missing later within a minute, also while syncing is paused.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB

# mkwiped <root> <store id> <install hash> : a browser folder after its profiles were deleted by hand
mkwiped() {
  local root=$1 sid=$2 hash=$3
  mkdir -p "$root/Profile Groups"
  printf '[General]\nStartWithLastProfile=1\nVersion=2\n\n[Install%s]\nDefault=earnww01.User\nLocked=1\n' "$hash" > "$root/profiles.ini"
  printf '[%s]\nDefault=earnww01.User\nLocked=1\n' "$hash" > "$root/installs.ini"
  python3 -I - "$root/Profile Groups/$sid.sqlite" <<'PY'
import sqlite3,sys
d=sqlite3.connect(sys.argv[1])
d.execute("create table Profiles (id integer primary key, path text not null unique, name text not null, avatar text not null, themeId text not null, themeFg text not null, themeBg text not null)")
for p,n,a in [("earnww01.User","User","book"),("o9torcg4.Work","Work","star")]:
    d.execute("insert into Profiles (path,name,avatar,themeId,themeFg,themeBg) values (?,?,?,?,?,?)",(p,n,a,"default-theme@mozilla.org","",""))
d.commit()
PY
}
# pointer <root> <store id> : "<Path>|<ShowSelector>" of every profiles.ini section carrying StoreID=<store id>
pointer() { python3 -I - "$1/profiles.ini" "$2" <<'PY'
import configparser,sys
c=configparser.RawConfigParser(); c.optionxform=str; c.read(sys.argv[1])
print(" ".join(c[s].get("Path","")+"|"+c[s].get("ShowSelector","") for s in c.sections() if s.startswith("Profile") and c[s].get("StoreID")==sys.argv[2]))
PY
}
# defaults <root> : every Default= of the [Install...] sections of profiles.ini and of installs.ini
defaults() { { sed -n '/^\[Install/,/^$/s/^Default=//p' "$1/profiles.ini"; sed -n 's/^Default=//p' "$1/installs.ini"; } | sort -u | tr '\n' ' '; }
storepaths() { python3 -I -c "import sqlite3,sys;print(' '.join(r[0] for r in sqlite3.connect(sys.argv[1]).execute('select path from Profiles order by id')))" "$1"; }
export -f pointer defaults storepaths

echo "##### machine A: two synced profiles, User and Work"
for d in user.default work.default; do mkdir -p $HOMEA/.mozilla/firefox/$d; echo 'user_pref("browser.startup.homepage", "https://wiped.example/");' > $HOMEA/.mozilla/firefox/$d/prefs.js; done
printf '[General]\nStartWithLastProfile=1\nVersion=2\n\n[Profile0]\nName=User\nIsRelative=1\nPath=user.default\nDefault=1\n\n[Profile1]\nName=Work\nIsRelative=1\nPath=work.default\n' > $HOMEA/.mozilla/firefox/profiles.ini
export FOXSYNC_HOME=$HOMEA
enroll_with_approval $HOMEA machine-A > $SCR/enrollA.out 2>&1 || { cat $SCR/enrollA.out; exit 1; }
$FS link $HOMEA/.mozilla/firefox/user.default --new "User" | sc
$FS link $HOMEA/.mozilla/firefox/work.default --new "Work" | sc
$FS push | sc

echo "##### machine B: Firefox and Waterfox wiped by hand"
FFR=$HOMEB/.mozilla/firefox; WFR=$HOMEB/.waterfox
mkwiped $FFR b6866fb3 4F96D1932A9F858E
mkwiped $WFR 8b5bd8b8 2AEECB27E640F2AD
export FOXSYNC_RECOVERY_KEY=$(grep -o 'fsrk1[a-z0-9-]*' $SCR/enrollA.out)
enroll_with_approval $HOMEB machine-B > $SCR/enrollB.out 2>&1 || { cat $SCR/enrollB.out; exit 1; }
unset FOXSYNC_RECOVERY_KEY
export FOXSYNC_HOME=$HOMEB
check "before: no profiles.ini section points at the Firefox store" test -z "$(pointer $FFR b6866fb3)"

echo "##### add User to Firefox (no daemon runs: the add itself must fix the pointer)"
$FS variant create User --family firefox 2>&1 | sc | tee $SCR/addU.out
U=$(cd $FFR && ls -d *.User 2>/dev/null | grep -v '^earnww01' | head -1)
check "a new Firefox folder for User was made" test -n "$U" -a -d "$FFR/$U"
check "the Firefox store lists it" bash -c "storepaths '$FFR/Profile Groups/b6866fb3.sqlite' | grep -qw '$U'"
check "profiles.ini now points the picker at the store through User (ShowSelector=1)" test "$(pointer $FFR b6866fb3)" = "$U|1"
check "the install defaults (profiles.ini and installs.ini) moved from the deleted folder to User" test "$(defaults $FFR)" = "$U "
check "User's prefs.js carries the store id" grep -q '"toolkit.profiles.storeID", "b6866fb3"' $FFR/$U/prefs.js
check "profiles.ini was backed up before it was changed" bash -c "ls $FFR | grep -q 'profiles.ini.foxsync-bak-'"

echo "##### add Work to Firefox and both to Waterfox"
$FS variant create Work --family firefox 2>&1 | sc
$FS variant create User --family waterfox 2>&1 | sc
$FS variant create Work --family waterfox 2>&1 | sc
E=$(cd $FFR && ls -d *.Work | grep -v '^o9torcg4' | head -1)
WU=$(cd $WFR && ls -d *.User | grep -v '^earnww01' | head -1)
check "Firefox keeps one pointer (still User) after the second profile" test "$(pointer $FFR b6866fb3)" = "$U|1"
check "the Firefox store lists Work's new folder too" bash -c "storepaths '$FFR/Profile Groups/b6866fb3.sqlite' | grep -qw '$E'"
check "Waterfox: the picker points at its store through the new User folder" test "$(pointer $WFR 8b5bd8b8)" = "$WU|1"
check "Waterfox: the install defaults name the new User folder" test "$(defaults $WFR)" = "$WU "
$FS profiles 2>&1 | sc | tee $SCR/profiles.out
check "foxsync lists all four copies as linked" test "$(grep -cE '(User|Work) \(' $SCR/profiles.out)" = 4

echo "##### the pointer goes missing again: the daemon repairs it within a minute, also while syncing is paused"
cp $FFR/profiles.ini $SCR/ff-profiles.ini.good
printf '[General]\nStartWithLastProfile=1\nVersion=2\n\n[Install4F96D1932A9F858E]\nDefault=gone.default\nLocked=1\n' > $FFR/profiles.ini
$FS pause 2>&1 | sc
$FS daemon --tick 1s 2> $SCR/daemon.log & DPID=$!
wait_for 20 grep -q "profile picker repaired" $SCR/daemon.log
kill -TERM $DPID; wait $DPID 2>/dev/null
grep "profile picker" $SCR/daemon.log | sc
check "the daemon logged the repair" grep -q "profile picker repaired" $SCR/daemon.log
check "Firefox points at its store again" test "$(pointer $FFR b6866fb3)" != ""
check "and its install default names an existing profile" bash -c "d=\$(defaults $FFR); [ -d $FFR/\${d% } ]"
$FS resume 2>&1 | sc

finish
