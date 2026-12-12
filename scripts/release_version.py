"""Print the version to publish, or an empty line for an ordinary merge."""

import json
import re
import subprocess
import sys


def paired_version(frontend, acceptance):
    if frontend != acceptance or not isinstance(frontend, str):
        raise ValueError("frontend and acceptance must have the same version")
    if not re.fullmatch(r"(?:0|[1-9][0-9]*)(?:\.(?:0|[1-9][0-9]*)){2}", frontend):
        raise ValueError(f"expected major.minor.patch, got {frontend!r}")
    return tuple(map(int, frontend.split(".")))


def release_version(before, after):
    base, head = paired_version(*before), paired_version(*after)
    if head < base:
        raise ValueError("release version cannot go backwards")
    return after[0] if head > base else ""


def versions_at(ref):
    def read(package):
        data = subprocess.check_output(["git", "show", f"{ref}:{package}/package.json"])
        return json.loads(data)["version"]

    return read("frontend"), read("acceptance")


if __name__ == "__main__":
    print(release_version(versions_at(sys.argv[1]), versions_at("HEAD")))
