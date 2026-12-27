#!/usr/bin/env bash
# DESIGN section 95 with the real program: an administrator deletes an account. Its computers, this program and the
# older ones still in use, then say exactly what a computer says that was removed by itself, and delete nothing: browser
# files, links and keys stay. Another account is untouched.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$H/e2e-lib.sh"
cd /
rm -rf "$SCR" && mkdir -p $HOMEA $SCR/revoked $SCR/deleted
NOW=$FS
old_agent v0.12.0-b.5 $SCR/foxsync-0.12 || { echo "cannot build 0.12"; exit 1; }
old_agent v0.11.0-b.8 $SCR/foxsync-0.11 || { echo "cannot build 0.11"; exit 1; }
VERSIONS="now:$NOW v12:$SCR/foxsync-0.12 v11:$SCR/foxsync-0.11"
recovery_of() { grep -o 'fsrk1[a-z0-9-]*' "$1" | head -1; }
dev_id() { python3 -I -c "import json;print(json.load(open('$1/.config/foxsync/config.json'))['device_id'])"; }
files() { (cd "$1" && find . -type f \( -path './.mozilla/*' -o -name keyring.json -o -name config.json \) ! -name '*.sqlite-*' | sort | xargs sha256sum); }

# computers <group> <owner>: one computer of each version in the owner's account, each with a profile of its own
computers() {
  local group=$1 owner=$2 v name bin home key=""
  export E2E_USER=$owner
  for v in $VERSIONS; do
    name=${v%%:*} bin=${v#*:} home=$SCR/$group/$name
    mkprofile $home .mozilla/firefox $name.default-release
    FS=$bin
    if [ -z "$key" ]; then
      FOXSYNC_HOME=$home enroll_with_approval $home $group-$name > $SCR/$group-$name.enroll 2>&1 || { cat $SCR/$group-$name.enroll; exit 1; }
      key=$(recovery_of $SCR/$group-$name.enroll)
    else
      FOXSYNC_HOME=$home enroll_with_approval $home $group-$name --recovery-key "$key" > $SCR/$group-$name.enroll 2>&1 || { cat $SCR/$group-$name.enroll; exit 1; }
    fi
    FOXSYNC_HOME=$home $bin link default-release --new "$group $name" >/dev/null && FOXSYNC_HOME=$home $bin push >/dev/null || { echo "$group $name cannot sync"; exit 1; }
  done
  FS=$NOW
  unset E2E_USER
}
# said <group> <version> <binary>: what a sync says there, without what differs by computer
said() { FOXSYNC_HOME=$SCR/$1/$2 $3 sync 2>&1 | sed -e "s|$SCR/$1/$2|<home>|g" -e "s|$1|<group>|g" -e 's/[0-9A-HJKMNP-TV-Z]\{26\}/<id>/g' -e 's/[0-9]\{2\}:[0-9]\{2\}:[0-9]\{2\}/<time>/g'; }

echo "##### the administrator's own account: three computers, which stay"
computers revoked $ADMIN_EMAIL
echo "##### another account with three computers"
computers deleted gone@example.org
ACC=$(app_api gone@example.org GET /app/api/session | json_get account.id)

for v in $VERSIONS; do
  app_api $ADMIN_EMAIL DELETE /app/api/devices/$(dev_id $SCR/revoked/${v%%:*}) >/dev/null
done
BEFORE=$(for v in $VERSIONS; do files $SCR/deleted/${v%%:*}; done)

echo "##### the account is deleted"
if app_api $ADMIN_EMAIL POST /app/api/admin/accounts/$ACC/delete '{"confirm":"somebody@example.org"}' >/dev/null 2>&1; then bad "a wrong address was accepted"; else ok "a wrong address is refused"; fi
ID=$(app_api $ADMIN_EMAIL POST /app/api/admin/accounts/$ACC/delete '{"confirm":"gone@example.org"}' | json_get deletion_id)
check "the deletion began" test -n "$ID"
app_api $ADMIN_EMAIL POST /app/api/admin/deletions/$ID/run '{}' > $SCR/run.json
check "everything but the second round is done" test "$(json_get step < $SCR/run.json)" = sweep

for v in $VERSIONS; do
  name=${v%%:*} bin=${v#*:}
  said revoked $name $bin > $SCR/revoked-$name.said
  said deleted $name $bin > $SCR/deleted-$name.said
  sc < $SCR/deleted-$name.said
  check "$name says what a removed computer says" diff $SCR/revoked-$name.said $SCR/deleted-$name.said
done
check "the computers kept their browser files, links and keys" test "$BEFORE" = "$(for v in $VERSIONS; do files $SCR/deleted/${v%%:*}; done)"
check "the server answer is the one for a removed computer" grep -q "401 invalid_refresh_token" $SCR/deleted-now.said
check "the person has no account" test "$(app_api gone@example.org GET /app/api/session | json_get account)" = None

finish
