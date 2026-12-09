#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# PDR-0010 staged pre-publish verification and promotion:
# 1. Reconciles remote draft assets bidirectionally against config/release/release-assets.json.
# 2. Downloads every remote draft asset into a clean temp dir and byte-compares against local dist/release/.
# 3. Verifies checksums, all four manifest signatures, and Decernor fingerprint anchors on the downloaded draft.
# 4. Writes the pre-publish verification record to NAMELENS_NAMELENS_PREPUBLISH_RECORD.
# 5. Promotes the draft to published (--draft=false --prerelease=false --latest) and confirms published state.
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

# Verify local+remote annotated tag object
[[ "$(git cat-file -t "refs/tags/$TAG" 2> /dev/null || true)" == tag ]] ||
    die "annotated tag $TAG not found locally"
local_tag_obj="$(git rev-parse "refs/tags/${TAG}")"
local_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"
remote_tag_obj="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ -n "$remote_tag_obj" && "$remote_tag_obj" == "$local_tag_obj" ]] ||
    die "remote and local annotated tag objects do not match for ${TAG}"

# Fetch draft release metadata
rel_json="$(release_gh release view "${TAG}" --repo namelens/namelens --json tagName,isDraft,isPrerelease,url,assets)" ||
    die "draft release ${TAG} not found on namelens/namelens"
is_draft="$(jq -r '.isDraft' <<< "$rel_json")"
[[ "$is_draft" == "true" ]] || die "release ${TAG} is not a draft (isDraft=${is_draft})"

# Reconcile remote draft assets bidirectionally against declared set
expected_assets=()
for role in package manifest signature public-key anchor notes; do
    role_out="$(python3 "${SCRIPT_DIR}/release-assets.py" --list-role "$role" --tag "$TAG")"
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
    raise SystemExit("error: duplicate asset names found on remote draft release")
missing = sorted(set(expected) - set(remote_names))
extra = sorted(set(remote_names) - set(expected))
if missing or extra:
    raise SystemExit(f"error: draft asset mismatch (missing={missing}, extra={extra})")
PY

# Download remote draft into a clean temp dir and verify byte-for-byte + checksums + signatures
verify_dir="$(mktemp -d)"
trap 'rm -rf "$verify_dir"' EXIT

echo "→ Downloading ${#expected_assets[@]} remote draft asset(s) for pre-publish verification..."
release_gh release download "${TAG}" --repo namelens/namelens --dir "${verify_dir}"

for name in "${expected_assets[@]}"; do
    [[ -f "${verify_dir}/${name}" && ! -L "${verify_dir}/${name}" ]] ||
        die "downloaded draft asset missing: ${name}"
    [[ -f "${SOURCE_DIR}/${name}" && ! -L "${SOURCE_DIR}/${name}" ]] ||
        die "local staged asset missing: ${SOURCE_DIR}/${name}"
    cmp -s "${SOURCE_DIR}/${name}" "${verify_dir}/${name}" ||
        die "byte mismatch between local ${SOURCE_DIR}/${name} and remote draft ${name}"
done

"${SCRIPT_DIR}/verify-checksums.sh" "${verify_dir}"
"${SCRIPT_DIR}/release-verify-signatures.sh" "${verify_dir}"

# Write pre-publish verification record BEFORE promoting the draft
mkdir -p "$(dirname "${RECORD_PATH}")"
python3 - "$RECORD_PATH" "$TAG" "$local_tag_obj" "$local_commit" "$verify_dir" "${expected_assets[@]}" << 'PY'
import datetime, hashlib, json, pathlib, sys
rec_path, tag, tag_obj, commit, vdir = sys.argv[1:6]
names = sys.argv[6:]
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
    "tag_object": tag_obj,
    "commit": commit,
    "verified_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "asset_count": len(digests),
    "assets": digests,
}
pathlib.Path(rec_path).write_text(json.dumps(record, indent=2) + "\n", encoding="utf-8")
PY
echo "✅ Wrote pre-publish verification record: ${RECORD_PATH}"

echo "→ Promoting verified draft ${TAG} to published release..."
release_gh release edit "${TAG}" --repo namelens/namelens --draft=false --prerelease=false --latest

pub_draft="$(release_gh release view "${TAG}" --repo namelens/namelens --json isDraft --jq '.isDraft')"
[[ "$pub_draft" == "false" ]] || die "release ${TAG} remained draft after publish attempt"

echo "✅ Release ${TAG} verified and published"
