#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Fail-closed verification of all four manifest signatures and both public keys
# against committed/staged anchors, enforcing exact signing subkey and rejecting
# expired/revoked/primary-key signatures (PDR-0008 + PDR-0010).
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
ROOT="$(cd "${SCRIPT_DIR}/.." && pwd -P)"
# shellcheck source=scripts/release-decernor.sh
source "${SCRIPT_DIR}/release-decernor.sh"

die() {
    echo "error: $*" >&2
    exit 1
}

TAG=""
if [ "${1:-}" = "--tag" ]; then
    TAG="${2:-}"
    [[ "$TAG" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] ||
        die 'usage: release-verify-signatures.sh [--tag vX.Y.Z] [dir]'
    shift 2
fi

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

work="$(mktemp -d)"
trap 'gpgconf --homedir "$work/gnupg" --kill all > /dev/null 2>&1 || true; rm -rf "$work"' EXIT
chmod 700 "$work"

# When --tag is given, compare all four identity files byte-for-byte against
# the verified tagged commit and read signing-subkey.txt from that commit.
if [[ -n "$TAG" ]]; then
    "${SCRIPT_DIR}/release-stage-tagged-pubkeys.sh" "$TAG" "$work" > /dev/null
    for identity_file in \
        namelens-minisign.pub \
        namelens-release-signing-key.asc \
        expected-fingerprints.txt \
        expected-fingerprints.ndjson; do
        cmp -s "${work}/${identity_file}" "${DIR}/${identity_file}" ||
            die "staged ${identity_file} differs from committed blob in ${TAG}"
    done
    tag_commit="$(git --no-replace-objects -C "$ROOT" rev-parse --verify --quiet "refs/tags/${TAG}^{commit}")" ||
        die "cannot peel tagged commit ${TAG}"
    committed_subkey="$(git --no-replace-objects -C "$ROOT" cat-file blob "${tag_commit}:config/release/signing-subkey.txt" | tr -d '\r\n')"
else
    committed_subkey="$(tr -d '\r\n' < "${ROOT}/config/release/signing-subkey.txt")"
fi

[[ "$committed_subkey" =~ ^[0-9A-F]{40}$ ]] || die 'committed signing-subkey.txt malformed'

"$RELEASE_DECERNOR_BIN" fingerprint verify \
    --anchors "${DIR}/expected-fingerprints.txt" \
    --anchors-ndjson "${DIR}/expected-fingerprints.ndjson" \
    --gpg "${DIR}/namelens-release-signing-key.asc" \
    --minisign "${DIR}/namelens-minisign.pub" > /dev/null ||
    die 'staged public keys do not match staged fingerprint anchors'

primary="$(awk '$1=="gpg" {print $2}' "${DIR}/expected-fingerprints.txt")"
[[ "$primary" =~ ^[0-9A-F]{40}$ ]] || die 'primary GPG anchor malformed'

mkdir -m 700 "$work/gnupg"
GNUPGHOME="$work/gnupg" gpg --batch --quiet --import "${DIR}/namelens-release-signing-key.asc" ||
    die 'failed to import staged PGP public key into isolated keyring'

[[ "$(GNUPGHOME="$work/gnupg" gpg --batch --with-colons --list-keys | awk -F: '$1=="pub" {c++} END {print c+0}')" == 1 ]] ||
    die 'staged PGP key must hold exactly one primary key'
pinned_primary="$(GNUPGHOME="$work/gnupg" gpg --batch --with-colons --fingerprint --list-keys | awk -F: '$1=="fpr" {print $10; exit}')"
[[ "$pinned_primary" == "$primary" ]] || die 'staged PGP key primary differs from anchor'

signing_subkeys="$(GNUPGHOME="$work/gnupg" gpg --batch --with-colons --with-subkey-fingerprint --list-keys |
    awk -F: '$1=="sub" {s=1; cap=$12; next} s && $1=="fpr" {if (cap ~ /s/) print $10; s=0}')"
[[ -n "$signing_subkeys" && "$(printf '%s\n' "$signing_subkeys" | wc -l | tr -d ' ')" == 1 ]] ||
    die 'staged PGP key must hold exactly one signing subkey'
[[ "$signing_subkeys" == "$committed_subkey" && "$signing_subkeys" != "$primary" ]] ||
    die 'staged PGP signing subkey does not match committed signing-subkey.txt'

for manifest in SHA256SUMS SHA512SUMS; do
    status_file="${work}/${manifest}.status"
    GNUPGHOME="$work/gnupg" gpg --batch --status-fd 1 --verify "${DIR}/${manifest}.asc" "${DIR}/${manifest}" > "$status_file" 2> /dev/null ||
        die "PGP signature verification failed for ${manifest}.asc"
    awk -v primary="$primary" -v permitted="$committed_subkey" '
      $1=="[GNUPG:]" && $2=="VALIDSIG" { valid++; subkey=$3; signer_primary=$NF }
      $1=="[GNUPG:]" && $2=="GOODSIG"  { good++ }
      $1=="[GNUPG:]" && $2 ~ /^(EXPKEYSIG|EXPSIG|REVKEYSIG|KEYREVOKED|BADSIG|ERRSIG)$/ { bad++ }
      END {
        if (bad || good!=1 || valid!=1 || signer_primary!=primary || subkey==primary || subkey!=permitted) exit 1
      }
    ' "$status_file" || die "PGP signing policy check failed for ${manifest}.asc (subkey/expiry/revocation)"

    minisign -Vm "${DIR}/${manifest}" -p "${DIR}/namelens-minisign.pub" > /dev/null 2>&1 ||
        die "minisign signature verification failed for ${manifest}.minisig"
done

echo "[ok] all four manifest signatures, signing subkey policy, and both public keys verified (fail-closed) in ${DIR}"
