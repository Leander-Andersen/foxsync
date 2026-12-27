#!/usr/bin/env bash
# foxsync doctor (DESIGN section 60) against the local test server: a healthy computer passes (exit 0), broken ones fail
# with the right check id and exit status, a run changes nothing, then the field scripts (doctor.sh, and doctor.ps1 when
# pwsh is installed) over the same computers.
set -u
source "$(dirname "${BASH_SOURCE[0]}")/e2e-lib.sh"
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-release-lib.sh"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
cd /
rm -rf $SCR && mkdir -p $HOMEA $HOMEB $SCR/bin
# a healthy computer runs the version the server offers, and the server's rules and release carry valid signatures:
# a signed release made with a throwaway key, an agent that trusts it, and a worker that is told the same key
rel_init && rel_build 0.2.0 $SCR/bin/foxsync && rel_publish 0.2.0 $SCR/bin/foxsync 0.1.5 1 && rel_worker || { echo "release setup failed"; exit 1; }
FS=$SCR/bin/foxsync
two_machines || { echo "setup failed"; exit 1; }
BINDIR=$(dirname "$FS")
# a foxsync installed on this machine must not count: drop the folders that hold one
PATH=$(printf '%s\n' "$PATH" | tr : '\n' | while read -r d; do [ -x "$d/foxsync" ] || printf '%s:' "$d"; done)
export PATH=$BINDIR:${PATH%:}                # one copy of foxsync on PATH
# nor the browsers this user installed with Flatpak
export XDG_DATA_HOME=$SCR/userdata
unset FOXSYNC_WATERFOX                         # no Waterfox unless a step says so
REAL_HOME=$HOME
DPID=
trap '[ -n "$DPID" ] && kill -TERM $DPID 2>/dev/null' EXIT

