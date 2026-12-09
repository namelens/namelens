#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# PDR-0010 staged pre-publish verification and promotion:
# 1. Verifies the signed annotated tag against committed pins and remote tag object.
# 2. Pins the exact numeric draft release ID and asset-ID snapshot.
# 3. Reconciles remote draft assets bidirectionally against the tagged commit's release-assets.json.
# 4. Downloads every remote draft asset into a clean temp dir and byte-compares against local dist/release/.
# 5. Verifies exact declared package checksum coverage, all four manifest signatures,
#    signing-subkey policy, and byte-equality of staged identity files against the tagged commit.
# 6. Writes the external pre-publish verification record to NAMELENS_NAMELENS_PREPUBLISH_RECORD.
# 7. Re-verifies remote tag object and draft asset IDs, then promotes by pinned numeric release ID.
# 8. Confirms published snapshot matches the verified record.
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
SOURCE_DIR="${2:-dist/release}"
RECORD_PATH="${NAMELENS_NAMELENS_PREPUBLISH_RECORD:-}"

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die "usage: $0 vX.Y.Z [source_dir]"
[[ -d "${SOURCE_DIR}" && ! -L "${SOURCE_DIR}" ]] ||
    die "source dir not found: ${SOURCE_DIR}"
[[ -n "${RECORD_PATH}" ]] ||
    die 'NAMELENS_NAMELENS_PREPUBLISH_RECORD is required (external evidence path)'
[[ ! -L "${RECORD_PATH}" ]] ||
    die "pre-publish record path must not be a symlink: ${RECORD_PATH}"

# 1. Verify signed tag against committed pins and remote annotated tag object
NAMELENS_NAMELENS_RELEASE_TAG="${TAG}" "${SCRIPT_DIR}/verify-pinned-tag.sh" --published
local_tag_obj="$(git rev-parse "refs/tags/${TAG}")"
local_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"
remote_tag_obj="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ -n "$remote_tag_obj" && "$remote_tag_obj" == "$local_tag_obj" ]] ||
    die "remote and local annotated tag objects do not match for ${TAG}"

# 2. Pin the exact numeric draft release ID (refuse if ambiguous or already published)
releases_json="$(release_gh api "repos/namelens/namelens/releases?per_page=100")"
draft_matches="$(jq -c --arg tag "$TAG" '[.[] | select(.tag_name == $tag and .draft == true)]' <<< "$releases_json")"
pub_count="$(jq --arg tag "$TAG" '[.[] | select(.tag_name == $tag and .draft == false)] | length' <<< "$releases_json")"
[[ "$pub_count" == "0" ]] || die "release ${TAG} is already published"
[[ "$(jq 'length' <<< "$draft_matches")" == "1" ]] ||
    die "expected exactly one draft release for ${TAG}"

draft_json="$(jq -c '.[0]' <<< "$draft_matches")"
draft_id="$(jq -r '.id' <<< "$draft_json")"
[[ "$draft_id" =~ ^[0-9]+$ ]] || die "invalid draft release ID: ${draft_id}"

# 3. Reconcile remote draft assets bidirectionally against tagged commit's declaration
expected_assets=()
for role in package manifest signature public-key anchor notes; do
    role_out="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${local_commit}" --list-role "$role" --tag "$TAG")"
    while IFS= read -r name; do
        [[ -n "$name" ]] && expected_assets+=("$name")
    done <<< "$role_out"
done

asset_id_snapshot="$(
    python3 - "$draft_json" "${expected_assets[@]}" << 'PY' || exit 1
import json, sys
rel = json.loads(sys.argv[1])
expected = sys.argv[2:]
remote_assets = rel.get("assets", [])
remote_names = [a["name"] for a in remote_assets]
if len(remote_names) != len(set(remote_names)):
    raise SystemExit("error: duplicate asset names found on remote draft release")
missing = sorted(set(expected) - set(remote_names))
extra = sorted(set(remote_names) - set(expected))
if missing or extra:
    raise SystemExit(f"error: draft asset mismatch (missing={missing}, extra={extra})")
print(json.dumps({a["name"]: a["id"] for a in remote_assets}, sort_keys=True))
PY
)"

# 4. Download every remote draft asset by pinned numeric asset ID into a clean temp dir
verify_dir="$(mktemp -d)"
trap 'rm -rf "$verify_dir"' EXIT

echo "→ Downloading ${#expected_assets[@]} remote draft asset(s) by pinned asset ID (release_id=${draft_id})..."
while IFS=$'\t' read -r name asset_id; do
    [[ -n "$name" && "$asset_id" =~ ^[0-9]+$ ]] || die "invalid remote draft asset entry"
    release_gh api -H "Accept: application/octet-stream" \
        "repos/namelens/namelens/releases/assets/${asset_id}" > "${verify_dir}/${name}"
