#!/bin/sh
# foxsync doctor for Linux (and other Unix systems): is foxsync on this computer syncing correctly?
#
#   curl -fsSL https://<your foxsync server>/doctor.sh | sh        or      sh doctor.sh
#
# It looks at what the foxsync program itself cannot see (every copy of foxsync on PATH, the running foxsync programs and
# what they were started with, what starts them at login, which browsers are installed), then runs `foxsync doctor --json`
# and prints a readable summary. Everything is written to one report file, whose path is printed at the end: paste its
# contents when you ask for help. No profile contents, tokens or keys are in it; secrets on command lines are hidden.
#
# READ-ONLY, apart from that report file. Exit status: 0 everything fine, 1 warnings only, 2 something is wrong.
# POSIX sh: runs the same under dash, bash and zsh (sh doctor.sh), and from a pipe.

if [ -n "${ZSH_VERSION:-}" ]; then emulate -R sh; fi # "zsh doctor.sh": split words like sh does
umask 077
WORST=0
bump() { [ "$1" -gt "$WORST" ] && WORST=$1; return 0; }

STAMP=$(date +%Y%m%d-%H%M%S 2>/dev/null || echo now)
REPORT=${FOXSYNC_DOCTOR_REPORT:-}
# a new file of its own in the shared temporary folder, never one somebody else put there
[ -n "$REPORT" ] || REPORT=$(mktemp "${TMPDIR:-/tmp}/foxsync-doctor-$STAMP-XXXXXX" 2>/dev/null) || REPORT=""
[ -z "$REPORT" ] || : > "$REPORT" 2>/dev/null || REPORT=""

emit() {
  printf '%s\n' "$1"
  [ -n "$REPORT" ] && printf '%s\n' "$1" >> "$REPORT"
  return 0
}
head1() { emit ""; emit "== $1 =="; }

# scrub: hide secrets and the home folder in text that comes from command lines and environments. scrub_json does the
# same for foxsync's own JSON, which holds no command lines: only tokens, recovery keys and the home folder.
re_quote() { printf '%s' "$1" | sed 's/[][\\.*^$|/]/\\&/g'; }
HOME_ESC=$(re_quote "${HOME:-}")
[ "${#HOME}" -gt 1 ] || HOME_ESC=/nonexistent-home
HOME_REAL=$(readlink -f "${HOME:-/nonexistent-home}" 2>/dev/null)
[ "${#HOME_REAL}" -gt 1 ] || HOME_REAL=/nonexistent-home
HOME_REAL_ESC=$(re_quote "$HOME_REAL")
scrub_json() {
  sed -E \
    -e 's/fs[rad]_[A-Za-z0-9_-]+/<token>/g' \
    -e 's/fsrk1[a-z0-9-]+/<recovery-key>/g' \
    -e "s/$HOME_REAL_ESC/~/g" \
    -e "s/$HOME_ESC/~/g"
}
scrub() {
  sed -E \
    -e 's/(--(recovery-key|token|code|user-code|device-code|password|key)[= ])[^ ]+/\1<hidden>/g' \
    -e 's/(FOXSYNC_RECOVERY_KEY=)[^ ]+/\1<hidden>/g' \
    -e 's/[A-HJKMNP-Z2-9]{4}-[A-HJKMNP-Z2-9]{4}/<code>/g' | scrub_json
}
emit_scrubbed() { while IFS= read -r l; do emit "$(printf '%s\n' "$l" | scrub)"; done; }

# run a command with a time limit when `timeout` exists, never reading this script's own input
tlimit() { if command -v timeout >/dev/null 2>&1; then timeout 6 "$@" </dev/null; else "$@" </dev/null; fi; }

emit "foxsync doctor, field check ($(uname -s 2>/dev/null) $(uname -m 2>/dev/null))"
emit "date: $(date 2>/dev/null)"

