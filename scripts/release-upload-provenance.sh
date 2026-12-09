#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Upload declared provenance assets to the pinned DRAFT GitHub Release ID (PDR-0010).
# Does NOT publish / undraft the release — use scripts/release-publish.sh after
# byte-verifying the remote draft.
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

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die "usage: $0 vX.Y.Z [source_dir]"
[[ -d "${SOURCE_DIR}" && ! -L "${SOURCE_DIR}" ]] ||
    die "source dir not found: ${SOURCE_DIR}"

[[ "$(git cat-file -t "refs/tags/$TAG" 2> /dev/null || true)" == tag ]] ||
    die "annotated tag $TAG not found locally"
tag_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"

# Pin exact numeric DRAFT release ID (refuse published or ambiguous)
releases_json="$(release_gh api "repos/namelens/namelens/releases?per_page=100")"
draft_matches="$(jq -c --arg tag "$TAG" '[.[] | select(.tag_name == $tag and .draft == true)]' <<< "$releases_json")"
pub_count="$(jq --arg tag "$TAG" '[.[] | select(.tag_name == $tag and .draft == false)] | length' <<< "$releases_json")"
[[ "$pub_count" == "0" ]] || die "release ${TAG} is already published"
[[ "$(jq 'length' <<< "$draft_matches")" == "1" ]] ||
    die "expected exactly one DRAFT release for ${TAG} (run 'make release-create-draft' first)"
draft_id="$(jq -r '.[0].id' <<< "$draft_matches")"
[[ "$draft_id" =~ ^[0-9]+$ ]] || die "invalid draft release ID: ${draft_id}"

assets=()
for role in manifest signature public-key anchor notes; do
    role_out="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${tag_commit}" --list-role "$role" --tag "$TAG")"
    while IFS= read -r name; do
        [[ -n "$name" ]] || continue
        path="${SOURCE_DIR}/${name}"
        [[ -f "$path" && -s "$path" && ! -L "$path" ]] ||
            die "required provenance asset missing or empty: ${path}"
        assets+=("${name}:${path}")
    done <<< "$role_out"
done

[[ "${#assets[@]}" -gt 0 ]] || die "no provenance assets resolved for ${TAG}"

echo "→ Uploading ${#assets[@]} declared provenance asset(s) to pinned DRAFT release ${draft_id} (${TAG})..."
for entry in "${assets[@]}"; do
    name="${entry%%:*}"
    path="${entry#*:}"
    release_gh api -X POST \
        -H "Content-Type: application/octet-stream" \
        --input "${path}" \
        "https://uploads.github.com/repos/namelens/namelens/releases/${draft_id}/assets?name=${name}" > /dev/null
done

echo "✅ Uploaded ${#assets[@]} provenance asset(s) to DRAFT ${draft_id} (${TAG}); run 'make release-publish' to verify and publish"
