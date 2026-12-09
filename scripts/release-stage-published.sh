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

# 1. Authenticate signed tag against committed pins and remote annotated tag object
NAMELENS_NAMELENS_RELEASE_TAG="${TAG}" "${SCRIPT_DIR}/verify-pinned-tag.sh" --published
local_tag_obj="$(git rev-parse "refs/tags/${TAG}")"
tag_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"
remote_tag_obj="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ -n "$remote_tag_obj" && "$remote_tag_obj" == "$local_tag_obj" ]] ||
    die "remote annotated tag object (${remote_tag_obj:-absent}) differs from local (${local_tag_obj})"

# If ceremony anchor file is configured and present, verify agreement
if [[ -n "$ANCHOR_FILE" && -f "$ANCHOR_FILE" ]]; then
    grep -qx "tag=${TAG}" "$ANCHOR_FILE" || die "anchor file tag mismatch"
    grep -qx "tag_object=${local_tag_obj}" "$ANCHOR_FILE" || die "anchor file tag_object mismatch"
    grep -qx "commit=${tag_commit}" "$ANCHOR_FILE" || die "anchor file commit mismatch"
fi

# 2. Fetch published release via GitHub API and check published + immutability posture
rel_json="$(release_gh api "repos/namelens/namelens/releases/tags/${TAG}")" ||
    die "published release ${TAG} not found"
[[ "$(jq -r '.draft' <<< "$rel_json")" == "false" ]] ||
    die "release ${TAG} is still a draft"
immutable_val="$(jq -r 'if has("immutable") then (.immutable | tostring) else "absent" end' <<< "$rel_json")"
if [[ "$immutable_val" == "false" ]]; then
    die "release ${TAG} reports immutable=false (enable GitHub immutable releases on namelens/namelens)"
fi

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

rm -rf "${DEST_DIR}"
mkdir -p "${DEST_DIR}"
release_gh release download "${TAG}" --repo namelens/namelens --dir "${DEST_DIR}"

# 4. Exact declared checksum coverage + strict signature & tagged-identity verification
"${SCRIPT_DIR}/verify-checksums.sh" --commit "${tag_commit}" "${DEST_DIR}"
"${SCRIPT_DIR}/release-verify-signatures.sh" --tag "${TAG}" "${DEST_DIR}"

# 5. Compare every downloaded asset digest against the pre-publish verification record
if [[ -n "$RECORD_PATH" ]]; then
    [[ -f "$RECORD_PATH" && ! -L "$RECORD_PATH" ]] ||
        die "NAMELENS_NAMELENS_PREPUBLISH_RECORD set but file missing: ${RECORD_PATH}"
    python3 - "$RECORD_PATH" "$TAG" "$local_tag_obj" "$tag_commit" "$DEST_DIR" "${expected_assets[@]}" << 'PY' || exit 1
import hashlib, json, pathlib, sys
rec_path, tag, tag_obj, commit, ddir = sys.argv[1:6]
names = sys.argv[6:]
rec = json.loads(pathlib.Path(rec_path).read_text(encoding="utf-8"))
if rec.get("tag") != tag or rec.get("tag_object") != tag_obj or rec.get("commit") != commit:
    raise SystemExit("error: prepublish record identity does not match verified tag")
rec_assets = rec.get("assets", {})
if set(rec_assets.keys()) != set(names):
    raise SystemExit("error: prepublish record asset keys do not match declared set")
for name in names:
    actual = hashlib.sha256((pathlib.Path(ddir) / name).read_bytes()).hexdigest()
    expected = rec_assets[name].get("sha256")
    if actual != expected:
        raise SystemExit(f"error: published asset {name} sha256 differs from prepublish record")
PY
    echo "[ok] published assets match pre-publish verification record (${RECORD_PATH})"
fi

echo "✅ Clean-room verification of published release ${TAG} passed (${#expected_assets[@]} assets, immutable=${immutable_val})"