# ---- 1. every foxsync on PATH ------------------------------------------------------------------------------------
head1 "1. foxsync programs on this computer"
FOUND=0
FIRST=""
SEEN=""
OLDIFS=$IFS
IFS=:
for d in $PATH; do
  IFS=$OLDIFS
  [ -n "$d" ] || { IFS=:; continue; }
  p="$d/foxsync"
  if [ -f "$p" ] && [ -x "$p" ]; then
    real=$(readlink -f "$p" 2>/dev/null || echo "$p")
    case " $SEEN " in *" $real "*) IFS=:; continue ;; esac
    SEEN="$SEEN $real"
    FOUND=$((FOUND + 1))
    [ -n "$FIRST" ] || FIRST=$p
    v=$(tlimit "$p" version 2>/dev/null | head -n 1)
    emit "  $(printf '%s' "$p" | scrub)  ->  ${v:-version unknown}"
    VERS="$VERS|${v:-?}"
  fi
  IFS=:
done
IFS=$OLDIFS
if [ "$FOUND" -eq 0 ]; then
  emit "  FAIL  foxsync is not on your PATH (or not installed)."
  emit "        To fix: install it with the installer from your foxsync server, or add its folder to PATH."
  bump 2
elif [ "$FOUND" -gt 1 ]; then
  emit "  WARN  $FOUND copies of foxsync are on your PATH. Keep one and remove the others; the background sync may run another copy than the one you type."
  bump 1
else
  emit "  PASS  one copy of foxsync is on your PATH."
fi

# ---- 2. running foxsync programs ---------------------------------------------------------------------------------
head1 "2. foxsync programs that are running"
PSRAW=$(ps -u "$(id -u)" -o pid=,comm=,args= </dev/null 2>/dev/null)
PSRC=$?
PSOUT=$(printf '%s\n' "$PSRAW" | while IFS= read -r line; do
  set -f
  set -- $line
  pid=$1; comm=$2
  case "$comm" in foxsync*) ;; *) continue ;; esac
  shift 2
  args="$*"
  case "$args" in
    *" doctor"*) continue ;;
    *" daemon"*) role="background sync" ;;
    *" tray"*) role="status icon (tray)" ;;
    *" ui"*|*" gui"*) role="control page (GUI server)" ;;
    *) role="command" ;;
  esac
  # one that ended since ps listed it is not running (and nothing about it can be checked any more)
  if [ -d /proc/self ] && [ ! -d "/proc/$pid" ]; then continue; fi
  # a program started for another FOXSYNC_HOME (a test or a second simulated computer) is not part of this one
  if [ -r "/proc/$pid/environ" ]; then
    theirs=$(tr '\0' '\n' < "/proc/$pid/environ" 2>/dev/null | grep '^FOXSYNC_HOME=' | head -n 1)
    [ "$theirs" = "${FOXSYNC_HOME:+FOXSYNC_HOME=$FOXSYNC_HOME}" ] || continue
  fi
  exe=$(readlink "/proc/$pid/exe" 2>/dev/null || echo "?")
  printf '%s\t%s\t%s\t%s\n' "$role" "$pid" "$exe" "$args"
done)
if [ -n "$PSOUT" ]; then
  printf '%s\n' "$PSOUT" | while IFS='	' read -r role pid exe args; do
    emit "  $role  (process $pid)"
    emit "      program: $(printf '%s' "$exe" | scrub)"
    emit "      started as: $(printf '%s' "$args" | scrub)"
  done
elif [ "$PSRC" -ne 0 ]; then
  emit "  (the list of running programs is not available here)"
else
  emit "  no foxsync program is running."
fi
NDAEMON=$(printf '%s\n' "$PSOUT" | grep -c '^background sync')
NTRAY=$(printf '%s\n' "$PSOUT" | grep -c '^status icon')
if [ "$NDAEMON" -gt 1 ] || [ "$NTRAY" -gt 1 ]; then
  emit "  WARN  more than one background sync or status icon is running. Log out and in, or end the extra ones."
  bump 1
fi

