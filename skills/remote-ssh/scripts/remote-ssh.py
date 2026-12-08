#!/usr/bin/env python3
"""Run novee-ssh the way other skills are run: `python3 .../scripts/remote-ssh.py COMMAND`.

The tool is a Go program (~/.local/bin/novee-ssh). A small model that has
learned "a skill is a Python script under scripts/" reaches for this path, so
it exists and passes everything on.
"""
import os
import shutil
import sys


def main():
    exe = shutil.which("novee-ssh") or os.path.expanduser("~/.local/bin/novee-ssh")
    if not os.path.exists(exe):
        print("ERROR: novee-ssh is not installed on this machine (see docs/SETUP.md, remote-ssh).")
        return 1
    os.execv(exe, [exe] + sys.argv[1:])


if __name__ == "__main__":
    sys.exit(main())
