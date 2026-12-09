#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Download CI-built package artifacts from the verified read-only Release workflow run (PDR-0010).
# Binds artifact selection to the exact verified run attempt via attempt-qualified names
# and pinned numeric artifact IDs.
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

# Resolve pinned numeric artifact IDs for attempt-qualified artifact names (<pkg>-a<attempt>)
artifacts_json="$(release_gh api "repos/namelens/namelens/actions/runs/${RUN_ID}/artifacts?per_page=100")"

mkdir -p "${DEST_DIR}"
[[ ! -L "${DEST_DIR}" ]] || die "destination must not be a symlink: ${DEST_DIR}"

stage_tmp="$(mktemp -d)"
trap 'rm -rf "$stage_tmp"' EXIT

echo "→ Downloading ${#packages[@]} verified CI artifact(s) by pinned ID from run ${RUN_ID} (attempt ${RUN_ATTEMPT})..."
for pkg in "${packages[@]}"; do
    expected_name="${pkg}-a${RUN_ATTEMPT}"
    matches="$(jq -c --arg name "$expected_name" '[.artifacts[] | select(.name == $name and .expired == false)]' <<< "$artifacts_json")"
    [[ "$(jq 'length' <<< "$matches")" == "1" ]] ||
        die "expected exactly one active artifact named ${expected_name} on run ${RUN_ID}"
    art_id="$(jq -r '.[0].id' <<< "$matches")"
    [[ "$art_id" =~ ^[0-9]+$ ]] || die "invalid artifact ID for ${expected_name}"

    zip_path="${stage_tmp}/${pkg}.zip"
    extract_dir="${stage_tmp}/${pkg}"
    mkdir -p "$extract_dir"
    release_gh api "repos/namelens/namelens/actions/artifacts/${art_id}/zip" > "$zip_path"
    unzip -q -o "$zip_path" -d "$extract_dir"
    [[ -f "${extract_dir}/${pkg}" && -s "${extract_dir}/${pkg}" && ! -L "${extract_dir}/${pkg}" ]] ||
        die "downloaded artifact ${expected_name} (id=${art_id}) missing expected non-empty binary ${pkg}"
done

# Re-check that the run's latest attempt has not changed before promoting packages
latest_attempt="$(release_gh api "repos/namelens/namelens/actions/runs/${RUN_ID}" --jq '.run_attempt')"
[[ "$latest_attempt" == "$RUN_ATTEMPT" ]] ||
    die "workflow run ${RUN_ID} attempt changed during download (expected ${RUN_ATTEMPT}, got ${latest_attempt})"

# Invalidate stale manifests/signatures and promote all verified packages atomically
rm -f "${DEST_DIR}/SHA256SUMS" "${DEST_DIR}/SHA256SUMS."* "${DEST_DIR}/SHA512SUMS" "${DEST_DIR}/SHA512SUMS."*
for pkg in "${packages[@]}"; do
    [[ ! -L "${DEST_DIR}/${pkg}" ]] || die "destination file must not be a symlink: ${DEST_DIR}/${pkg}"
    cp "${stage_tmp}/${pkg}/${pkg}" "${DEST_DIR}/${pkg}"
done

echo "✅ Downloaded ${#packages[@]} verified package artifact(s) into ${DEST_DIR}"
