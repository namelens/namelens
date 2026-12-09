#!/usr/bin/env python3
# SPDX-License-Identifier: Apache-2.0
"""Verify every GitHub Actions `uses:` reference is pinned to a 40-char commit SHA."""

from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
USES_RE = re.compile(r"^\s*(?:-\s*)?uses:\s*([^\s#]+)")
SHA_PIN_RE = re.compile(r"^[^@\s]+@[0-9a-f]{40}$")


def check_dir(workflows_dir: pathlib.Path) -> list[str]:
    errors: list[str] = []
    files = sorted(
        p
        for p in workflows_dir.iterdir()
        if p.is_file() and p.suffix in (".yml", ".yaml")
    )
    if not files:
        return [f"no workflow files found in {workflows_dir}"]
    for wf in files:
        for lineno, line in enumerate(
            wf.read_text(encoding="utf-8").splitlines(), start=1
        ):
            match = USES_RE.match(line)
            if not match:
                continue
            ref = match.group(1).strip("\"'")
            if ref.startswith("./"):
                continue
            if not SHA_PIN_RE.match(ref):
                errors.append(f"{wf.name}:{lineno}: unpinned action reference: {ref}")
    return errors


def main() -> None:
    target = (
        pathlib.Path(sys.argv[1])
        if len(sys.argv) > 1
        else ROOT / ".github" / "workflows"
    )
    errors = check_dir(target)
    if errors:
        for err in errors:
            print(f"error: {err}", file=sys.stderr)
        sys.exit(1)
    print(f"[ok] all workflow actions in {target} are pinned to 40-char commit SHAs")


if __name__ == "__main__":
    main()
