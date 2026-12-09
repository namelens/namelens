#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Maintainer-only: create a draft GitHub Release for a verified signed tag and
# attach the declared package binaries (PDR-0010). Does NOT publish.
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

# Verify signed tag against committed pins and bind local + remote annotated tag objects
NAMELENS_NAMELENS_RELEASE_TAG="${TAG}" "${SCRIPT_DIR}/verify-pinned-tag.sh" --published
local_tag_obj="$(git rev-parse "refs/tags/${TAG}")"
tag_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"
remote_tag_obj="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ -n "$remote_tag_obj" && "$remote_tag_obj" == "$local_tag_obj" ]] ||
    die "remote annotated tag object (${remote_tag_obj:-absent}) differs from local (${local_tag_obj})"

# Refuse if any release (draft or published) already exists for this tag
releases_json="$(release_gh api "repos/namelens/namelens/releases?per_page=100")"
existing_count="$(jq --arg tag "$TAG" '[.[] | select(.tag_name == $tag)] | length' <<< "$releases_json")"
[[ "$existing_count" == "0" ]] ||
    die "release ${TAG} already exists on namelens/namelens (count=${existing_count}); inspect or recover explicitly before retrying"

pkg_output="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${tag_commit}" --list-role package)"
packages=()
while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && packages+=("${SOURCE_DIR}/${pkg}")
done <<< "$pkg_output"
[[ "${#packages[@]}" -gt 0 ]] || die 'no package assets declared'

for f in "${packages[@]}"; do
    [[ -f "$f" && -s "$f" && ! -L "$f" ]] || die "declared package asset missing: $f"
done

notes_file="${SOURCE_DIR}/release-notes-${TAG}.md"
notes_args=(--notes "Release ${TAG}")
if [[ -f "$notes_file" && ! -L "$notes_file" ]]; then
    notes_args=(--notes-file "$notes_file")
fi

echo "→ Creating DRAFT release ${TAG} on namelens/namelens with ${#packages[@]} package binary(ies)..."
release_gh release create "${TAG}" \
    --repo namelens/namelens \
    --draft \
    --verify-tag \
    --title "namelens ${TAG}" \
    "${notes_args[@]}" \
    "${packages[@]}"

echo "✅ Draft release ${TAG} created (not yet published)"