# ---- 3. what starts foxsync at login -----------------------------------------------------------------------------
head1 "3. what starts foxsync when you log in"
STARTS=0
UNIT="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/foxsync.service"
if [ -f "$UNIT" ]; then
  if [ -e "$(dirname "$UNIT")/default.target.wants/foxsync.service" ]; then STARTS=$((STARTS + 1)); else emit "  (the user service below is not enabled)"; fi
  emit "  user service: $(printf '%s' "$UNIT" | scrub)"
  grep -E '^ExecStart=' "$UNIT" 2>/dev/null | emit_scrubbed
  if command -v systemctl >/dev/null 2>&1; then
    emit "      enabled: $(tlimit systemctl --user is-enabled foxsync.service 2>&1 | head -n 1), running: $(tlimit systemctl --user is-active foxsync.service 2>&1 | head -n 1)"
  fi
fi
for f in "${XDG_CONFIG_HOME:-$HOME/.config}"/autostart/foxsync*.desktop; do
  [ -f "$f" ] || continue
  # the tray's entry starts the status icon, which starts the background sync
  if grep -Eiq '^(Hidden=true|X-GNOME-Autostart-enabled=false)' "$f" 2>/dev/null; then emit "  (the startup entry below is switched off)"; else STARTS=$((STARTS + 1)); fi
  emit "  startup entry: $(printf '%s' "$f" | scrub)"
  grep -E '^Exec=' "$f" 2>/dev/null | emit_scrubbed
done
if command -v crontab >/dev/null 2>&1; then
  CT=$(tlimit crontab -l 2>/dev/null | grep -i foxsync)
  if [ -n "$CT" ]; then
    STARTS=$((STARTS + 1))
    emit "  scheduled job (crontab):"
    printf '%s\n' "$CT" | emit_scrubbed
  fi
fi
if [ "$STARTS" -eq 0 ]; then
  emit "  nothing found that starts foxsync; the check below says whether that is what you want."
fi

# ---- 4. browsers -------------------------------------------------------------------------------------------------
head1 "4. installed browsers"
NB=0
for b in firefox firefox-esr waterfox waterfox-g chromium chromium-browser google-chrome google-chrome-stable brave-browser vivaldi vivaldi-stable microsoft-edge microsoft-edge-stable opera opera-gx; do
  bp=$(command -v "$b" 2>/dev/null) || continue
  breal=$(readlink -f "$bp" 2>/dev/null || echo "$bp")
  case " $SEENB " in *" $breal "*) continue ;; esac
  SEENB="$SEENB $breal"
  NB=$((NB + 1))
  # asking a snap's browser its version creates folders in the home folder
  case "$bp $breal" in
    *"/snap/"*|*/bin/snap) bv="(snap; version not asked)" ;;
    *) bv=$(tlimit "$bp" --version 2>/dev/null | head -n 1) ;;
  esac
  emit "  $b: $(printf '%s' "$bp" | scrub)  ->  ${bv:-version unknown}"
done
# Flatpak apps are looked for in their folders: `flatpak list` creates cache folders in your home as a side effect
for id in org.mozilla.firefox net.waterfox.waterfox org.chromium.Chromium com.google.Chrome com.brave.Browser com.vivaldi.Vivaldi com.microsoft.Edge com.opera.Opera com.opera.opera-gx; do
  for base in /var/lib/flatpak/app "${XDG_DATA_HOME:-$HOME/.local/share}/flatpak/app"; do
    if [ -d "$base/$id" ]; then NB=$((NB + 1)); emit "  flatpak: $id"; fi
  done
done
[ -x /snap/bin/firefox ] && emit "  snap: /snap/bin/firefox"
[ "$NB" -eq 0 ] && emit "  (no browser found on PATH)"

# ---- 5. foxsync doctor -------------------------------------------------------------------------------------------
head1 "5. foxsync doctor"
DOCTOR_RAN=0
if [ -z "$FIRST" ]; then
  emit "  skipped: there is no foxsync program to ask."