done < <(jq -r '.assets[] | [.name, (.id | tostring)] | @tsv' <<< "$draft_json")

for name in "${expected_assets[@]}"; do
    [[ -f "${verify_dir}/${name}" && ! -L "${verify_dir}/${name}" ]] ||
        die "downloaded draft asset missing: ${name}"
    [[ -f "${SOURCE_DIR}/${name}" && ! -L "${SOURCE_DIR}/${name}" ]] ||
        die "local staged asset missing: ${SOURCE_DIR}/${name}"
    cmp -s "${SOURCE_DIR}/${name}" "${verify_dir}/${name}" ||
        die "byte mismatch between local ${SOURCE_DIR}/${name} and remote draft ${name}"
done

# 5. Exact declared checksum coverage + strict signature & tagged-identity verification
"${SCRIPT_DIR}/verify-checksums.sh" --commit "${local_commit}" "${verify_dir}"
"${SCRIPT_DIR}/release-verify-signatures.sh" --tag "${TAG}" "${verify_dir}"

# 6. Write pre-publish verification record BEFORE promoting the draft
mkdir -p "$(dirname "${RECORD_PATH}")"
python3 - "$RECORD_PATH" "$TAG" "$draft_id" "$local_tag_obj" "$local_commit" "$verify_dir" "${expected_assets[@]}" << 'PY'
import datetime, hashlib, json, pathlib, sys
rec_path, tag, release_id, tag_obj, commit, vdir = sys.argv[1:7]
names = sys.argv[7:]
digests = {}
for name in sorted(names):
    data = (pathlib.Path(vdir) / name).read_bytes()
    digests[name] = {
        "bytes": len(data),
        "sha256": hashlib.sha256(data).hexdigest(),
    }
record = {
    "schema_version": 1,
    "repository": "namelens/namelens",
    "tag": tag,
    "release_id": int(release_id),
    "tag_object": tag_obj,
    "commit": commit,
    "verified_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "asset_count": len(digests),
    "assets": digests,
}
pathlib.Path(rec_path).write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
PY
echo "✅ Wrote pre-publish verification record: ${RECORD_PATH}"

# 7. Re-verify remote tag object and draft asset-ID snapshot immediately before promotion
remote_tag_obj_2="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ "$remote_tag_obj_2" == "$local_tag_obj" ]] ||
    die "remote tag object changed during pre-publish verification"

recheck_json="$(release_gh api "repos/namelens/namelens/releases/${draft_id}")"
[[ "$(jq -r '.draft' <<< "$recheck_json")" == "true" && "$(jq -r '.tag_name' <<< "$recheck_json")" == "$TAG" ]] ||
    die "draft release ${draft_id} state changed before promotion"

recheck_snapshot="$(
    python3 - "$recheck_json" << 'PY'
import json, sys
rel = json.loads(sys.argv[1])
print(json.dumps({a["name"]: a["id"] for a in rel.get("assets", [])}, sort_keys=True))
PY
)"
[[ "$recheck_snapshot" == "$asset_id_snapshot" ]] ||
    die "draft release ${draft_id} assets changed during pre-publish verification"

echo "→ Promoting verified draft release ${draft_id} (${TAG}) to published..."
pub_json="$(release_gh api -X PATCH "repos/namelens/namelens/releases/${draft_id}" \
    -f "tag_name=${TAG}" \
    -F draft=false \
    -F prerelease=false \
    -f make_latest=true)"

# 8. Verify published snapshot matches pinned release ID, tag_name, remote tag object, asset-ID snapshot, and immutability
[[ "$(jq -r '.draft' <<< "$pub_json")" == "false" && "$(jq -r '.id' <<< "$pub_json")" == "$draft_id" && "$(jq -r '.tag_name' <<< "$pub_json")" == "$TAG" ]] ||
    die "release ${draft_id} did not promote cleanly with expected tag ${TAG}"
[[ "$(jq -r '.immutable' <<< "$pub_json")" == "true" ]] ||
    die "published release ${draft_id} does not report immutable=true (enable immutable releases on namelens/namelens)"
remote_tag_obj_3="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ "$remote_tag_obj_3" == "$local_tag_obj" ]] ||
    die "remote tag object changed after promotion"
pub_snapshot="$(
    python3 - "$pub_json" << 'PY'
import json, sys
rel = json.loads(sys.argv[1])
print(json.dumps({a["name"]: a["id"] for a in rel.get("assets", [])}, sort_keys=True))
PY
)"
[[ "$pub_snapshot" == "$asset_id_snapshot" ]] ||
    die "published release ${draft_id} asset snapshot differs from verified draft"

echo "✅ Release ${TAG} (id=${draft_id}) verified and published"
