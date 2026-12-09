#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Validate config/release/release-assets.json and list declared release assets."""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_DECL_REL = "config/release/release-assets.json"
DEFAULT_DECL = ROOT / DEFAULT_DECL_REL
VALID_ROLES = frozenset(
    {"package", "manifest", "signature", "public-key", "anchor", "notes"}
)
CANONICAL_TAG_PATTERN = r"^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$"
TAG_RE = re.compile(CANONICAL_TAG_PATTERN)
SAFE_NAME_RE = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]*$")
REQUIRED_MANIFEST_ALGS = {"SHA256SUMS": "sha256", "SHA512SUMS": "sha512"}
REQUIRED_SIG_PAIRS = frozenset(
    {
        ("SHA256SUMS", "openpgp"),
        ("SHA256SUMS", "minisign"),
        ("SHA512SUMS", "openpgp"),
        ("SHA512SUMS", "minisign"),
    }
)
REQUIRED_ANCHORS = frozenset(
    {"expected-fingerprints.txt", "expected-fingerprints.ndjson"}
)
REQUIRED_PUBKEY_SCHEMES = frozenset({"minisign", "openpgp"})
ALLOWED_GIT_ENV = frozenset(
    {"GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL"}
)


def fail(msg: str) -> None:
    print(f"error: {msg}", file=sys.stderr)
    sys.exit(1)


def _git_env() -> dict[str, str]:
    env = {
        k: v
        for k, v in os.environ.items()
        if not k.startswith("GIT_") or k in ALLOWED_GIT_ENV
    }
    env["GIT_NO_REPLACE_OBJECTS"] = "1"
    return env


def _git_blob_exists(commit: str, rel_path: str) -> bool:
    proc = subprocess.run(
        [
            "git",
            "--no-replace-objects",
            "-C",
            str(ROOT),
            "ls-tree",
            commit,
            "--",
            rel_path,
        ],
        capture_output=True,
        text=True,
        check=False,
        env=_git_env(),
    )
    if proc.returncode != 0 or not proc.stdout.strip():
        return False
    mode = proc.stdout.strip().split()[0]
    return mode in ("100644", "100755")


def _read_commit_blob(commit: str, rel_path: str) -> str:
    if not _git_blob_exists(commit, rel_path):
        fail(f"committed {rel_path} missing at {commit}")
    proc = subprocess.run(
        [
            "git",
            "--no-replace-objects",
            "-C",
            str(ROOT),
            "cat-file",
            "blob",
            f"{commit}:{rel_path}",
        ],
        capture_output=True,
        text=True,
        check=False,
        env=_git_env(),
    )
    if proc.returncode != 0:
        fail(f"unable to read {commit}:{rel_path}: {proc.stderr.strip()}")
    return proc.stdout


def validate_safe_asset_name(name: object, idx: int) -> str:
    if not isinstance(name, str) or not name:
        fail(f"asset[{idx}] has invalid name: {name!r}")
    expanded = name.replace("{tag}", "v0.0.0")
    if ".." in expanded or not SAFE_NAME_RE.fullmatch(expanded):
        fail(f"asset[{idx}] has unsafe name: {name!r}")
    return name


def validate_repo_path(
    name: str, role: str, repo_path: object, commit: str | None
) -> None:
    if not isinstance(repo_path, str) or not repo_path:
        fail(f"asset {name} repo_path must be a non-empty string")
    if (
        repo_path.startswith(("/", "\\"))
        or ".." in pathlib.PurePosixPath(repo_path).parts
    ):
        fail(
            f"asset {name} repo_path must be repository-relative without traversal: {repo_path!r}"
        )
    if "{tag}" in repo_path:
        if role != "notes":
            fail(
                f"asset {name} ({role}) repo_path must not contain {{tag}} placeholder: {repo_path!r}"
            )
        expanded = repo_path.replace("{tag}", "v0.0.0")
        if "{" in expanded or "}" in expanded:
            fail(f"asset {name} repo_path has unsupported placeholder: {repo_path!r}")
        return
    if "{" in repo_path or "}" in repo_path:
        fail(f"asset {name} repo_path has unsupported placeholder: {repo_path!r}")
    if commit is not None:
        if not _git_blob_exists(commit, repo_path):
            fail(f"asset {name} repo_path missing at {commit}: {repo_path}")
        return
    target = ROOT / repo_path
    if target.is_symlink() or not target.is_file():
        fail(f"asset {name} repo_path missing: {repo_path}")


