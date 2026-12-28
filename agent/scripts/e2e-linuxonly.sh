#!/usr/bin/env bash
# A release without Windows programs (DESIGN section 107), made by release.sh --linux-only with a THROWAWAY key in a copy
# of the tree: b.3 has both systems, b.4 is Linux only. A real older Linux program takes b.4; a Windows user agent and
# install.ps1 get b.3. Needs wixl and msitools (for b.3).
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-lib.sh"
source "$H/e2e-release-lib.sh"
[ -d "$HOME/.local/go/bin" ] && case ":$PATH:" in *":$HOME/.local/go/bin:"*) ;; *) PATH="$HOME/.local/go/bin:$PATH";; esac
export FOXSYNC_E2E_WRANGLER_STATE=${FOXSYNC_E2E_WRANGLER_STATE:-$FOXSYNC_E2E_DIR/wstate}
cd /
rm -rf $SCR && mkdir -p $SCR/bin $HOMEA $HOMEB && rel_init || exit 1
unset SOURCE_DATE_EPOCH
T=$SCR/tree R=$SCR/tree/agent/dist/agent
B3=0.13.0-b.3 B4=0.13.0-b.4
trap 'bash "$H/e2e-worker.sh" stop >/dev/null' EXIT
upload() { rel_release $T "$@" --upload-local $FOXSYNC_E2E_WRANGLER_STATE >$SCR/release-$1.log 2>&1; }
keys() { sed -n 's|.*r2 object put [^ /]*/\([^ ]*\) .*|\1|p' "$1"; }
# as <user agent> <path>: the body; the headers go to $SCR/headers
as() { curl -sS --max-time 60 -D $SCR/headers -A "$1" "$SERVER$2"; }
target() { sed -n 's/^x-foxsync-target: *\([^\r]*\)\r*$/\1/ip' $SCR/headers; }
version_of() { python3 -I -c 'import json,sys; print(json.load(sys.stdin).get("version",""))'; }
winua() { echo "foxsync-agent/$1 (windows; amd64)"; }

bash "$H/e2e-worker.sh" start >/dev/null || exit 1
bash "$H/e2e-worker.sh" stop >/dev/null
check "a copy of the tree that trusts the throwaway key" rel_tree $T v0.12.0
upload $B3 || tail -20 $SCR/release-$B3.log
rel_worker || { bad "worker"; finish; exit 1; }
app_api $ADMIN_EMAIL PUT /app/api/admin/update-channel '{"channel":"beta"}' >/dev/null

echo "##### two Linux computers on b.3, set up while b.3 is all there is"
rel_build $B3 $SCR/bin/foxsync || { bad "build"; finish; exit 1; }
FS=$SCR/bin/foxsync
two_machines || { bad "setup"; finish; exit 1; }

echo "##### b.4 comes out, for Linux only"
bash "$H/e2e-worker.sh" stop >/dev/null
upload $B4 --linux-only || tail -20 $SCR/release-$B4.log
check "b.4 --linux-only: no Windows file in its manifest" bash -c "test -s $R/manifest.json && grep -q '\"version\":\"$B4\"' $R/manifest.json && ! grep -q windows $R/manifest.json"
check "...nor an MSI in its list, and none is built or uploaded" bash -c "! grep -q msi $R/$B4/installers.json && ! ls $R/$B4 | grep -E 'exe|msi' && ! grep 'r2 object put' $SCR/release-$B4.log | grep -E '\.exe|\.msi'"
check "...with its three .debs" test "$(keys $SCR/release-$B4.log | grep -c '\.deb$')" = 3
rel_worker || { bad "worker"; finish; exit 1; }

echo "##### Windows"
for ua in "$(winua 0.13.0-b.1)" "$(winua $B3)" "foxsync-install (windows)"; do
  got=$(as "$ua" /agent/manifest.json | version_of)
  check "$ua: b.3's manifest, announced as b.3" test "$got $(target)" = "$B3 $B3"
  as "$ua" /agent/manifest.json.sig > $SCR/win.sig; as "$ua" /agent/manifest.json > $SCR/win.json
  check "...and its signature is b.3's" bash -c "openssl base64 -d -A -in <(tr -d '\n' < $SCR/win.sig) -out $SCR/sig.bin && openssl pkeyutl -verify -rawin -pubin -inkey $RELD/pub.pem -in $SCR/win.json -sigfile $SCR/sig.bin"
done
as "$(winua $B3)" /install.ps1 > $SCR/install.ps1
check "install.ps1 says it is Windows, so it gets b.3" grep -q "User-Agent', 'foxsync-install (windows)'" $SCR/install.ps1
info=$(curl -sS "$SERVER/agent/setup/info.json")
check "the installers: the .deb of b.4, the MSI of b.3" bash -c "printf '%s' '$info' | grep -q '\"windows_version\":\"$B3\"' && printf '%s' '$info' | grep -q 'foxsync-$B3.msi' && printf '%s' '$info' | grep -q 'foxsync_${B4}_amd64.deb'"
check "windows.msi downloads b.3's file" test "$(curl -sSf $SERVER/agent/setup/windows.msi | sha256sum)" = "$(curl -sSf $SERVER/agent/$B3/foxsync-$B3.msi | sha256sum)"

echo "##### a real older Linux program"
export FOXSYNC_HOME=$HOMEA
$FS update > $SCR/update.log 2>&1
check "it updates to b.4" bash -c "$FS version | grep -q 'foxsync $B4 '" || cat $SCR/update.log
check "and syncs" $FS sync
finish
