#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Validate config/release/release-assets.json and list declared release assets."""

from __future__ import annotations

import argparse
import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
DEFAULT_DECL = ROOT / "config" / "release" / "release-assets.json"
VALID_ROLES = frozenset(
    {"package", "manifest", "signature", "public-key", "anchor", "notes"}
)
VALID_DISPOSITIONS = frozenset({"required", "optional"})
TAG_RE = re.compile(r"^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$")


def fail(msg: str) -> None:
    print(f"error: {msg}", file=sys.stderr)
    sys.exit(1)


def load_declaration(path: pathlib.Path) -> dict:
    if path.is_symlink() or not path.is_file():
        fail(f"release asset declaration missing or not a regular file: {path}")
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except Exception as exc:
        fail(f"invalid JSON in {path}: {exc}")
    if not isinstance(data, dict):
        fail("declaration root must be an object")
    if data.get("schema_version") != 1:
        fail("declaration schema_version must be 1")
    if data.get("format") != "namelens-release-assets-v1":
        fail("declaration format must be namelens-release-assets-v1")
    if data.get("repository") != "namelens/namelens":
        fail("declaration repository must be namelens/namelens")
    if data.get("binary_name") != "namelens":
        fail("declaration binary_name must be namelens")

    assets = data.get("assets")
    if not isinstance(assets, list) or not assets:
        fail("declaration assets must be a non-empty list")

    seen: set[str] = set()
    manifests: set[str] = set()
    packages: list[dict] = []
    for idx, item in enumerate(assets):
        if not isinstance(item, dict):
            fail(f"asset[{idx}] must be an object")
        name = item.get("name")
        role = item.get("role")
        disposition = item.get("disposition")
        multiplicity = item.get("multiplicity")
        if not isinstance(name, str) or not name or "/" in name or "\\" in name:
            fail(f"asset[{idx}] has invalid name: {name!r}")
        if name in seen:
            fail(f"duplicate asset name: {name}")
        seen.add(name)
        if role not in VALID_ROLES:
            fail(f"asset {name} has invalid role: {role!r}")
        if disposition not in VALID_DISPOSITIONS:
            fail(f"asset {name} has invalid disposition: {disposition!r}")
        if multiplicity != 1:
            fail(f"asset {name} multiplicity must be 1")
        if role == "manifest":
            manifests.add(name)
        elif role == "package":
            packages.append(item)

    if not packages:
        fail("declaration must include at least one package asset")
    if not {"SHA256SUMS", "SHA512SUMS"}.issubset(manifests):
        fail("declaration must include SHA256SUMS and SHA512SUMS manifests")

    for pkg in packages:
        covered = pkg.get("manifests")
        if not isinstance(covered, list) or not set(covered).issubset(manifests):
            fail(f"package {pkg['name']} references undeclared manifests")

    for item in assets:
        if item["role"] == "signature" and item.get("covers") not in manifests:
            fail(
                f"signature {item['name']} covers undeclared manifest {item.get('covers')!r}"
            )
        repo_path = item.get("repo_path")
        if repo_path is not None:
            if not isinstance(repo_path, str) or "{tag}" in repo_path:
                continue
            target = ROOT / repo_path
            if target.is_symlink() or not target.is_file():
                fail(f"asset {item['name']} repo_path missing: {repo_path}")

    return data


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Validate or list declared release assets."
    )
    parser.add_argument("--declaration", type=pathlib.Path, default=DEFAULT_DECL)
    parser.add_argument(
        "--list-role", choices=sorted(VALID_ROLES), help="Print asset names for role"
    )
    parser.add_argument("--tag", help="Substitute {tag} when listing")
    args = parser.parse_args()

    data = load_declaration(args.declaration)
    if args.list_role:
        if args.tag and not TAG_RE.fullmatch(args.tag):
            fail(f"invalid canonical tag: {args.tag}")
        for item in data["assets"]:
            if item["role"] == args.list_role:
                name = item["name"]
                if "{tag}" in name:
                    if not args.tag:
                        fail(f"--tag required to expand {name}")
                    name = name.replace("{tag}", args.tag)
                print(name)
        return

    print(f"[ok] release asset declaration valid ({len(data['assets'])} assets)")


if __name__ == "__main__":
    main()
