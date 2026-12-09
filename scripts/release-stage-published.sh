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

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die "usage: $0 vX.Y.Z [dest_dir]"

[[ "$(git cat-file -t "refs/tags/$TAG" 2> /dev/null || true)" == tag ]] ||
    die "annotated tag $TAG not found locally"
tag_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"

rel_json="$(release_gh release view "${TAG}" --repo namelens/namelens --json tagName,isDraft,isPrerelease,assets)" ||
    die "published release ${TAG} not found"
[[ "$(jq -r '.isDraft' <<< "$rel_json")" == "false" ]] ||
    die "release ${TAG} is still a draft"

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
missing = sorted(set(expected) - set(remote_names))
extra = sorted(set(remote_names) - set(expected))
if missing or extra:
    raise SystemExit(f"error: published asset mismatch (missing={missing}, extra={extra})")
PY

rm -rf "${DEST_DIR}"
mkdir -p "${DEST_DIR}"
release_gh release download "${TAG}" --repo namelens/namelens --dir "${DEST_DIR}"

# Verify published identity files match the tagged commit byte-for-byte
committed_tmp="$(mktemp -d)"
trap 'rm -rf "$committed_tmp"' EXIT
"${SCRIPT_DIR}/release-stage-tagged-pubkeys.sh" "${TAG}" "${committed_tmp}" > /dev/null

for identity_file in \
    namelens-minisign.pub \
    namelens-release-signing-key.asc \
    expected-fingerprints.txt \
    expected-fingerprints.ndjson; do
    cmp -s "${committed_tmp}/${identity_file}" "${DEST_DIR}/${identity_file}" ||
        die "published ${identity_file} differs from tagged commit ${TAG} (${tag_commit})"
done

"${SCRIPT_DIR}/verify-checksums.sh" "${DEST_DIR}"
"${SCRIPT_DIR}/release-verify-signatures.sh" "${DEST_DIR}"

echo "✅ Clean-room verification of published release ${TAG} passed (${#expected_assets[@]} assets)"
