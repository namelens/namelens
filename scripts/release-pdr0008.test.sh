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

# Negative control: missing SHA512SUMS manifest
cat > "$work/bad-assets.json" << 'JSON'
{"schema_version":1,"format":"namelens-release-assets-v1","repository":"namelens/namelens","binary_name":"namelens","canonical_tag_pattern":"^v(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)\\.(0|[1-9][0-9]*)$","companion_tags":[],"default_publish_intent":{"prerelease":false,"latest":true},"source_archives":{"verified":false,"note":"unverified"},"assets":[{"name":"namelens-linux-amd64","role":"package","disposition":"required","multiplicity":1,"manifests":["SHA256SUMS"]}]}
JSON
expect_fail "missing SHA512SUMS manifest" python3 scripts/release-assets.py --declaration "$work/bad-assets.json"

# Negative control: empty package manifests list
python3 - "$work/empty-manifests.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
d["assets"][0]["manifests"] = []
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "package with empty manifests" python3 scripts/release-assets.py --declaration "$work/empty-manifests.json"

# Negative control: option-like asset name
python3 - "$work/opt-name.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
d["assets"][0]["name"] = "--help"
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "option-like asset name --help" python3 scripts/release-assets.py --declaration "$work/opt-name.json"

# Negative control: escaping repo_path
python3 - "$work/bad-repopath.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
for a in d["assets"]:
    if a.get("role") == "anchor":
        a["repo_path"] = "../outside.txt"
        break
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "escaping repo_path" python3 scripts/release-assets.py --declaration "$work/bad-repopath.json"

# Negative control: missing signature
python3 - "$work/no-sigs.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
d["assets"] = [a for a in d["assets"] if a.get("role") != "signature"]
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "missing signature assets" python3 scripts/release-assets.py --declaration "$work/no-sigs.json"

# Negative control: optional provenance asset
python3 - "$work/optional-anchor.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
for a in d["assets"]:
    if a.get("role") == "anchor":
        a["disposition"] = "optional"
        break
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "optional anchor disposition" python3 scripts/release-assets.py --declaration "$work/optional-anchor.json"

# Negative control: templated identity repo_path
python3 - "$work/templated-pubkey.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
for a in d["assets"]:
    if a.get("role") == "public-key":
        a["repo_path"] = "docs/security/nonexistent-{tag}.pub"
        break
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "templated public-key repo_path" python3 scripts/release-assets.py --declaration "$work/templated-pubkey.json"

# Negative control: boolean schema_version / multiplicity
python3 - "$work/bool-schema.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
d["schema_version"] = True
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "boolean schema_version" python3 scripts/release-assets.py --declaration "$work/bool-schema.json"

python3 - "$work/bool-mult.json" << 'PY'
import json, pathlib, sys
d = json.loads(pathlib.Path("config/release/release-assets.json").read_text())
d["assets"][0]["multiplicity"] = True
pathlib.Path(sys.argv[1]).write_text(json.dumps(d))
PY
expect_fail "boolean multiplicity" python3 scripts/release-assets.py --declaration "$work/bool-mult.json"

echo "=== 2. check-workflow-action-pins.py ==="
python3 scripts/check-workflow-action-pins.py .github/workflows > /dev/null || fail "repo workflows failed pin check"
echo "  [ok] repo workflows pinned"

mkdir -p "$work/wf-plain" "$work/wf-quoted" "$work/wf-flow"
cat > "$work/wf-plain/unpinned.yml" << 'YAML'
jobs:
  test:
    steps:
      - uses: actions/checkout@v4
YAML
expect_fail "floating @v4 action tag" python3 scripts/check-workflow-action-pins.py "$work/wf-plain"

cat > "$work/wf-quoted/quoted.yml" << 'YAML'
jobs:
  test:
    steps:
      - "uses": actions/checkout@v4
YAML
expect_fail "quoted YAML uses key" python3 scripts/check-workflow-action-pins.py "$work/wf-quoted"

cat > "$work/wf-flow/flow.yml" << 'YAML'
jobs:
  test:
    steps:
      - {uses: actions/checkout@v4}
YAML
expect_fail "flow-mapping YAML uses key" python3 scripts/check-workflow-action-pins.py "$work/wf-flow"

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
mkdir -p "$work/dist" "$work/dist-single"
touch "$work/dist/namelens-linux-amd64" "$work/dist/namelens-linux-arm64" "$work/dist/namelens-darwin-arm64"
touch "$work/dist/namelens-minisign.pub" "$work/dist/namelens-pgp.asc"
./scripts/generate-checksums.sh "$work/dist" namelens > /dev/null || fail "generate-checksums failed"
if grep -qE 'minisign\.pub|pgp\.asc' "$work/dist/SHA256SUMS"; then
    fail "generate-checksums hashed non-package key file"
fi
echo "  [ok] generate-checksums hashed only declared package assets"

touch "$work/dist-single/namelens-darwin-arm64"
./scripts/generate-checksums.sh --single namelens-darwin-arm64 "$work/dist-single" namelens > /dev/null || fail "generate-checksums --single failed"
expect_fail "undeclared --single asset" ./scripts/generate-checksums.sh --single namelens-minisign.pub "$work/dist-single" namelens
echo "  [ok] generate-checksums --single works for declared package only"

echo "✅ All PDR-0008 release tooling checks passed"