else
  tlimit_long() { if command -v timeout >/dev/null 2>&1; then timeout 180 "$@" </dev/null; else "$@" </dev/null; fi; }
  # one run only (each one signs in); what it says on either output is kept
  OUT=$(tlimit_long "$FIRST" doctor --json 2>&1)
  RC=$?
  JSONOUT=$(printf '%s\n' "$OUT" | sed -n '/^{$/,/^}$/p')
  if [ "$RC" -le 2 ] && [ -n "$JSONOUT" ] && [ "$(printf '%s\n' "$JSONOUT" | tail -n 1)" = "}" ]; then
      DOCTOR_RAN=1
      # the program writes one field per line (indent 2); show it as a list. Unchecked checks stay WARN.
      printf '%s\n' "$JSONOUT" | awk '
        function unq(s) { gsub(/\\"/, "\"", s); gsub(/\\\\/, "\\", s); return s }
        /^      "id": "/        { id=$0; sub(/^      "id": "/, "", id); sub(/",?$/, "", id) }
        /^      "status": "/    { st=$0; sub(/^      "status": "/, "", st); sub(/",?$/, "", st) }
        /^      "subject": "/   { sj=$0; sub(/^      "subject": "/, "", sj); sub(/",?$/, "", sj); sj=unq(sj) }
        /^      "message": "/   { ms=$0; sub(/^      "message": "/, "", ms); sub(/",?$/, "", ms); ms=unq(ms) }
        /^      "fix": "/       { fx=$0; sub(/^      "fix": "/, "", fx); sub(/",?$/, "", fx); fx=unq(fx) }
        /^      "unchecked": true/ { un=1 }
        /^    }/                {
          if (un) { if (!(ms in ucount)) { order[++nu]=ms; ufix[ms]=fx } ucount[ms]++; uids[ms]=(uids[ms] == "" ? id : uids[ms] ", " id) }
          else { printf "  %-4s %s%s\n", st, (sj != "" ? sj ": " : ""), ms; if (st != "PASS") { if (fx != "") printf "       To fix: %s\n", fx; printf "       (%s)\n", id } }
          id=""; st=""; sj=""; ms=""; fx=""; un=0 }
        /^  "summary"/          { insum=1 }
        /^    "(pass|warn|fail)":/ { if (insum) { k=$1; gsub(/[":]/, "", k); v=$2; gsub(/,/, "", v); sum[k]=v } }
        END {
          for (i = 1; i <= nu; i++) { m=order[i]; sub(/^Could not be checked: /, "", m); printf "  WARN %d check(s) could not run: %s\n       (%s)\n       To fix: %s\n", ucount[order[i]], m, uids[order[i]], ufix[order[i]] }
          printf "\n  %s passed, %s warning(s), %s failed.\n", sum["pass"], sum["warn"], sum["fail"] }
      ' | emit_scrubbed
      bump "$RC"
      if [ -n "$REPORT" ]; then
        printf '\nmachine-readable result (foxsync doctor --json):\n' >> "$REPORT"
        printf '%s\n' "$JSONOUT" | scrub_json >> "$REPORT"
      fi
  else
    case "$OUT" in
      *"unknown command"*)
        emit "  FAIL  this foxsync program cannot run the check. It is too old to know \"foxsync doctor\"."
        emit "        To fix: run: foxsync update   (or install the newest version with the installer)" ;;
      *)
        if [ "$RC" -eq 124 ]; then
          emit "  FAIL  foxsync doctor did not finish within 3 minutes."
        else
          emit "  FAIL  foxsync doctor stopped without a result (exit status $RC)."
        fi ;;
    esac
    emit "        It said: $(printf '%s\n' "$OUT" | grep -v '^Comparing ' | head -n 1 | scrub)"
    bump 2
  fi
fi
if [ "$DOCTOR_RAN" -eq 0 ] && [ "$STARTS" -eq 0 ]; then
  emit "  WARN  nothing starts foxsync when you log in. To fix: foxsync install-service"
  bump 1
fi

head1 "Result"
case "$WORST" in
  0) emit "  everything is fine (exit status 0)" ;;
  1) emit "  needs a look: see the WARN lines above (exit status 1)" ;;
  *) emit "  something is wrong: see the FAIL lines above (exit status 2)" ;;
esac
if [ -n "$REPORT" ]; then
  emit ""
  printf 'Report file: %s\n' "$REPORT"
  printf '(it holds no profile contents, tokens or keys; paste it when you ask for help)\n'
else
  emit ""
  emit "The report file could not be written; copy the text above instead."
fi
exit "$WORST"
