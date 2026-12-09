#!/usr/bin/env bash
# usage: make-manifest.sh release.json plugin.zip out/latest.json
# release.json = GitHub "latest release" API response. Produces the manifest the KENE plugin reads.
set -euo pipefail
rel="$1"; zipf="$2"; out="$3"
tag=$(jq -r '.tag_name' "$rel")
version="${tag#v}"
asset=$(basename "$zipf")
url=$(jq -r --arg n "$asset" '.assets[] | select(.name==$n) | .browser_download_url' "$rel" | head -n1)
[ -n "$url" ] || { echo "asset $asset not found in release"; exit 1; }
sha=$(sha256sum "$zipf" | cut -d' ' -f1)
notes=$(jq -r '.body // ""' "$rel" | tr '\r\n' '  ' | sed 's/  */ /g' | cut -c1-300)
[[ "$version" =~ ^[0-9]+(\.[0-9]+)*$ ]] || { echo "tag '$tag' is not a version like v1.0.8"; exit 1; }
mkdir -p "$(dirname "$out")"
jq -n --arg v "$version" --arg u "$url" --arg s "$sha" --arg n "$notes" \
  '{version:$v,url:$u,sha256:$s,notes:$n}' > "$out"
cat "$out"
