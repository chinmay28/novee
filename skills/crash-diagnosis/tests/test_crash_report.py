#!/usr/bin/env python3
"""Tests for the host report's reading of the kernel log and its conclusions.
No journal, VirtualBox or systemd needed: the kernel lines are given as text."""
import runpy, unittest
from datetime import datetime, timedelta, timezone
from pathlib import Path

HELPER = Path(__file__).resolve().parent.parent / "host" / "novee-crash-report"
G = runpy.run_path(str(HELPER), run_name="helper")
PAGE = G["PAGE"]


def dump(when, killed_pid, killed_name, tasks, memcg=None):
    """One out-of-memory report as the kernel writes it. tasks: (pid, tgid, rss pages, name)."""
    p = f"{when} host kernel: "
    lines = [p + "systemd invoked oom-killer: gfp_mask=0x140cca(GFP_HIGHUSER_MOVABLE|__GFP_COMP), order=0, oom_score_adj=0",
             p + "Mem-Info:", p + "Free swap  = 92kB", p + "Total swap = 2097148kB", p + "16718567 pages RAM"]
    if memcg:
        lines.append(p + "memory: usage 51641784kB, limit 51641788kB, failcnt 1975876")
    lines += [p + "Tasks state (memory values in pages):",
              p + "[  pid  ]   uid  tgid total_vm      rss rss_anon rss_file rss_shmem pgtables_bytes swapents oom_score_adj name"]
    for pid, tgid, rss, name in tasks:
        lines.append(p + f"[{pid:7d}]  1000 {tgid:7d}  7656017  {rss}    11749  6899398         1 55873536        0             0 {name}")
    if memcg:
        lines.append(p + f"oom-kill:constraint=CONSTRAINT_MEMCG,nodemask=(null),cpuset=x,mems_allowed=0,oom_memcg={memcg},task_memcg={memcg},task={killed_name},pid={killed_pid},uid=997")
        lines.append(p + f"Memory cgroup out of memory: Killed process {killed_pid} ({killed_name}) total-vm:140300364kB, anon-rss:50711996kB, file-rss:13884kB, shmem-rss:0kB, UID:997 pgtables:135824kB oom_score_adj:0")
    else:
        lines.append(p + f"oom-kill:constraint=CONSTRAINT_NONE,nodemask=(null),cpuset=init.scope,mems_allowed=0,global_oom,task_memcg=/user.slice,task={killed_name},pid={killed_pid},uid=1000")
        lines.append(p + f"Out of memory: Killed process {killed_pid} ({killed_name}) total-vm:30624068kB, anon-rss:46996kB, file-rss:27597592kB, shmem-rss:4kB, UID:1000 pgtables:54564kB oom_score_adj:0")
    return lines


GIB = (1 << 30) // PAGE


class KernelLog(unittest.TestCase):
    def test_a_whole_machine_kill_is_read_with_its_table(self):
        lines = dump("2026-12-26T11:45:47-08:00", 300, "VBoxHeadless",
                     [(100, 100, 13 * GIB, "vault"), (300, 300, 26 * GIB, "VBoxHeadless"), (200, 200, 6 * GIB, "VBoxHeadless")])
        kills, crashes = G["parse_kernel"](lines)
        self.assertEqual(len(kills), 1)
        k = kills[0]
        self.assertTrue(k["whole_machine"])
        self.assertEqual((k["pid"], k["victim"]), (300, "VBoxHeadless"))
        self.assertEqual(k["victim_bytes"], (46996 + 27597592 + 4) << 10)
        self.assertEqual([t["pid"] for t in k["top"]], [300, 100, 200])
        self.assertEqual(k["top"][1]["bytes"], 13 << 30)
        self.assertEqual((k["swap_free"], k["swap_total"]), (92 << 10, 2097148 << 10))
        self.assertEqual(crashes, [])

    def test_a_kill_by_the_programs_own_limit_is_not_a_whole_machine_kill(self):
        lines = dump("2026-12-16T22:37:34-08:00", 77, "vault", [(77, 77, 12 * GIB, "vault")], memcg="/system.slice/vault.service")
        k = G["parse_kernel"](lines)[0][0]
        self.assertFalse(k["whole_machine"])
        self.assertEqual(k["cgroup"], "/system.slice/vault.service")
        self.assertEqual(k["cgroup_limit"], 51641788 << 10)

    def test_a_thread_left_behind_by_a_kill_counts_as_its_process(self):
        # after a kill the next dump can list a thread of the dead process under the thread's own name
        lines = dump("2026-12-26T10:56:48-08:00", 900, "browser",
                     [(301, 300, 26 * GIB, "Port0"), (900, 900, GIB, "browser")])
        k = G["parse_kernel"](lines)[0][0]
        self.assertEqual(k["top"][0]["pid"], 300)

    def test_other_crash_lines_are_kept(self):
        lines = ["2026-12-26T10:00:00-08:00 host kernel: thing[42]: segfault at 0 ip 00007f sp 00007f error 4 in libc.so"]
        kills, crashes = G["parse_kernel"](lines)
        self.assertEqual(kills, [])
        self.assertIn("segfault", crashes[0]["line"])


