#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Upload declared provenance assets to the DRAFT GitHub Release (PDR-0010).
# Does NOT publish / undraft the release — use scripts/release-publish.sh after
# byte-verifying the remote draft.
set -euo pipefail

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

# Confirm the target release exists and is still a draft
is_draft="$(release_gh release view "${TAG}" --repo namelens/namelens --json isDraft --jq '.isDraft' 2> /dev/null || true)"
[[ "$is_draft" == "true" ]] ||
    die "release ${TAG} must exist as a DRAFT before uploading provenance (run 'make release-create-draft' first)"

assets=()
for role in manifest signature public-key anchor notes; do
    role_out="$(python3 "${SCRIPT_DIR}/release-assets.py" --list-role "$role" --tag "$TAG")"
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
