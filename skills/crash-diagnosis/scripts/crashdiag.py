#!/usr/bin/env python3
"""crash-diagnosis: why a VM or a program on the host PC keeps dying.

A VM that shows as "aborted", or a program that vanishes, was usually ended by
something outside it. This script asks the host PC for a read-only report over
SSH (a key that can run nothing else) and prints what ended it, what held the
memory at that moment, and what could be done. It changes nothing anywhere.
"""
import argparse, json, os, re, subprocess, sys
from datetime import datetime

CONFIG = os.path.expanduser(os.environ.get("CRASH_DIAGNOSIS_CONFIG", "~/.config/novee/crash-diagnosis.json"))
KEY = os.path.expanduser("~/.ssh/crash-diagnosis")
LOCAL = os.path.expanduser("~/.local/bin/novee-crash-report")
# words people put around the name that are not the name
FILLER = {"vm", "the", "my", "a", "why", "did", "does", "do", "is", "keep", "keeps", "crash", "crashed", "crashing", "aborted",
          "abort", "die", "died", "dying", "killed", "kill", "service", "program", "process", "app", "virtual", "machine",
          "and", "go", "going", "into", "state", "on", "host", "pc", "debug", "diagnose"}


def load_config():
    try:
        with open(CONFIG) as f:
            cfg = json.load(f)
    except (OSError, ValueError) as e:
        if os.access(LOCAL, os.X_OK):
            return {"local": True}
        sys.exit(f"ERROR: cannot read {CONFIG}: {e}\n"
                 "Tell Chinmay the crash-diagnosis skill is not configured (see docs/SETUP.md in the repository).")
    if not cfg.get("host") and not cfg.get("local"):
        sys.exit(f"ERROR: {CONFIG} has no \"host\" entry (user@address of the host PC).")
    return cfg


def fetch(cfg, args):
    if cfg.get("local"):
        cmd = [LOCAL] + args
    else:
        cmd = ["ssh", "-i", KEY, "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "ConnectTimeout=8",
               "-o", "StrictHostKeyChecking=yes", cfg["host"]] + args
    try:
        p = subprocess.run(cmd, capture_output=True, text=True, timeout=600)
    except subprocess.TimeoutExpired:
        sys.exit("ERROR: the host PC did not finish the crash report within 10 minutes.")
    if p.returncode != 0 and not p.stdout.strip():
        sys.exit("ERROR: could not get the crash report from the host PC: "
                 + (p.stderr.strip().splitlines() or ["no output"])[-1]
                 + "\nTell Chinmay the crash report is unavailable; do not guess.")
    try:
        r = json.loads(p.stdout)
    except ValueError:
        sys.exit("ERROR: the host PC sent an unreadable report: " + p.stdout[:200])
    if "error" in r:
        sys.exit("ERROR: " + r["error"])
    return r


def gib(n):
    return "unknown" if n is None else f"{n / (1 << 30):.1f} GiB"


def when(text, day=True):
    if not text:
        return "?"
    return datetime.fromisoformat(text).strftime("%a %b %d %H:%M" if day else "%H:%M")


