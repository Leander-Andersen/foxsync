#!/usr/bin/env bash
# CI-style check: every file the embedded GUI's index.html references (and every file under
# internal/uiassets/dist) must be tracked by version control, so that a fresh clone builds with plain
# `go build`.
#   bash scripts/check-uiassets.sh
set -eu
cd "$(dirname "${BASH_SOURCE[0]}")/.."
D=internal/uiassets/dist
bad=0
tracked=$(git ls-files "$D")
for ref in $(grep -oE '(src|href)="\./[^"]+"' "$D/index.html" | sed -E 's|^[a-z]+="\./||; s|"$||'); do
  if ! grep -qxF "$D/$ref" <<<"$tracked"; then echo "NOT TRACKED: $D/$ref (referenced by index.html)" >&2; bad=1; fi
done
# nothing on disk that would be missed or ignored, and no tracked file that is gone
while IFS= read -r f; do
  grep -qxF "$f" <<<"$tracked" || { echo "NOT TRACKED: $f" >&2; bad=1; }
done < <(find "$D" -type f | sort)
while IFS= read -r f; do [ -f "$f" ] || { echo "TRACKED BUT MISSING: $f" >&2; bad=1; }; done <<<"$tracked"
[ $bad = 0 ] && echo "uiassets: every referenced file is tracked"
exit $bad
