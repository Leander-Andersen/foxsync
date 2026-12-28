#!/usr/bin/env bash
# release.sh itself (DESIGN section 102.7), with a THROWAWAY key, in a copy of the tree that trusts it: one command builds
# and signs programs and installers, the upload order, the commit's times, and a test build x.y.z-b.N that leaves what
# the finished version serves alone. Uploads go into the local Worker's bucket only. Needs wixl and msitools.
set -u
H="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
AGENT="$(cd "$H/.." && pwd)"
source "$H/e2e-lib.sh"
source "$H/e2e-release-lib.sh"
cd /
rm -rf $SCR && mkdir -p $SCR && rel_init || exit 1
unset SOURCE_DATE_EPOCH
T=$SCR/tree R=$SCR/tree/agent/dist/agent
keys() { sed -n 's|.*r2 object put [^ /]*/\([^ ]*\) .*|\1|p' "$1"; }
upload() { # <version> <log>: release.sh into the local bucket (the Worker is stopped for it)
  bash $H/e2e-worker.sh stop >/dev/null 2>&1
  rel_release $T $1 --upload-local $FOXSYNC_E2E_WRANGLER_STATE >$2 2>&1
}
snapshot() { # what computers and browsers are served now
  for p in manifest.json manifest.json.sig setup/info.json setup/windows.exe setup/windows.msi setup/linux-amd64.deb; do
    printf '%s %s\n' $p "$(curl -sSf --max-time 60 $SERVER/agent/$p | sha256sum)"
  done
}

check "a copy of the tree that trusts the throwaway key" rel_tree $T v0.12.0
COMMITTED=$(git -C $T log -1 --format=%ct)

echo "##### a finished version"
upload 0.13.0 $SCR/plain.log; rc=$?
check "one command builds, signs and uploads programs and installers" bash -c "[ $rc = 0 ] && ls $R/0.13.0/foxsync-0.13.0.msi $R/0.13.0/foxsync_0.13.0_amd64.deb $R/0.13.0/installers.json.sig $R/manifest.json.sig" || tail -20 $SCR/plain.log
check "published_at is the commit's time" grep -q "\"published_at\":\"$(date -u -d @$COMMITTED +%Y-%m-%dT%H:%M:%SZ)\"" $R/manifest.json
check "so are the installers' times" bash -c "TZ=UTC LC_ALL=C msiinfo suminfo $R/0.13.0/foxsync-0.13.0.msi | grep -qF \"Created: $(LC_ALL=C TZ=UTC date -d @$COMMITTED '+%a %b %e %H:%M:%S %Y')\""
want="foxsync-linux-amd64 foxsync-linux-arm64 foxsync-linux-armv7 foxsync-windows-amd64.exe foxsyncw-windows-amd64.exe foxsync-0.13.0.msi foxsync-all-users-0.13.0.msi foxsync_0.13.0_amd64.deb foxsync_0.13.0_arm64.deb foxsync_0.13.0_armhf.deb installers.json.sig installers.json manifest-linux.json.sig manifest-linux.json manifest.json.sig manifest.json"
check "the order: programs, installers, their list, the manifests, the legacy manifest last" test "$(keys $SCR/plain.log | tr '\n' ' ')" = "$(for f in $want; do printf 'agent/0.13.0/%s ' $f; done)agent/manifest.json.sig agent/manifest.json "
rel_worker || { bad "worker"; finish; exit 1; }
snapshot > $SCR/served-before
check "the Worker serves the release's installers" grep -q "setup/windows.msi $(sha256sum < $R/0.13.0/foxsync-0.13.0.msi)" $SCR/served-before

echo "##### a test build"
upload 0.13.1-b.1 $SCR/beta.log; rc=$?
check "a test build goes in too" test $rc = 0 || tail -20 $SCR/beta.log
check "with its installers" grep -q "r2 object put foxsync-blobs/agent/0.13.1-b.1/installers.json " $SCR/beta.log
check "it writes nothing outside its own folder" bash -c "! grep 'r2 object put' $SCR/beta.log | grep -v ' foxsync-blobs/agent/0.13.1-b.1/'"
rel_worker || { bad "worker"; finish; exit 1; }
snapshot > $SCR/served-after
check "what the finished version serves is untouched" cmp $SCR/served-before $SCR/served-after

echo "##### guards"
rel_release $T 0.13.1-b.2 --no-installers >$SCR/none.log 2>&1; rc=$?
check "--no-installers, for tests, leaves them out" bash -c "[ $rc = 0 ] && ! ls $R/0.13.1-b.2 | grep -E 'msi|deb|installers' && ! grep -E 'r2 object put .*(msi|deb|installers)' $SCR/none.log"
# the tree is dirty and the bucket one that is not there, so that a missing refusal could not upload anything
touch $T/dirty
check "and is refused with --upload" bash -c "FOXSYNC_BUCKET=no-such-bucket-test FOXSYNC_SIGNING_KEY=$RELD/sign.pem bash $T/agent/scripts/release.sh 0.13.1 --no-installers --upload 2>&1 | grep -q 'is for tests'"
check "a version without installers is refused before anything is built" bash -c "FOXSYNC_SIGNING_KEY=$RELD/sign.pem bash $T/agent/scripts/release.sh 0.13.1-rc.1 2>&1 | grep -q 'no installers for version'"
finish
