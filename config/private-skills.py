#!/usr/bin/env python3
"""Wire the private skills of this workspace into Novee. See docs/SETUP.md, "Private skills".

A private skill is a folder in private/skills/ of the workspace, which git
never sees. This script is the only thing in the repository that deals with
them, and it knows none of them by name: it reads what each folder brings.

  list     the private skills here and what each brings
  apply    routing into TOOLS.md, exec policy = repository + private entries,
           browse verbs, and OpenClaw told to load private/skills
           (--dry-run shows what would be done)

It lives outside skills/*/scripts on purpose: the exec policy lets Novee run
skill scripts freely, and what widens the policy must not be among them.
"""
import argparse
import json
import os
import subprocess
import sys
from pathlib import Path

WORKSPACE = Path(os.environ.get("NOVEE_WORKSPACE") or Path(__file__).resolve().parents[1])
PRIVATE = WORKSPACE / "private" / "skills"
POLICY = WORKSPACE / "config" / "exec-approvals.json"
TOOLS = WORKSPACE / "TOOLS.md"
STATE = Path(os.environ.get("NOVEE_PRIVATE_STATE") or Path.home() / ".local/state/novee")
VERBS = Path(os.environ.get("NOVEE_BROWSE_VERBS") or Path.home() / ".config/novee/browse-verbs.json")
OPENCLAW = os.environ.get("NOVEE_OPENCLAW", "openclaw")
BEGIN = "<!-- private skills: begin (written by config/private-skills.py; edit the ROUTING.md files instead) -->"
END = "<!-- private skills: end -->"


def skills():
    if not PRIVATE.is_dir():
        return []
    return sorted(d for d in PRIVATE.iterdir() if d.is_dir() and (d / "SKILL.md").is_file())


def read_json(path, kind):
    try:
        data = json.loads(path.read_text())
    except OSError:
        return None
    except ValueError as ex:
        sys.exit(f"ERROR: {path} is not valid JSON: {ex}")
    if not isinstance(data, kind):
        sys.exit(f"ERROR: {path} must hold a JSON {'list' if kind is list else 'object'}")
    return data


def entries(skill):
    found = read_json(skill / "exec-approvals.json", list) or []
    for e in found:
        if not isinstance(e, dict) or not isinstance(e.get("pattern"), str) or not e["pattern"]:
            sys.exit(f"ERROR: {skill / 'exec-approvals.json'}: every entry needs a \"pattern\"")
    return found


def merged_policy():
    policy = read_json(POLICY, dict)
    if policy is None:
        sys.exit(f"ERROR: {POLICY} is missing")
    extra = [e for s in skills() for e in entries(s)]
    for agent in policy.get("agents", {}).values():
        have = {(e.get("pattern"), e.get("argPattern")) for e in agent.setdefault("allowlist", [])}
        for e in extra:
            if (e.get("pattern"), e.get("argPattern")) not in have:
                agent["allowlist"].append(e)
                have.add((e.get("pattern"), e.get("argPattern")))
    return policy, len(extra)


def routing_block():
    parts = []
    for s in skills():
        try:
            text = (s / "ROUTING.md").read_text().strip()
        except OSError:
            continue
        if text:
            parts.append(text)
    if not parts:
        return ""
    head = ("## Private skills\n\nThese rules count exactly like the rules in AGENTS.md. "
            "When a question matches one, follow it in the first turn.")
    return "\n\n".join([BEGIN, head] + parts + [END])


def tools_text():
    old = TOOLS.read_text() if TOOLS.is_file() else ""
    block = routing_block()
    if BEGIN in old and END in old:
        a, b = old.index(BEGIN), old.index(END) + len(END)
        new = old[:a] + block + old[b:]
    elif block:
        new = old.rstrip("\n") + ("\n\n" if old.strip() else "") + block + "\n"
    else:
        new = old
    return old, new.rstrip("\n") + "\n" if new.strip() else new


def all_verbs():
    verbs = {}
    for s in skills():
        verbs.update(read_json(s / "browse-verbs.json", dict) or {})
    return verbs


def write(path, text, mode=0o600):
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(path.name + ".tmp")
    tmp.write_text(text)
    tmp.chmod(mode)
    tmp.replace(path)


def openclaw(*args):
    p = subprocess.run([OPENCLAW, *args], capture_output=True, text=True)
    return p.returncode, (p.stdout + p.stderr).strip()


def cmd_list(_):
    found = skills()
    if not found:
        print(f"No private skills in {PRIVATE}.")
        return 0
    print(f"{len(found)} private skill(s) in {PRIVATE}:")
    for s in found:
        brings = [n for n in ("ROUTING.md", "exec-approvals.json", "browse-verbs.json", "private-terms.txt") if (s / n).is_file()]
        print(f"- {s.name}: {', '.join(brings) or 'SKILL.md only'}")
    return 0


def cmd_apply(args):
    dry = args.dry_run
    policy, extra = merged_policy()
    old, new = tools_text()
    verbs = all_verbs()
    names = [s.name for s in skills()]
    print(f"Private skills: {', '.join(names) or 'none'}")

    if new != old:
        print(f"- TOOLS.md: the private skills block {'would be' if dry else 'is'} rewritten")
        if not dry:
            write(TOOLS, new, 0o644)
    else:
        print("- TOOLS.md: no change")

    old_verbs = read_json(VERBS, dict) if VERBS.is_file() else None
    if verbs != (old_verbs or {}):
        print(f"- browse verbs: {len(verbs)} word(s) {'would be' if dry else ''} written to {VERBS}")
        if not dry:
            write(VERBS, json.dumps(verbs, indent=1) + "\n")
    else:
        print("- browse verbs: no change")

    merged = STATE / "exec-approvals.merged.json"
    print(f"- exec policy: the repository's entries plus {extra} private one(s)")
    if dry:
        return 0
    write(merged, json.dumps(policy, indent=1) + "\n")
    rc, out = openclaw("approvals", "set", "--file", str(merged))
    if rc != 0:
        print(f"ERROR: the exec policy was not applied:\n{out}")
        return 1
    print("  applied")

    rc, out = openclaw("config", "get", "skills.load.extraDirs", "--json")
    try:
        dirs = json.loads(out) if rc == 0 else []
    except ValueError:
        dirs = []
    if not isinstance(dirs, list):
        dirs = []
    if names and str(PRIVATE) not in dirs:
        rc, out = openclaw("config", "set", "skills.load.extraDirs", json.dumps(dirs + [str(PRIVATE)]), "--strict-json")
        if rc != 0:
            print(f"ERROR: OpenClaw was not told to load {PRIVATE}:\n{out}")
            return 1
        print(f"- OpenClaw now loads skills from {PRIVATE} too")
    else:
        print("- OpenClaw skill folders: no change")
    return 0


def main():
    p = argparse.ArgumentParser(description="Wire the private skills of this workspace into Novee.")
    sp = p.add_subparsers(dest="cmd", required=True)
    sp.add_parser("list")
    a = sp.add_parser("apply")
    a.add_argument("--dry-run", action="store_true")
    args = p.parse_args()
    return {"list": cmd_list, "apply": cmd_apply}[args.cmd](args)


if __name__ == "__main__":
    sys.exit(main())
