#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Upload declared provenance assets to the DRAFT GitHub Release (PDR-0010).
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

# Confirm exactly one DRAFT release exists for this tag (refuse published or ambiguous)
releases_json="$(release_gh api "repos/namelens/namelens/releases?per_page=100")"
draft_count="$(jq --arg tag "$TAG" '[.[] | select(.tag_name == $tag and .draft == true)] | length' <<< "$releases_json")"
pub_count="$(jq --arg tag "$TAG" '[.[] | select(.tag_name == $tag and .draft == false)] | length' <<< "$releases_json")"
[[ "$pub_count" == "0" ]] || die "release ${TAG} is already published"
[[ "$draft_count" == "1" ]] ||
    die "expected exactly one DRAFT release for ${TAG} (found ${draft_count}; run 'make release-create-draft' first)"

assets=()
for role in manifest signature public-key anchor notes; do
    role_out="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${tag_commit}" --list-role "$role" --tag "$TAG")"
    while IFS= read -r name; do
        [[ -n "$name" ]] || continue
        path="${SOURCE_DIR}/${name}"
        [[ -f "$path" && -s "$path" && ! -L "$path" ]] ||
            die "required provenance asset missing or empty: ${path}"
        assets+=("$path")
    done <<< "$role_out"
done

[[ "${#assets[@]}" -gt 0 ]] || die "no provenance assets resolved for ${TAG}"

echo "→ Uploading ${#assets[@]} declared provenance asset(s) to DRAFT release ${TAG}..."
release_gh release upload "${TAG}" --repo namelens/namelens "${assets[@]}"

echo "✅ Uploaded ${#assets[@]} provenance asset(s) to DRAFT ${TAG} (still draft; run 'make release-publish' to verify and publish)"
