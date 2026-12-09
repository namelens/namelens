#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Clean-room post-publication verification of a published immutable GitHub Release (PDR-0010).
set -euo pipefail
for _git_var in $(compgen -e); do
    case "$_git_var" in
    GIT_COMMITTER_NAME | GIT_COMMITTER_EMAIL | GIT_AUTHOR_NAME | GIT_AUTHOR_EMAIL) ;;
    GIT_*) unset "$_git_var" ;;
    esac
done
unset _git_var
export GIT_NO_REPLACE_OBJECTS=1

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
# shellcheck source=scripts/release-gh.sh
source "${SCRIPT_DIR}/release-gh.sh"

die() {
    echo "error: $*" >&2
    exit 1
}

TAG="${1:-${NAMELENS_NAMELENS_RELEASE_TAG:-}}"
DEST_DIR="${2:-dist/published}"
RECORD_PATH="${NAMELENS_NAMELENS_PREPUBLISH_RECORD:-}"
ANCHOR_FILE="${NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE:-}"

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die "usage: $0 vX.Y.Z [dest_dir]"
[[ -n "$ANCHOR_FILE" && -f "$ANCHOR_FILE" && -s "$ANCHOR_FILE" && ! -L "$ANCHOR_FILE" ]] ||
    die "NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE is required and must be a regular file"
[[ -n "$RECORD_PATH" && -f "$RECORD_PATH" && -s "$RECORD_PATH" && ! -L "$RECORD_PATH" ]] ||
    die "NAMELENS_NAMELENS_PREPUBLISH_RECORD is required and must be a regular file"

# 1. Authenticate signed tag against committed pins, remote tag object, and ceremony anchor
NAMELENS_NAMELENS_RELEASE_TAG="${TAG}" "${SCRIPT_DIR}/verify-pinned-tag.sh" --published
local_tag_obj="$(git rev-parse "refs/tags/${TAG}")"
tag_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"
remote_tag_obj="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ -n "$remote_tag_obj" && "$remote_tag_obj" == "$local_tag_obj" ]] ||
    die "remote annotated tag object (${remote_tag_obj:-absent}) differs from local (${local_tag_obj})"

grep -qx "tag=${TAG}" "$ANCHOR_FILE" || die "anchor file tag mismatch"
grep -qx "tag_object=${local_tag_obj}" "$ANCHOR_FILE" || die "anchor file tag_object mismatch"
grep -qx "commit=${tag_commit}" "$ANCHOR_FILE" || die "anchor file commit mismatch"

# 2. Fetch published release via GitHub API and require published + immutable=true
rel_json="$(release_gh api "repos/namelens/namelens/releases/tags/${TAG}")" ||
    die "published release ${TAG} not found"
[[ "$(jq -r '.draft' <<< "$rel_json")" == "false" ]] ||
    die "release ${TAG} is still a draft"
[[ "$(jq -r '.immutable' <<< "$rel_json")" == "true" ]] ||
    die "release ${TAG} must report immutable=true"
pub_release_id="$(jq -r '.id' <<< "$rel_json")"
[[ "$pub_release_id" =~ ^[0-9]+$ ]] || die "invalid published release ID"

# 3. Resolve declared assets from the verified tagged commit and reconcile bidirectionally
expected_assets=()
for role in package manifest signature public-key anchor notes; do
    role_out="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${tag_commit}" --list-role "$role" --tag "$TAG")"
    while IFS= read -r name; do
        [[ -n "$name" ]] && expected_assets+=("$name")
    done <<< "$role_out"
done

python3 - "$rel_json" "${expected_assets[@]}" << 'PY' || exit 1
import json, sys
rel = json.loads(sys.argv[1])
expected = sys.argv[2:]
remote_names = [a["name"] for a in rel.get("assets", [])]
if len(remote_names) != len(set(remote_names)):
    raise SystemExit("error: duplicate asset names found on published release")
missing = sorted(set(expected) - set(remote_names))
extra = sorted(set(remote_names) - set(expected))
if missing or extra:
    raise SystemExit(f"error: published asset mismatch (missing={missing}, extra={extra})")
PY

# Download every published asset by its pinned numeric asset ID
rm -rf "${DEST_DIR}"
mkdir -p "${DEST_DIR}"
while IFS=$'\t' read -r name asset_id; do
    [[ -n "$name" && "$asset_id" =~ ^[0-9]+$ ]] || die "invalid published asset entry"
    release_gh api -H "Accept: application/octet-stream" \
        "repos/namelens/namelens/releases/assets/${asset_id}" > "${DEST_DIR}/${name}"
done < <(jq -r '.assets[] | [.name, (.id | tostring)] | @tsv' <<< "$rel_json")

# 4. Exact declared checksum coverage + strict signature & tagged-identity verification
"${SCRIPT_DIR}/verify-checksums.sh" --commit "${tag_commit}" "${DEST_DIR}"
"${SCRIPT_DIR}/release-verify-signatures.sh" --tag "${TAG}" "${DEST_DIR}"

# 5. Bind downloaded release ID and every asset SHA-256 digest to the pre-publish record
python3 - "$RECORD_PATH" "$TAG" "$pub_release_id" "$local_tag_obj" "$tag_commit" "$DEST_DIR" "${expected_assets[@]}" << 'PY' || exit 1
import hashlib, json, pathlib, sys
rec_path, tag, rel_id, tag_obj, commit, ddir = sys.argv[1:7]
names = sys.argv[7:]
rec = json.loads(pathlib.Path(rec_path).read_text(encoding="utf-8"))
if (
    rec.get("tag") != tag
    or rec.get("release_id") != int(rel_id)
    or rec.get("tag_object") != tag_obj
    or rec.get("commit") != commit
):
    raise SystemExit("error: prepublish record identity or release_id does not match published release")
rec_assets = rec.get("assets", {})
if set(rec_assets.keys()) != set(names):
    raise SystemExit("error: prepublish record asset keys do not match declared set")
for name in names:
    actual = hashlib.sha256((pathlib.Path(ddir) / name).read_bytes()).hexdigest()
    expected = rec_assets[name].get("sha256")
    if actual != expected:
        raise SystemExit(f"error: published asset {name} sha256 differs from prepublish record")
PY

echo "✅ Clean-room verification of immutable published release ${TAG} (id=${pub_release_id}) passed (${#expected_assets[@]} assets)"