def tidy(line):
    """ISO timestamps inside the host's sentences, as a person reads them."""
    return re.sub(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d[+-]\d\d:\d\d", lambda m: when(m.group(0)), line)


def render(r):
    subject = f" about {r['name']}" if r.get("name") else ""
    print(f"Crash report from the host PC at {when(r['time'])}{subject}, looking back {r['days']} day(s). "
          "Read-only: nothing was changed.")

    print("\nVerdict:")
    for v in r["verdict"]:
        print(f"- {tidy(v)}")

    kills = r.get("kills") or []
    whole = [k for k in kills if k["whole_machine"]]
    if whole:
        last = whole[-1]
        print(f"\nWhat held the memory at the last kill ({when(last['time'])}), from the kernel's own table:")
        for t in last["top"]:
            mark = "   <- killed" if t["pid"] == last["pid"] else ""
            print(f"- {t['name']}: {gib(t['bytes'])}{mark}")
    if r.get("trends"):
        print("\nHow the large ones changed from kill to kill:")
        for t in r["trends"][:5]:
            pts = " -> ".join(f"{gib(p['bytes'])} ({when(p['time'], day=False)})" for p in t["points"])
            print(f"- {t['name']}: {pts}: {t['trend']}")
    if kills:
        print(f"\nKills by the kernel in the window: {len(kills)}")
        for k in kills[-10:]:
            why = "whole machine out of memory" if k["whole_machine"] else \
                f"its own limit{' of ' + gib(k['cgroup_limit']) if k.get('cgroup_limit') else ''} ({k.get('cgroup') or 'cgroup'})"
            print(f"- {when(k['time'])}: {k['victim']} ({gib(k['victim_bytes'])}), {why}")
    else:
        print("\nKills by the kernel in the window: none")

    shown = [vm for vm in r.get("vms") or [] if not r.get("name") or r["name"].lower() in vm["name"].lower()] or r.get("vms") or []
    if shown:
        print("\nVirtual machines:")
        for vm in shown:
            print(f"- {vm['name']}: {vm['state']} now, given {gib(vm['memory_bytes'])} and {vm['cpus']} CPUs")
            for s in vm["sessions"]:
                end = f"ended {when(s['ended'])}: " if s.get("ended") else ""
                print(f"    started {when(s['started'])}, {end}{s['ending']}")

    for s in r.get("services") or []:
        print(f"\nService {s['unit']}:")
        ram = r["host"].get("ram") or 0
        mx = s.get("memory_max")
        limit = "no memory limit" if mx is None else f"memory limit {gib(mx)}" + (f" ({round(100 * mx / ram)}% of RAM)" if ram else "")
        print(f"- {limit}; using {gib(s.get('memory_now'))} now; running since {s.get('started') or 'unknown'}")
        log = s.get("log") or {}
        if log.get("lines_per_day"):
            print("- log lines per day: " + ", ".join(f"{d[5:]}: {n}" for d, n in log["lines_per_day"].items()))
        for rep in log.get("repeated") or []:
            days = ", ".join(f"{d[5:]}: {n}" for d, n in rep["per_day"].items())
            print(f"- repeated {rep['total']} times ({days}): {rep['line']}")
        for m in log.get("memory_lines") or []:
            print(f"- its log about memory: {m}")

    if r.get("other_crashes"):
        print("\nOther crash lines in the kernel log:")
        for c in r["other_crashes"]:
            print(f"- {when(c['time'])}: {c['line']}")

    h = r["host"]
    print(f"\nHost PC now: {gib(h.get('ram'))} RAM, {gib(h.get('available'))} available, "
          f"swap {gib(h.get('swap_total'))} with {gib(h.get('swap_free'))} free; {len(r.get('boots') or [])} boot(s) in the window.")

    print("\nSuggestions:")
    if not r.get("suggestions"):
        print("- none from this report")
    for s in r.get("suggestions") or []:
        print(f"- {tidy(s)}")
    print("- Nothing above was changed. Limits, VM sizes, swap and restarts are decisions for Chinmay, done by hand on the host PC.")
    print("\nWhat this report cannot tell: whether a program that grew has a bug or simply needs that much. "
          "That takes reading the program itself; say so instead of calling it a leak.")
    for e in r.get("errors") or []:
        print(f"- WARNING, part of the report failed: {e}")


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("name", nargs="*", help="the VM, program or service the question is about (optional)")
    ap.add_argument("--days", type=int, default=3, help="how far back to look (1-30, default 3)")
    ap.add_argument("--json", action="store_true", help="print the raw report")
    a = ap.parse_args()
    args = ["report", "--days", str(max(1, min(a.days, 30)))]
    words = [w for w in (re.sub(r"[^A-Za-z0-9._@-]", "", x) for x in a.name) if w and w.lower() not in FILLER]
    if words:
        args += ["--name", words[0][:40]]
    r = fetch(load_config(), args)
    if a.json:
        print(json.dumps(r, indent=1))
        return
    render(r)


if __name__ == "__main__":
    main()
