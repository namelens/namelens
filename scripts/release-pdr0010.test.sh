#!/usr/bin/env bash
# Positive and negative controls for PDR-0010 read-only CI & staged publication scripts.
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

echo "=== 1. check-release-workflow-readonly.py ==="
python3 scripts/check-release-workflow-readonly.py .github/workflows/release.yml > /dev/null ||
    fail "repo release.yml failed read-only check"
echo "  [ok] repo release.yml satisfies PDR-0010 read-only posture"

# Negative control: contents: write at job level
cat > "$work/write-job.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps: []
  publish:
    needs: verify-signature
    permissions:
      contents: write
    steps: []
YAML
expect_fail "job with contents: write" python3 scripts/check-release-workflow-readonly.py "$work/write-job.yml"

# Negative control: gh-release action in read-only job
cat > "$work/gh-release-action.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps: []
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - uses: softprops/action-gh-release@3bb12739c298aeb8a4eeaf626c5b8d85266b0e65
YAML
expect_fail "softprops/action-gh-release in release.yml" python3 scripts/check-release-workflow-readonly.py "$work/gh-release-action.yml"

# Negative control: build job missing needs: verify-signature
cat > "$work/no-needs.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps: []
  build:
    permissions:
      contents: read
    steps: []
YAML
expect_fail "build job without needs: verify-signature" python3 scripts/check-release-workflow-readonly.py "$work/no-needs.yml"

# Negative control: gh release create in run step
cat > "$work/gh-release-cmd.yml" << 'YAML'
name: Release
permissions:
  contents: read
jobs:
  verify-signature:
    permissions:
      contents: read
    steps: []
  build:
    needs: verify-signature
    permissions:
      contents: read
    steps:
      - run: gh release create v0.2.7
YAML
expect_fail "gh release create in run step" python3 scripts/check-release-workflow-readonly.py "$work/gh-release-cmd.yml"

echo "=== 2. release-upload-provenance.sh never undrafts ==="
if grep -qE -- '--draft=false|gh release edit' scripts/release-upload-provenance.sh; then
    fail "release-upload-provenance.sh must not undraft or edit release state"
fi
echo "  [ok] release-upload-provenance.sh leaves release as draft"

echo "=== 3. release-verify-signatures.sh fail-closed negative controls ==="
mkdir -p "$work/incomplete"
if [[ -n "${NAMELENS_NAMELENS_DECERNOR_BIN:-}" ]]; then
    expect_fail "incomplete release directory" ./scripts/release-verify-signatures.sh "$work/incomplete"
fi

echo "=== 4. bash syntax checks on all PDR-0010 scripts ==="
for s in \
    scripts/release-find-run.sh \
    scripts/release-download.sh \
    scripts/release-verify-signatures.sh \
    scripts/release-create-draft.sh \
    scripts/release-upload-provenance.sh \
    scripts/release-publish.sh \
    scripts/release-record-anchor.sh \
    scripts/release-stage-published.sh; do
    bash -n "$s" || fail "syntax error in $s"
done
echo "  [ok] all 8 PDR-0010 shell scripts pass bash -n"

echo "✅ All PDR-0010 release tooling checks passed"