doc() { FOXSYNC_HOME=$1 $FS doctor --json > $SCR/d.json 2> $SCR/d.err; DRC=$?; }
# st <check id>: the statuses of the results with that id
st() { python3 -I -c 'import json,sys
d=json.load(open(sys.argv[1]))
print(" ".join(x["status"] for x in d["results"] if x["id"]==sys.argv[2]))' $SCR/d.json "$1"; }
# says <check id> <text>: some result of that check contains the text (message, subject or fix)
says() { python3 -I -c 'import json,sys
d=json.load(open(sys.argv[1]))
sys.exit(0 if any(x["id"]==sys.argv[2] and sys.argv[3] in (x["message"]+" "+x.get("subject","")+" "+x.get("fix","")) for x in d["results"]) else 1)' $SCR/d.json "$1" "$2"; }
show() { python3 -I -c 'import json,sys
d=json.load(open(sys.argv[1]))
for x in d["results"]:
    if x["status"]!="PASS": print("   ",x["status"],x["id"],x.get("subject",""),"-",x["message"])' $SCR/d.json; }
# tree <dir...>: path, size, mtime and content hash of everything, minus the one file doctor may rotate (and its folder,
# whose time moves with it and with the file that proves it writable)
tree() {
  { find "$@" -printf '%p %s %T@\n' 2>/dev/null; find "$@" -type f -exec sha256sum {} + 2>/dev/null | awk '{h=$1; sub(/^[^ ]+  /, ""); print $0 " sha256 " h}'; } |
    grep -v -e '/refresh_token ' -e '/.local/share/foxsync [0-9]' | sort
}

echo "##### A is a healthy computer: the background sync runs and starts at login"
export FOXSYNC_HOME=$HOMEA
$FS install-service --method autostart >/dev/null
$FS daemon --tick 1s --poll-every 1s 2> $SCR/daemonA.log & DPID=$!
wait_for 15 grep -q "engine ready" $SCR/daemonA.log
$FS sync >/dev/null
doc $HOMEA
show
check "healthy: exit status 0" test $DRC -eq 0
check "...schema_version 1, the agent version and the OS are in the JSON" python3 -I -c 'import json,sys
d=json.load(open(sys.argv[1])); assert d["schema_version"]==1 and d["agent_version"] and d["os"]=="linux" and d["exit_code"]==0' $SCR/d.json
check "...the background sync is seen running" test "$(st install.background_sync)" = PASS
check "...server, login and keys pass" bash -c "[ \"$(st server.reachable)$(st server.login)$(st server.keys)\" = PASSPASSPASS ]"
check "...both layers are in sync" bash -c "[ \"$(st sync.layer)\" = 'PASS PASS' ]"
check "...no token, key or profile content in the JSON" bash -c "! grep -E 'fsr_|fsa_|fsrk1|SECRET|example.org' $SCR/d.json"
echo "   (text form)"; $FS doctor | sc | head -40
check "the text form exits 0 as well" $FS doctor >/dev/null
doc $HOMEA
check "...and a second run right after (the token rotated once more) is just as healthy" test $DRC -eq 0
$FS sync >/dev/null
check "...the background sync and the CLI still hold a valid login after doctor rotated the token" test $? -eq 0
check "...the daemon is still alive and logged no failure" bash -c "kill -0 $DPID && ! grep -q 'level=error' $SCR/daemonA.log"

echo "##### a run changes nothing (B: no background sync, its own state, profile and settings)"
export FOXSYNC_HOME=$HOMEB
tree $HOMEB > $SCR/before.txt
doc $HOMEB
tree $HOMEB > $SCR/after.txt
check "B: nothing under B's home was created, removed or modified (the token file aside)" diff -u $SCR/before.txt $SCR/after.txt
check "B: no background sync runs, which is a failure (not a skipped check)" test "$(st install.background_sync)" = FAIL
check "B: exit status 2" test $DRC -eq 2

echo "##### Waterfox is installed but holds none of the synced profiles"
export FOXSYNC_HOME=$HOMEA
FOXSYNC_WATERFOX=/bin/true doc $HOMEA
show
check "WARN profiles.linked_everywhere" test "$(st profiles.linked_everywhere)" = WARN
check "...says which browser and what to run" bash -c "$(declare -f says); SCR=$SCR; says profiles.linked_everywhere Waterfox && says profiles.linked_everywhere 'variant create'"
check "...exit status 1 (a warning only)" test $DRC -eq 1

echo "##### a short network drop is over as soon as the server answers doctor"
check "daemon.pid names the background sync" bash -c "[ \"\$(cat $HOMEA/.local/share/foxsync/daemon.pid)\" = $DPID ]"
bash $H/e2e-worker.sh stop >/dev/null 2>&1
check "the poll fails while the server is away" wait_for 30 grep -q 'msg="poll failed"' $SCR/daemonA.log
rel_worker
doc $HOMEA
show
check "...and doctor is content at once: exit 0, both layers and the log" bash -c "[ $DRC -eq 0 ] && [ \"$(st sync.layer)\" = 'PASS PASS' ] && [ \"$(st sync.recent_errors)\" = PASS ]"

echo "##### a drop between two polls (the poll keeps its production spacing)"
kill -TERM $DPID; wait $DPID 2>/dev/null
FOXSYNC_TEST_KEYS_MS=1000 $FS daemon --tick 1s --poll-every 10m 2> $SCR/daemonA-slow.log & DPID=$!
wait_for 15 grep -q "engine ready" $SCR/daemonA-slow.log
sleep 3
bash $H/e2e-worker.sh stop >/dev/null 2>&1
check "the settings check and the key refresh fail while the server is away" wait_for 30 bash -c "grep -q 'sync settings check failed' $SCR/daemonA-slow.log && grep -q 'key refresh failed' $SCR/daemonA-slow.log"
rel_worker
doc $HOMEA
show
check "...the log still says they failed, and doctor is content: exit 0, no logged problem" bash -c "! grep -q 'poll failed' $SCR/daemonA-slow.log && [ $DRC -eq 0 ] && [ \"$(st sync.recent_errors)\" = PASS ]"

echo "##### the background sync stops"
kill -TERM $DPID; wait $DPID 2>/dev/null
doc $HOMEA
check "FAIL install.background_sync, exit status 2" bash -c "[ \"$(st install.background_sync)\" = FAIL ] && [ $DRC -eq 2 ]"
check "...and the other checks still ran" test "$(st server.login)" = PASS

echo "##### a computer that is not set up"
mkdir -p $SCR/fresh
doc $SCR/fresh
check "server.enrolled FAIL, exit 2" bash -c "[ \"$(st server.enrolled)\" = FAIL ] && [ $DRC -eq 2 ]"
check "...nothing needing the server passes" bash -c "[ \"$(st sync.layer)\" = WARN ] && [ \"$(st server.login)\" = WARN ]"
check "...a computer that is not set up got no folders from doctor" bash -c "[ -z \"\$(ls -A $SCR/fresh)\" ]"

echo "##### the server cannot be reached"
cp -a $HOMEA $SCR/unreach
sed -i 's|"server": "[^"]*"|"server": "http://127.0.0.1:9"|' $SCR/unreach/.config/foxsync/config.json
doc $SCR/unreach
check "server.reachable FAIL, exit 2" bash -c "[ \"$(st server.reachable)\" = FAIL ] && [ $DRC -eq 2 ]"
check "...checks that need the server are not PASS" bash -c "[ \"$(st server.login)\" = WARN ] && [ \"$(st sync.layer)\" = WARN ] && [ \"$(st conflicts.open)\" = WARN ]"

echo "##### B is behind: A pushed and B has not applied it"
export FOXSYNC_HOME=$HOMEA
echo 'user_pref("doctor.test", 1);' >> $PA/prefs.js
$FS push >/dev/null
doc $HOMEB
show
check "B's shared layer is behind: it says so" bash -c "$(declare -f says); SCR=$SCR; says sync.layer 'newer version'"
check "B: behind with no background sync is a warning or worse" bash -c "[ $DRC -ge 1 ]"

echo "##### a profile folder that was moved away"
mv $PB $PB.moved
doc $HOMEB
check "profiles.folder_exists FAIL" test "$(st profiles.folder_exists)" = FAIL
mv $PB.moved $PB

echo "##### the field script doctor.sh (A is healthy again with the background sync running)"
export FOXSYNC_HOME=$HOMEA
$FS daemon --tick 1s --poll-every 1s 2> $SCR/daemonA2.log & DPID=$!
wait_for 15 grep -q "engine ready" $SCR/daemonA2.log
export HOME=$HOMEA                      # the script looks at ~/.config, never the real home
FIELD=$H/doctor.sh
check "doctor.sh is POSIX sh: dash, bash and zsh read it" bash -c "dash -n $FIELD && bash -n $FIELD && { ! command -v zsh >/dev/null || zsh -n $FIELD; }"
# ps may still list a program that has ended by the time it is looked at: it is not one that is running
mkdir -p $SCR/oldps
printf '#!/bin/sh\n%s "$@"\necho "999999999 foxsync foxsync daemon"\n' "$(command -v ps)" > $SCR/oldps/ps
chmod +x $SCR/oldps/ps
PATH=$SCR/oldps:$PATH FOXSYNC_DOCTOR_REPORT=$SCR/rep-gone.txt sh $FIELD > $SCR/field-gone.out 2>&1
check "doctor.sh: a program that ended since ps listed it is not counted" bash -c "grep -q 'background sync' $SCR/field-gone.out && ! grep -q 999999999 $SCR/field-gone.out"
for sh in dash bash zsh; do
  command -v $sh >/dev/null || continue
  FOXSYNC_DOCTOR_REPORT=$SCR/rep-$sh.txt $sh $FIELD > $SCR/field-$sh.out 2>&1; rc=$?
  check "$sh doctor.sh: exit status 0 on a healthy computer" test $rc -eq 0
  check "$sh doctor.sh: lists the copy of foxsync, the running background sync and the start at login" bash -c "grep -q 'one copy of foxsync' $SCR/field-$sh.out && grep -q 'background sync  (process' $SCR/field-$sh.out && grep -q 'startup entry' $SCR/field-$sh.out"
  check "$sh doctor.sh: prints the report file path, and the file holds the whole answer with mode 600" bash -c "grep -q 'Report file: $SCR/rep-$sh.txt' $SCR/field-$sh.out && grep -q 'machine-readable result' $SCR/rep-$sh.txt && [ \"\$(stat -c %a $SCR/rep-$sh.txt)\" = 600 ]"
  check "$sh doctor.sh: no token or key anywhere in the output or the report" bash -c "! grep -E 'fsr_|fsa_|fsrk1' $SCR/field-$sh.out $SCR/rep-$sh.txt"
done
cat $SCR/field-bash.out | sc | sed -n '/== 5/,$p' | head -30
echo "   doctor.sh through a pipe, like curl | sh"
FOXSYNC_DOCTOR_REPORT=$SCR/rep-pipe.txt sh < $FIELD > $SCR/field-pipe.out 2>&1; rc=$?
check "doctor.sh read from stdin works and exits 0" test $rc -eq 0
check "...nothing it ran swallowed the rest of the script" grep -q 'Report file:' $SCR/field-pipe.out
echo "   what it reports when the check cannot run"
mkdir -p $SCR/oldbin
printf '#!/bin/sh\nif [ "$1" = version ]; then echo "foxsync 0.9.0 (commit x)"; else echo "foxsync: unknown command \\"$1\\"" >&2; exit 2; fi\n' > $SCR/oldbin/foxsync; chmod +x $SCR/oldbin/foxsync
PATH=$SCR/oldbin:/usr/bin:/bin FOXSYNC_DOCTOR_REPORT=$SCR/rep-old.txt sh $FIELD > $SCR/field-old.out 2>&1; rc=$?
check "an agent too old for doctor: exit 2 and a plain message" bash -c "[ $rc -eq 2 ] && grep -q 'too old to know' $SCR/field-old.out"
PATH=/usr/bin:/bin FOXSYNC_DOCTOR_REPORT=$SCR/rep-none.txt sh $FIELD > $SCR/field-none.out 2>&1; rc=$?
check "no foxsync at all: exit 2 and a plain message" bash -c "[ $rc -eq 2 ] && grep -q 'not on your PATH' $SCR/field-none.out"
echo "   two copies of foxsync on PATH"
mkdir -p $SCR/second && cp $FS $SCR/second/foxsync
PATH=$SCR/second:$PATH FOXSYNC_DOCTOR_REPORT=$SCR/rep-two.txt sh $FIELD > $SCR/field-two.out 2>&1; rc=$?
check "two copies: doctor.sh warns (exit 1 at least)" bash -c "[ $rc -ge 1 ] && grep -q '2 copies of foxsync' $SCR/field-two.out"
check "...and so does foxsync doctor itself, naming both" bash -c "PATH=$SCR/second:$PATH FOXSYNC_HOME=$HOMEA $FS doctor --json | grep -q '2 copies of foxsync'"
echo "   secrets on command lines are hidden"
SCRUB=$(sed -n '/^re_quote()/,/^emit_scrubbed/p' $FIELD)
OUT=$(HOME=/home/someone bash -c "$SCRUB
printf '%s\n' 'foxsync enroll --server https://x.example --recovery-key fsrk1qqqqpppp --token fsr_AAAAAAAA ABCD-EFGH FOXSYNC_RECOVERY_KEY=hunter2 --code=XYZW-2345 /home/someone/.local/bin/foxsync' | scrub")
echo "   $OUT"
check "recovery key, tokens, enrolment code, environment secret and the home folder are gone" bash -c "! echo '$OUT' | grep -E 'fsrk1|fsr_|ABCD-EFGH|hunter2|XYZW-2345|/home/someone' && echo '$OUT' | grep -q -- '--server https://x.example'"
echo "   read-only: the field script changes nothing under the home folder (background sync stopped, so nothing else writes)"
kill -TERM $DPID; wait $DPID 2>/dev/null
tree $HOMEA > $SCR/hb.txt; FOXSYNC_DOCTOR_REPORT=$SCR/rep-ro.txt sh $FIELD >/dev/null 2>&1; tree $HOMEA > $SCR/ha.txt
check "doctor.sh changed nothing under A's home: same paths, sizes, times and contents" diff -u $SCR/hb.txt $SCR/ha.txt
$FS daemon --tick 1s --poll-every 1s 2> $SCR/daemonA3.log & DPID=$!
wait_for 15 grep -q "engine ready" $SCR/daemonA3.log

if command -v pwsh >/dev/null 2>&1; then
  echo "##### doctor.ps1 under pwsh (Windows PowerShell 5.1 itself cannot be run here)"
  FOXSYNC_DOCTOR_REPORT=$SCR/rep-ps.txt pwsh -NoProfile -File $H/doctor.ps1 > $SCR/field-ps.out 2>&1; rc=$?
  # pwsh on Linux has no Task Scheduler and no Run key: what starts foxsync is left to foxsync doctor, which passes it
  check "as a file: a healthy computer is exit 0 without warnings" bash -c "[ $rc -eq 0 ] && ! grep -q '^  WARN' $SCR/field-ps.out && grep -q ' 0 warning(s), 0 failed' $SCR/field-ps.out"
  check "...lists the copy, the report path, and no secret" bash -c "grep -q 'one copy of foxsync' $SCR/field-ps.out && grep -q 'Report file:' $SCR/field-ps.out && ! grep -E 'fsr_|fsa_|fsrk1' $SCR/field-ps.out $SCR/rep-ps.txt"
  FOXSYNC_PSFILE=$H/doctor.ps1 FOXSYNC_DOCTOR_REPORT=$SCR/rep-ps2.txt pwsh -NoProfile -Command 'Get-Content $env:FOXSYNC_PSFILE -Raw | Invoke-Expression; "AFTER-IEX status=$LASTEXITCODE"' > $SCR/field-iex.out 2>&1 < /dev/null
  check "piped to Invoke-Expression the session continues after the script (no exit) with the status in LASTEXITCODE" grep -q 'AFTER-IEX status=0' $SCR/field-iex.out
  PATH=$SCR/oldbin:/usr/bin:/bin FOXSYNC_DOCTOR_REPORT=$SCR/rep-ps3.txt pwsh -NoProfile -File $H/doctor.ps1 > $SCR/field-ps3.out 2>&1; rc=$?
  check "an agent too old for doctor: exit 2 and a plain message" bash -c "[ $rc -eq 2 ] && grep -q 'too old to know' $SCR/field-ps3.out"
else
  echo "   (pwsh is not installed: doctor.ps1 not run)"
fi

kill -TERM $DPID 2>/dev/null; wait $DPID 2>/dev/null
export HOME=$REAL_HOME
finish
