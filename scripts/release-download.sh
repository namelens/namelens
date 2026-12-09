#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Download CI-built package artifacts from the verified read-only Release workflow run (PDR-0010).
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
DEST_DIR="${2:-dist/release}"
RUN_ID="${NAMELENS_NAMELENS_RELEASE_RUN_ID:-}"
RUN_ATTEMPT="${NAMELENS_NAMELENS_RELEASE_RUN_ATTEMPT:-}"

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die "usage: $0 vX.Y.Z [dest_dir] (with NAMELENS_NAMELENS_RELEASE_RUN_ID and NAMELENS_NAMELENS_RELEASE_RUN_ATTEMPT set)"
[[ "$RUN_ID" =~ ^[0-9]+$ ]] ||
    die 'NAMELENS_NAMELENS_RELEASE_RUN_ID is required (run `eval "$(make -s release-find-run)"`)'
[[ "$RUN_ATTEMPT" =~ ^[0-9]+$ ]] ||
    die 'NAMELENS_NAMELENS_RELEASE_RUN_ATTEMPT is required (run `eval "$(make -s release-find-run)"`)'

[[ "$(git cat-file -t "refs/tags/$TAG" 2> /dev/null || true)" == tag ]] ||
    die "annotated tag $TAG not found locally"
tag_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"

run_json="$(release_gh api "repos/namelens/namelens/actions/runs/${RUN_ID}/attempts/${RUN_ATTEMPT}")" ||
    die "unable to fetch workflow run ${RUN_ID} attempt ${RUN_ATTEMPT}"
jq -e --arg tag "$TAG" --arg sha "$tag_commit" --argjson attempt "$RUN_ATTEMPT" '
  .path == ".github/workflows/release.yml"
  and .event == "push"
  and .repository.full_name == "namelens/namelens"
  and .head_branch == $tag
  and .head_sha == $sha
  and .run_attempt == $attempt
  and .status == "completed"
  and .conclusion == "success"
' <<< "$run_json" > /dev/null ||
    die "workflow run ${RUN_ID} attempt ${RUN_ATTEMPT} failed release.yml/push/tag/commit/success verification"

pkg_output="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${tag_commit}" --list-role package)"
packages=()
while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && packages+=("$pkg")
done <<< "$pkg_output"
[[ "${#packages[@]}" -gt 0 ]] || die 'no package assets declared'

mkdir -p "${DEST_DIR}"
[[ ! -L "${DEST_DIR}" ]] || die "destination must not be a symlink: ${DEST_DIR}"

# Download and validate the complete artifact set in temp staging BEFORE mutating DEST_DIR.
stage_tmp="$(mktemp -d)"
trap 'rm -rf "$stage_tmp"' EXIT

echo "→ Downloading ${#packages[@]} verified CI artifact(s) from run ${RUN_ID} (attempt ${RUN_ATTEMPT}) for ${TAG}..."
for pkg in "${packages[@]}"; do
    release_gh run download "${RUN_ID}" --repo namelens/namelens --name "${pkg}" --dir "${stage_tmp}/${pkg}"
    [[ -f "${stage_tmp}/${pkg}/${pkg}" && -s "${stage_tmp}/${pkg}/${pkg}" && ! -L "${stage_tmp}/${pkg}/${pkg}" ]] ||
        die "downloaded artifact ${pkg} missing expected non-empty binary ${pkg}"
done

# All packages verified in temp staging: invalidate any stale manifests/signatures, then promote all.
rm -f "${DEST_DIR}/SHA256SUMS" "${DEST_DIR}/SHA256SUMS."* "${DEST_DIR}/SHA512SUMS" "${DEST_DIR}/SHA512SUMS."*
for pkg in "${packages[@]}"; do
    [[ ! -L "${DEST_DIR}/${pkg}" ]] || die "destination file must not be a symlink: ${DEST_DIR}/${pkg}"
    cp "${stage_tmp}/${pkg}/${pkg}" "${DEST_DIR}/${pkg}"
done

echo "✅ Downloaded ${#packages[@]} verified package artifact(s) into ${DEST_DIR}"
