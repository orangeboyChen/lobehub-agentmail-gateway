"""Select an increasing stable version from repository tags."""

import os
import re
import subprocess


def version(tags, requested, bump):
    pattern = r"v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)"
    last = max(
        (tuple(map(int, m.groups())) for tag in tags if (m := re.fullmatch(pattern, tag))),
        default=(0, 0, 0),
    )
    if requested:
        match = re.fullmatch(pattern, requested)
        if not match or tuple(map(int, match.groups())) <= last:
            raise ValueError("Expected a newer stable version such as v1.0.0")
        return requested
    major, minor, patch = last
    if bump == "major":
        return f"v{major + 1}.0.0"
    if bump == "minor":
        return f"v{major}.{minor + 1}.0"
    return f"v{major}.{minor}.{patch + 1}"


if __name__ == "__main__":
    tags = subprocess.check_output(["git", "tag", "--list"], text=True).splitlines()
    print("version=" + version(tags, os.getenv("VERSION"), os.getenv("BUMP")))
