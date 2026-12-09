#!/usr/bin/env bash
# Verify SHA256SUMS and SHA512SUMS against artifacts AND enforce exact
# declared package coverage (no missing, duplicate, or extra entries).
set -euo pipefail

COMMIT=""
if [ "${1:-}" = "--commit" ]; then
    COMMIT="${2:-}"
    if [ -z "${COMMIT}" ]; then
        echo "usage: $0 [--commit <rev>] [dir]" >&2
        exit 1
    fi
    shift 2
fi

DIR="${1:-dist/release}"
if [ ! -d "${DIR}" ] || [ -L "${DIR}" ]; then
    echo "error: directory ${DIR} not found or is a symlink" >&2
    exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
if [ -n "${COMMIT}" ]; then
    pkg_output="$(python3 "${SCRIPT_DIR}/release-assets.py" --commit "${COMMIT}" --list-role package)"
else
    pkg_output="$(python3 "${SCRIPT_DIR}/release-assets.py" --list-role package)"
fi

packages=()
while IFS= read -r pkg; do
    [[ -n "$pkg" ]] && packages+=("$pkg")
done <<< "$pkg_output"
if [ "${#packages[@]}" -eq 0 ]; then
    echo "error: no package assets declared" >&2
    exit 1
fi

# Enforce exact declared package coverage and digest syntax in both manifests
python3 - "${DIR}" "${packages[@]}" << 'PY' || exit 1
import pathlib, re, sys

dir_path = pathlib.Path(sys.argv[1])
expected = sys.argv[2:]
expected_set = set(expected)

specs = [
    ("SHA256SUMS", re.compile(r"^([0-9a-f]{64})  ([A-Za-z0-9][A-Za-z0-9._-]*)$")),
    ("SHA512SUMS", re.compile(r"^([0-9a-f]{128})  ([A-Za-z0-9][A-Za-z0-9._-]*)$")),
]

for manifest_name, pattern in specs:
    mpath = dir_path / manifest_name
    if mpath.is_symlink() or not mpath.is_file():
        raise SystemExit(f"error: {manifest_name} missing or not a regular file in {dir_path}")
    lines = mpath.read_text(encoding="utf-8").splitlines()
    if not lines:
        raise SystemExit(f"error: {manifest_name} is empty")
    seen = []
    for idx, line in enumerate(lines, start=1):
        m = pattern.fullmatch(line)
        if not m:
            raise SystemExit(f"error: {manifest_name}:{idx} malformed checksum line")
        seen.append(m.group(2))
    if len(seen) != len(set(seen)):
        raise SystemExit(f"error: {manifest_name} contains duplicate filename entries")
    missing = sorted(expected_set - set(seen))
    extra = sorted(set(seen) - expected_set)
    if missing or extra:
        raise SystemExit(f"error: {manifest_name} package coverage mismatch (missing={missing}, extra={extra})")
PY

cd "${DIR}"

echo "→ Verifying SHA256 checksums..."
if command -v sha256sum > /dev/null 2>&1; then
    sha256sum -c SHA256SUMS
else
    shasum -a 256 -c SHA256SUMS
fi

echo "→ Verifying SHA512 checksums..."
if command -v sha512sum > /dev/null 2>&1; then
    sha512sum -c SHA512SUMS
else
    shasum -a 512 -c SHA512SUMS
fi

echo "✅ Checksums verified (exact declared package coverage)"
