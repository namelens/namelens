# Release Verification

Official `namelens` releases use a GPG-signed annotated Git tag and signed
`SHA256SUMS` and `SHA512SUMS` checksum manifests (minisign and OpenPGP). These
are separate signatures.

Establish the expected GPG primary and exact signing subkey, and the minisign
public-blob fingerprint, through an independently trusted maintainer channel
before accepting downloaded public keys. A key distributed beside a signature is
not independent authentication.

## Committed public identity pins

The committed public identity material in this repository is:

- OpenPGP public key: [`release-signing-keys.asc`](release-signing-keys.asc)
- Minisign (Ed25519) public key:
  [`namelens-minisign.pub`](namelens-minisign.pub)
- Exact GPG signing subkey:
  [`config/release/signing-subkey.txt`](../../config/release/signing-subkey.txt)
- Tagger identity:
  [`config/release/tagger-identity.txt`](../../config/release/tagger-identity.txt)
- Fingerprint anchors:
  [`keys/expected-fingerprints.txt`](../../keys/expected-fingerprints.txt) and
  [`keys/expected-fingerprints.ndjson`](../../keys/expected-fingerprints.ndjson)
- Declared release asset set:
  [`config/release/release-assets.json`](../../config/release/release-assets.json)

Current minisign posture is **Ed25519-only** (`namelens-minisign.pub`, key ID
`4A8B478667370E7C`). Dual-algorithm (SLH-DSA-SHA2-128s / `.minisig2`) support
will be added alongside Ed25519 in a future release without invalidating prior
Ed25519-signed tags.

## Verifying public keys against committed anchors

The text and NDJSON anchors in [`keys/`](../../keys/) use Decernor's
`openpgp-fingerprint-v1` (primary) and `minisign-public-blob-sha256-v1` schemes.
The minisign fingerprint covers the decoded public blob, not its comment or
whole file. Verify exported public material against both anchors with Decernor
`0.1.9` or newer:

```bash
decernor fingerprint verify \
  --anchors keys/expected-fingerprints.txt \
  --anchors-ndjson keys/expected-fingerprints.ndjson \
  --gpg docs/security/release-signing-keys.asc \
  --minisign docs/security/namelens-minisign.pub
```

## Verifying release manifests and binaries

1. Verify the signed tag in an isolated keyring against the committed public pin
   (`scripts/verify-pinned-tag.sh`).
2. Verify `SHA256SUMS` and `SHA512SUMS` with both `minisign` (against
   `namelens-minisign.pub`) and `gpg` (against `release-signing-keys.asc`).
3. Verify the downloaded platform executables (`namelens-darwin-arm64`,
   `namelens-linux-amd64`, `namelens-linux-arm64`) against both checksum
   manifests. Require the complete asset set declared in
   [`config/release/release-assets.json`](../../config/release/release-assets.json);
   do not use `--ignore-missing` for full release verification.
