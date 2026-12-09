#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Discover the completed successful release.yml workflow run for the verified tag.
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

tag="${NAMELENS_NAMELENS_RELEASE_TAG:-}"
[[ "$tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
    die 'NAMELENS_NAMELENS_RELEASE_TAG (canonical vX.Y.Z) is required'

[[ "$(git cat-file -t "refs/tags/$tag" 2> /dev/null || true)" == tag ]] ||
    die "annotated tag $tag not found locally"
tag_commit="$(git rev-parse "refs/tags/${tag}^{commit}")"

runs_json="$(release_gh api "repos/namelens/namelens/actions/workflows/release.yml/runs?event=push&branch=${tag}&per_page=20")"
match="$(jq -c --arg sha "$tag_commit" --arg tag "$tag" '
  [ .workflow_runs[]
    | select(.head_branch == $tag and .head_sha == $sha and .status == "completed" and .conclusion == "success")
  ] | sort_by(.run_number, .run_attempt) | last // empty
' <<< "$runs_json")"

[[ -n "$match" ]] || die "no completed successful release.yml run found for $tag ($tag_commit)"

run_id="$(jq -r '.id' <<< "$match")"
run_attempt="$(jq -r '.run_attempt' <<< "$match")"
run_url="$(jq -r '.html_url' <<< "$match")"

echo "# Verified release.yml run for ${tag} (${tag_commit}): ${run_url}" >&2
printf 'export NAMELENS_NAMELENS_RELEASE_RUN_ID=%s NAMELENS_NAMELENS_RELEASE_RUN_ATTEMPT=%s\n' "$run_id" "$run_attempt"
