#!/usr/bin/env bash
# Positive and negative controls for PDR-0008 release identity & guard scripts.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd -P)"
cd "$ROOT"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

fail() {
    echo "FAIL: $*" >&2
    exit 1
}

expect_fail() {
    local desc="$1"
    shift
    if "$@" > /dev/null 2>&1; then
        fail "expected failure: $desc"
    fi
    echo "  [ok] rejected: $desc"
}

echo "=== 1. release-assets.py ==="
python3 scripts/release-assets.py > /dev/null || fail "valid release-assets.json rejected"
echo "  [ok] valid declaration accepted"

cat > "$work/bad-assets.json" << 'JSON'
{"schema_version":1,"format":"namelens-release-assets-v1","repository":"namelens/namelens","binary_name":"namelens","assets":[{"name":"namelens-linux-amd64","role":"package","disposition":"required","multiplicity":1,"manifests":["SHA256SUMS"]}]}
JSON
expect_fail "missing SHA512SUMS manifest" python3 scripts/release-assets.py --declaration "$work/bad-assets.json"

echo "=== 2. check-workflow-action-pins.py ==="
python3 scripts/check-workflow-action-pins.py .github/workflows > /dev/null || fail "repo workflows failed pin check"
echo "  [ok] repo workflows pinned"

mkdir -p "$work/wf"
cat > "$work/wf/unpinned.yml" << 'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@v4
YAML
expect_fail "floating @v4 action tag" python3 scripts/check-workflow-action-pins.py "$work/wf"

echo "=== 3. release-guard-tag-version.sh ==="
ver="$(cat VERSION)"
env -u RELEASE_TAG NAMELENS_NAMELENS_RELEASE_TAG="v${ver}" ./scripts/release-guard-tag-version.sh > /dev/null || fail "matching tag rejected"
echo "  [ok] matching tag v${ver} accepted"
expect_fail "unset NAMELENS_NAMELENS_RELEASE_TAG" env -u RELEASE_TAG -u NAMELENS_NAMELENS_RELEASE_TAG ./scripts/release-guard-tag-version.sh
expect_fail "generic RELEASE_TAG set" env RELEASE_TAG="v${ver}" NAMELENS_NAMELENS_RELEASE_TAG="v${ver}" ./scripts/release-guard-tag-version.sh
expect_fail "non-canonical tag" env -u RELEASE_TAG NAMELENS_NAMELENS_RELEASE_TAG="${ver}" ./scripts/release-guard-tag-version.sh
expect_fail "mismatched tag" env -u RELEASE_TAG NAMELENS_NAMELENS_RELEASE_TAG="v9.9.9" ./scripts/release-guard-tag-version.sh

echo "=== 4. validate-release-anchors.sh ==="
./scripts/validate-release-anchors.sh > /dev/null || fail "committed anchors failed GPG check"
echo "  [ok] committed anchors match GPG primary"
printf 'gpg 0000000000000000000000000000000000000000\nminisign %064d\n' 0 > "$work/bad-anchors.txt"
expect_fail "mismatched GPG anchor" ./scripts/validate-release-anchors.sh "$work/bad-anchors.txt" docs/security/release-signing-keys.asc

echo "=== 5. release-decernor.sh & committed anchors ==="
expect_fail "unset NAMELENS_NAMELENS_DECERNOR_BIN" env -u NAMELENS_NAMELENS_DECERNOR_BIN ./scripts/release-verify-committed-anchors.sh
expect_fail "relative NAMELENS_NAMELENS_DECERNOR_BIN" env NAMELENS_NAMELENS_DECERNOR_BIN="decernor" ./scripts/release-verify-committed-anchors.sh
if [[ -n "${NAMELENS_NAMELENS_DECERNOR_BIN:-}" ]]; then
    ln -s "$NAMELENS_NAMELENS_DECERNOR_BIN" "$work/decernor-link"
    expect_fail "symlink NAMELENS_NAMELENS_DECERNOR_BIN" env NAMELENS_NAMELENS_DECERNOR_BIN="$work/decernor-link" ./scripts/release-verify-committed-anchors.sh
    ./scripts/release-verify-committed-anchors.sh > /dev/null || fail "committed anchors failed decernor verify"
    echo "  [ok] decernor verified committed GPG + minisign anchors"
fi

echo "=== 6. generate-checksums.sh declared-only package hashing ==="
mkdir -p "$work/dist"
touch "$work/dist/namelens-linux-amd64" "$work/dist/namelens-linux-arm64" "$work/dist/namelens-darwin-arm64"
touch "$work/dist/namelens-minisign.pub" "$work/dist/namelens-pgp.asc"
./scripts/generate-checksums.sh "$work/dist" namelens > /dev/null || fail "generate-checksums failed"
if grep -qE 'minisign\.pub|pgp\.asc' "$work/dist/SHA256SUMS"; then
    fail "generate-checksums hashed non-package key file"
fi
echo "  [ok] generate-checksums hashed only declared package assets"

echo "✅ All PDR-0008 release tooling checks passed"
