#!/usr/bin/env bash

set -euo pipefail

SINGLE_ASSET=""
if [ "${1:-}" = "--single" ]; then
    SINGLE_ASSET="${2:-}"
    if [ -z "${SINGLE_ASSET}" ]; then
        echo "usage: $0 [--single <declared_package>] [dir] <binary_name>" >&2
        exit 1
    fi
    shift 2
fi

DIR=${1:-dist/release}
BINARY_NAME=${2:-}

if [ -z "${BINARY_NAME}" ]; then
    echo "usage: $0 [--single <declared_package>] [dir] <binary_name>" >&2
    exit 1
fi

if [ ! -d "${DIR}" ]; then
    echo "error: directory ${DIR} not found" >&2
    exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
# Capture producer output first so non-zero exit status is never swallowed.
pkg_output="$(python3 "${SCRIPT_DIR}/release-assets.py" --list-role package)"
declared_packages=()
while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && declared_packages+=("$pkg")
done <<< "$pkg_output"

if [ "${#declared_packages[@]}" -eq 0 ]; then
    echo "error: no package assets declared in config/release/release-assets.json" >&2
    exit 1
fi

packages=()
if [ -n "${SINGLE_ASSET}" ]; then
    found=0
    for pkg in "${declared_packages[@]}"; do
        if [ "${pkg}" = "${SINGLE_ASSET}" ]; then
            found=1
            break
        fi
    done
    if [ "${found}" -ne 1 ]; then
        echo "error: --single asset '${SINGLE_ASSET}' is not a declared package asset" >&2
        exit 1
    fi
    packages=("${SINGLE_ASSET}")
else
    packages=("${declared_packages[@]}")
fi

cd "${DIR}"

# Remove any old checksum files
rm -f SHA256SUMS SHA256SUMS.* SHA512SUMS SHA512SUMS.*

# Verify all target package assets exist (prevents hashing exported keys or partial sets)
for pkg in "${packages[@]}"; do
    if [ ! -f "${pkg}" ] || [ -L "${pkg}" ]; then
        echo "error: declared package asset missing or symlink: ${DIR}/${pkg}" >&2
        exit 1
    fi
done

if command -v sha256sum > /dev/null 2>&1; then
    sha256sum -- "${packages[@]}" > SHA256SUMS
    sha512sum -- "${packages[@]}" > SHA512SUMS
else
    shasum -a 256 -- "${packages[@]}" > SHA256SUMS
    shasum -a 512 -- "${packages[@]}" > SHA512SUMS
fi

echo "✅ Wrote ${DIR}/SHA256SUMS and ${DIR}/SHA512SUMS (${#packages[@]} declared package asset(s))"