class Conclusions(unittest.TestCase):
    def kills(self):
        lines = []
        for when, vm_pid, vault in (("2026-12-26T10:08:20-08:00", 301, 9), ("2026-12-26T10:56:47-08:00", 302, 13),
                                    ("2026-12-26T11:45:47-08:00", 303, 13)):
            lines += dump(when, vm_pid, "VBoxHeadless", [(vm_pid, vm_pid, 27 * GIB, "VBoxHeadless"),
                                                         (100, 100, vault * GIB, "vault"), (200, 200, 6 * GIB, "VBoxHeadless")])
        # the same shortage killing a second process one second later
        lines += dump("2026-12-26T10:56:48-08:00", 900, "browser", [(100, 100, 13 * GIB, "vault"), (900, 900, GIB, "browser")])
        return sorted(G["parse_kernel"](lines)[0], key=lambda k: k["time"])

    def test_the_one_that_grew_is_named_and_a_burst_counts_once(self):
        t = G["trends"](self.kills(), {301: "big", 302: "big", 303: "big", 200: "small"})
        vault = next(x for x in t if x["name"] == "vault")
        self.assertEqual(vault["trend"], "grew")
        self.assertEqual(len(vault["points"]), 3)
        self.assertEqual(next(x for x in t if x["name"] == "VM small")["trend"], "steady")
        self.assertFalse([x for x in t if x["name"] == "VM big"], "a VM restarted between kills is a new process each time")

    def test_the_verdict_says_who_was_killed_why_and_what_to_look_at(self):
        ram = 62 << 30
        kills = self.kills()
        pids = {301: "big", 302: "big", 303: "big", 200: "small"}
        report = {
            "name": "big", "host": {"ram": ram},
            "vms": [{"name": "big", "state": "running", "memory_bytes": 32 << 30, "sessions": [
                {"ending": "killed by the kernel: out of memory", "ended": "2026-12-26T11:45:47-08:00"},
                {"ending": "still running", "ended": None}]}],
            "kills": [{"time": k["time"].isoformat(), "victim": G["label"]({"pid": k["pid"], "name": k["victim"]}, pids),
                       "pid": k["pid"], "victim_bytes": k["victim_bytes"], "whole_machine": k["whole_machine"],
                       "swap_total": k["swap_total"], "swap_free": k["swap_free"],
                       "top": [{"name": G["label"](t, pids), "pid": t["pid"], "bytes": t["bytes"]} for t in k["top"]]} for k in kills],
            "trends": G["trends"](kills, pids),
            "services": [{"unit": "vault.service", "memory_max": int(0.8 * ram)}],
        }
        verdict, tips = G["judge"](report)
        text = " ".join(verdict)
        self.assertIn("killed 1 time(s) by the kernel because the whole host PC ran out of memory", text)
        self.assertIn("did not fail", text)
        self.assertIn("vault grew between kills: 9.0 GiB -> 13.0 GiB -> 13.0 GiB", text)
        self.assertIn("level at the end", text)
        advice = " ".join(tips)
        self.assertIn("vault.service is limited to 49.6 GiB, which is 80% of RAM", advice)
        self.assertIn("VM big is given 32.0 GiB", advice)
        self.assertIn("Swap is 2.0 GiB", advice)
        self.assertNotIn("leak", text.replace("does not prove a leak", ""))

    def test_nothing_found_says_so(self):
        verdict, tips = G["judge"]({"name": "ghost", "host": {"ram": 1 << 34}, "vms": [], "kills": [], "trends": [], "services": []})
        self.assertIn("No kill", verdict[0])
        self.assertEqual(tips, [])


class Sessions(unittest.TestCase):
    def test_how_a_session_ended(self):
        import tempfile, os
        with tempfile.TemporaryDirectory() as d:
            def log(name, opened, pid, body):
                Path(d, name).write_text(f"00:00:00.094248 Log opened {opened}.823680000Z\n00:00:00.094456 Process ID: {pid}\n{body}")
            log("VBox.log.3", "2026-12-26T17:00:00", 11, "00:27:09.2 VMMDev: heartbeat\n")
            log("VBox.log.2", "2026-12-26T18:00:00", 12, "00:10:00.0 Changing the VM state from 'RUNNING' to 'POWERING_OFF'\n")
            log("VBox.log.1", "2026-12-26T19:00:00", 13, "00:05:00.0 VMMDev: heartbeat\n")
            log("VBox.log", "2026-12-26T20:13:00", 14, "00:00:30.0 VMMDev: heartbeat\n")
            utc = lambda h, m: datetime(2026, 12, 26, h, m, tzinfo=timezone.utc)
            kills = [{"pid": 11, "time": utc(17, 28)}]
            boots = [{"start": utc(0, 0), "end": utc(20, 10), "current": False}, {"start": utc(20, 12), "end": utc(21, 0), "current": True}]
            vm = {"name": "big", "state": "running", "log_dir": d}
            s = G["classify_sessions"](vm, kills, boots, utc(21, 0))
            self.assertEqual([x["ending"].split(":")[0] for x in s],
                             ["killed by the kernel", "clean power-off", "the host PC went down while it was running", "still running"])


class Arguments(unittest.TestCase):
    def test_only_the_two_options_are_accepted(self):
        import os, subprocess, sys, json
        for bad in ("report; rm -rf /", "report --name $(id)", "report --exec x", "shell"):
            p = subprocess.run([sys.executable, str(HELPER)], env={**os.environ, "SSH_ORIGINAL_COMMAND": bad},
                               capture_output=True, text=True)
            self.assertEqual(p.returncode, 2, bad)
            self.assertIn("unsupported argument", json.loads(p.stdout)["error"])

    def test_a_log_line_is_reduced_to_its_shape(self):
        a = G["shape"]("2026/12/26 11:40:11 replicated /Photos/a b.jpg (1.8 MB), short of a shard")
        self.assertNotIn("Photos", a)
        self.assertEqual(G["shape"]("2026/12/26 11:40:12 upload 12 of abcdef0123456789 failed"),
                         G["shape"]("2026/12/27 01:02:03 upload 7 of 0123456789abcdef failed"))


if __name__ == "__main__":
    unittest.main()
