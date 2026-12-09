#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Fail-closed verification of all four manifest signatures and both public keys
# against committed/staged anchors (PDR-0008 + PDR-0010).
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
# shellcheck source=scripts/release-decernor.sh
source "${SCRIPT_DIR}/release-decernor.sh"

die() {
    echo "error: $*" >&2
    exit 1
}

DIR="${1:-dist/release}"
[[ -d "$DIR" && ! -L "$DIR" ]] || die "release directory not found or is a symlink: $DIR"

resolve_release_decernor ceremony || die 'trusted Decernor identity/version check failed'

required_files=(
    SHA256SUMS
    SHA512SUMS
    SHA256SUMS.asc
    SHA256SUMS.minisig
    SHA512SUMS.asc
    SHA512SUMS.minisig
    namelens-minisign.pub
    namelens-release-signing-key.asc
    expected-fingerprints.txt
    expected-fingerprints.ndjson
)
for f in "${required_files[@]}"; do
    [[ -f "${DIR}/${f}" && -s "${DIR}/${f}" && ! -L "${DIR}/${f}" ]] ||
        die "required verification file missing or symlink: ${DIR}/${f}"
done

"$RELEASE_DECERNOR_BIN" fingerprint verify \
    --anchors "${DIR}/expected-fingerprints.txt" \
    --anchors-ndjson "${DIR}/expected-fingerprints.ndjson" \
    --gpg "${DIR}/namelens-release-signing-key.asc" \
    --minisign "${DIR}/namelens-minisign.pub" > /dev/null ||
    die 'staged public keys do not match staged fingerprint anchors'

keyring="$(mktemp -d)"
trap 'gpgconf --homedir "$keyring" --kill all > /dev/null 2>&1 || true; rm -rf "$keyring"' EXIT
chmod 700 "$keyring"

GNUPGHOME="$keyring" gpg --batch --quiet --import "${DIR}/namelens-release-signing-key.asc" ||
    die 'failed to import staged PGP public key into isolated keyring'

for manifest in SHA256SUMS SHA512SUMS; do
    GNUPGHOME="$keyring" gpg --batch --verify "${DIR}/${manifest}.asc" "${DIR}/${manifest}" > /dev/null 2>&1 ||
        die "PGP signature verification failed for ${manifest}.asc"
    minisign -Vm "${DIR}/${manifest}" -p "${DIR}/namelens-minisign.pub" > /dev/null 2>&1 ||
        die "minisign signature verification failed for ${manifest}.minisig"
done

echo "[ok] all four manifest signatures and both public keys verified (fail-closed) in ${DIR}"