def load_declaration(path: pathlib.Path, commit: str | None = None) -> dict:
    if commit is not None:
        raw_text = _read_commit_blob(commit, DEFAULT_DECL_REL)
    else:
        if path.is_symlink() or not path.is_file():
            fail(f"release asset declaration missing or not a regular file: {path}")
        raw_text = path.read_text(encoding="utf-8")
    try:
        data = json.loads(raw_text)
    except Exception as exc:
        fail(f"invalid JSON in declaration: {exc}")
    if not isinstance(data, dict):
        fail("declaration root must be an object")
    if type(data.get("schema_version")) is not int or data.get("schema_version") != 1:
        fail("declaration schema_version must be integer 1")
    if data.get("format") != "namelens-release-assets-v1":
        fail("declaration format must be namelens-release-assets-v1")
    if data.get("repository") != "namelens/namelens":
        fail("declaration repository must be namelens/namelens")
    if data.get("binary_name") != "namelens":
        fail("declaration binary_name must be namelens")
    if data.get("canonical_tag_pattern") != CANONICAL_TAG_PATTERN:
        fail("declaration canonical_tag_pattern must match canonical vX.Y.Z pattern")
    if data.get("companion_tags") != []:
        fail("declaration companion_tags must be an empty list")
    intent = data.get("default_publish_intent")
    if (
        not isinstance(intent, dict)
        or intent.get("prerelease") is not False
        or intent.get("latest") is not True
    ):
        fail(
            "declaration default_publish_intent must set prerelease=false and latest=true"
        )
    src_arch = data.get("source_archives")
    if (
        not isinstance(src_arch, dict)
        or src_arch.get("verified") is not False
        or not isinstance(src_arch.get("note"), str)
        or not src_arch["note"].strip()
    ):
        fail(
            "declaration source_archives must set verified=false with a non-empty note"
        )

    assets = data.get("assets")
    if not isinstance(assets, list) or not assets:
        fail("declaration assets must be a non-empty list")

    seen: set[str] = set()
    manifests: dict[str, str] = {}
    packages: list[dict] = []
    sig_pairs: set[tuple[str, str]] = set()
    pubkey_schemes: set[str] = set()
    anchors: set[str] = set()
    notes_count = 0

    for idx, item in enumerate(assets):
        if not isinstance(item, dict):
            fail(f"asset[{idx}] must be an object")
        name = validate_safe_asset_name(item.get("name"), idx)
        role = item.get("role")
        disposition = item.get("disposition")
        multiplicity = item.get("multiplicity")
        if name in seen:
            fail(f"duplicate asset name: {name}")
        seen.add(name)
        if role not in VALID_ROLES:
            fail(f"asset {name} has invalid role: {role!r}")
        if disposition != "required":
            fail(f"asset {name} ({role}) must have disposition 'required'")
        if type(multiplicity) is not int or multiplicity != 1:
            fail(f"asset {name} multiplicity must be integer 1")
        if role != "notes" and "{tag}" in name:
            fail(f"asset {name} ({role}) name must not contain {{tag}} placeholder")

        if "repo_path" in item:
            validate_repo_path(name, role, item["repo_path"], commit)

        if role == "manifest":
            alg = item.get("algorithm")
            if (
                name not in REQUIRED_MANIFEST_ALGS
                or alg != REQUIRED_MANIFEST_ALGS[name]
            ):
                fail(f"manifest {name} has invalid algorithm {alg!r}")
            manifests[name] = alg
        elif role == "package":
            packages.append(item)
        elif role == "signature":
            scheme = item.get("scheme")
            covers = item.get("covers")
            if (covers, scheme) not in REQUIRED_SIG_PAIRS:
                fail(
                    f"signature {name} has invalid covers/scheme: ({covers!r}, {scheme!r})"
                )
            sig_pairs.add((covers, scheme))
        elif role == "public-key":
            scheme = item.get("scheme")
            if scheme not in REQUIRED_PUBKEY_SCHEMES:
                fail(f"public-key {name} has invalid scheme: {scheme!r}")
            if "repo_path" not in item:
                fail(f"public-key {name} requires repo_path")
            pubkey_schemes.add(scheme)
        elif role == "anchor":
            if "repo_path" not in item:
                fail(f"anchor {name} requires repo_path")
            anchors.add(name)
        elif role == "notes":
            if "repo_path" not in item:
                fail(f"notes {name} requires repo_path")
            notes_count += 1

    if not packages:
        fail("declaration must include at least one package asset")
    if set(manifests) != set(REQUIRED_MANIFEST_ALGS):
        fail("declaration must include SHA256SUMS and SHA512SUMS manifests")
    for pkg in packages:
        covered = pkg.get("manifests")
        if not isinstance(covered, list) or set(covered) != set(REQUIRED_MANIFEST_ALGS):
            fail(
                f"package {pkg['name']} must be covered by both SHA256SUMS and SHA512SUMS"
            )
    if sig_pairs != REQUIRED_SIG_PAIRS:
        fail(
            "declaration must include openpgp and minisign signatures for both SHA256SUMS and SHA512SUMS"
        )
    if pubkey_schemes != REQUIRED_PUBKEY_SCHEMES:
        fail("declaration must include both minisign and openpgp public-key assets")
    if anchors != REQUIRED_ANCHORS:
        fail(
            "declaration must include expected-fingerprints.txt and expected-fingerprints.ndjson anchors"
        )
    if notes_count < 1:
        fail("declaration must include a release notes asset")

    return data


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Validate or list declared release assets."
    )
    parser.add_argument("--declaration", type=pathlib.Path, default=DEFAULT_DECL)
    parser.add_argument(
        "--commit", help="Read declaration and verify repo_path blobs from git commit"
    )
    parser.add_argument(
        "--list-role", choices=sorted(VALID_ROLES), help="Print asset names for role"
    )
    parser.add_argument("--tag", help="Substitute {tag} when listing")
    args = parser.parse_args()

    data = load_declaration(args.declaration, commit=args.commit)
    if args.list_role:
        if args.tag and not TAG_RE.fullmatch(args.tag):
            fail(f"invalid canonical tag: {args.tag}")
        out: list[str] = []
        for item in data["assets"]:
            if item["role"] == args.list_role:
                name = item["name"]
                if "{tag}" in name:
                    if not args.tag:
                        fail(f"--tag required to expand {name}")
                    name = name.replace("{tag}", args.tag)
                out.append(name)
        for line in out:
            print(line)
        return

    print(f"[ok] release asset declaration valid ({len(data['assets'])} assets)")


if __name__ == "__main__":
    main()
