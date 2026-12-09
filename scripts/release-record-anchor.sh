#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Verify the published signed tag locally and remotely, and record the external
# ceremony anchor file (NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE).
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

TAG="${NAMELENS_NAMELENS_RELEASE_TAG:-}"
ANCHOR_FILE="${NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE:-}"

[[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die 'NAMELENS_NAMELENS_RELEASE_TAG (canonical vX.Y.Z) is required'
[[ -n "${ANCHOR_FILE}" ]] ||
    die 'NAMELENS_NAMELENS_RELEASE_ANCHOR_FILE is required'
[[ ! -L "${ANCHOR_FILE}" ]] ||
    die "anchor file must not be a symlink: ${ANCHOR_FILE}"

"${SCRIPT_DIR}/verify-pinned-tag.sh" --published

local_obj="$(git rev-parse "refs/tags/${TAG}")"
local_commit="$(git rev-parse "refs/tags/${TAG}^{commit}")"
remote_obj="$(release_gh api "repos/namelens/namelens/git/ref/tags/${TAG}" --jq 'select(.object.type == "tag") | .object.sha' 2> /dev/null || true)"
[[ -n "$remote_obj" && "$remote_obj" == "$local_obj" ]] ||
    die "remote tag object (${remote_obj:-absent}) differs from local (${local_obj})"

mkdir -p "$(dirname "${ANCHOR_FILE}")"
cat > "${ANCHOR_FILE}" << EOF
repository=namelens/namelens
tag=${TAG}
tag_object=${local_obj}
commit=${local_commit}
recorded_at=$(date -u +"%Y-%m-%dT%H:%M:%SZ")
EOF

echo "✅ Recorded ceremony anchor: ${ANCHOR_FILE}"
