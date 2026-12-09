#!/usr/bin/env bash

set -euo pipefail

DIR=${1:-dist/release}
BINARY_NAME=${2:-}

if [ -z "${BINARY_NAME}" ]; then
    echo "usage: $0 [dir] <binary_name>" >&2
    exit 1
fi

if [ ! -d "${DIR}" ]; then
    echo "error: directory ${DIR} not found" >&2
    exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
packages=()
while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && packages+=("$pkg")
done < <(python3 "${SCRIPT_DIR}/release-assets.py" --list-role package)

if [ "${#packages[@]}" -eq 0 ]; then
    echo "error: no package assets declared in config/release/release-assets.json" >&2
    exit 1
fi

cd "${DIR}"

# Remove any old checksum files
rm -f SHA256SUMS SHA256SUMS.* SHA512SUMS SHA512SUMS.*

# Verify all declared package assets exist (prevents hashing exported keys or partial sets)
for pkg in "${packages[@]}"; do
    if [ ! -f "${pkg}" ] || [ -L "${pkg}" ]; then
        echo "error: declared package asset missing or symlink: ${DIR}/${pkg}" >&2
        exit 1
    fi
done

if command -v sha256sum > /dev/null 2>&1; then
    sha256sum "${packages[@]}" > SHA256SUMS
    sha512sum "${packages[@]}" > SHA512SUMS
else
    shasum -a 256 "${packages[@]}" > SHA256SUMS
    shasum -a 512 "${packages[@]}" > SHA512SUMS
fi

echo "✅ Wrote ${DIR}/SHA256SUMS and ${DIR}/SHA512SUMS (${#packages[@]} declared package assets)"
