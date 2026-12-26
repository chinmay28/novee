---
name: crash-diagnosis
description: Why a virtual machine or a program on Chinmay's host PC keeps crashing, dying, getting killed or showing as "aborted". Finds what ended it (kernel out-of-memory kill, the program's own memory limit, a VM error, the host PC shutting down), what was holding the memory at that moment, which program grew, and what its limits and log say. Read-only. Use for "why does the umbrel VM keep crashing", "why is the VM aborted", "why did X die", "what killed X", "X keeps getting killed", "did the PC run out of memory", "what is eating the memory on the host", "was there an OOM kill", "debug why X stopped".
metadata:
  {
    "openclaw":
      {
        "emoji": "🧯",
        "os": ["linux"],
        "requires": { "bins": ["python3", "ssh"] },
      },
  }
---

# crash-diagnosis

The VMs and the programs in question run on Chinmay's PC, called the host PC here, not on this VM. A VM that VirtualBox shows as "aborted", or a program that vanishes, has usually not failed by itself: something outside ended it. This script asks the host PC what, and prints the whole diagnosis. Run it with `exec`, read the output, then answer.

```bash
python3 {baseDir}/scripts/crashdiag.py NAME
```

NAME is the VM, program or service Chinmay asked about, one word, as he said it (`umbrel`, `novee`, `ollama`). Leave it out when he named nothing ("did anything get killed").

Rules:
- Run it immediately, in the first turn, for any "why did it crash / die / abort / get killed" or "ran out of memory" question about the host PC or its VMs. Do not ask first, and do not look at logs yourself.
- It is READ-ONLY. It never starts, stops or changes a VM, a service, a limit or a file.
- Never run `ssh`, `journalctl`, `dmesg`, `VBoxManage` or `systemctl` yourself for this. Never ask for a password or key. Never tell Chinmay to run a command when the script can answer.
- Fixes are never yours to start. Lower limits, smaller VMs, more swap and restarts are suggestions; Chinmay decides and does them by hand on the host PC. To start a VM again he can ask for that separately (vbox-manage).

## Options

- No options: the last 3 days.
- `--days N`: how far back to look (1 to 30). Use `--days 7` for "this week", `--days 30` for "this month", and whenever the answer is "nothing found" and Chinmay says it happened earlier.
- `--json`: raw data, only if Chinmay asks for raw output.

## How the diagnosis works (so you can explain it)

The report does, in order, what a person would do by hand:

1. Is it the VM or the host? It reads each VM's own log. A log that ends with a power-off was a clean stop. A log with a "Guru Meditation" is a fault inside the VM. A log that just stops, with no error, means the VM's process was ended from outside.
2. Who ended it? It reads the kernel log of every boot in the window for out-of-memory kills, and matches the killed process to the VM by process number. It also checks whether the host PC shut down or rebooted under a running VM.
3. Whole machine or its own limit? A kill is either "the whole machine ran out" or "this program went over its own limit". They mean different things: the first points at everything else on the machine, the second at the program itself.
4. What held the memory? At every kill the kernel prints a table of every process and its size. The report lists the largest. The kernel kills the largest one, so the victim is the biggest, not necessarily the guilty.
5. Who grew? It compares the same process from one kill to the next. One that grew while the others stayed level is the one that pushed the machine over.
6. Why could it grow? For a large one that is a service it reads the memory limit (a limit near the size of the RAM protects nothing), what the service's log repeated most, and what its log said about memory.

## Reading the output

- "Verdict" is the answer. Each line is one finding, already worked out.
- "What held the memory at the last kill": the kernel's table, largest first; `<- killed` marks the victim.
- "How the large ones changed from kill to kill": sizes at each kill with the time; `grew`, `steady` or `shrank`.
- "Kills by the kernel": every kill with the victim, its size, and whether the whole machine or the program's own limit caused it.
- "Virtual machines": state now, memory given, and how each recent session ended.
- "Service NAME": its memory limit as a share of RAM, lines it logged per day, the lines it repeated most (with what varies replaced by N, PATH or ID) and what it logged about memory.
- "Suggestions": what Chinmay could do. Nothing was done.
- A line starting with `ERROR` means the report could not be produced. Quote it and stop.

## Answering

1. First sentence: what ended it and how often, from the first Verdict line. For a memory kill say plainly that the VM or program did not fail by itself; the host PC ran out of memory and the kernel killed it.
2. Then the memory picture in one or two bullets: who held how much at the last kill, and which one grew, with the numbers copied exactly.
3. If a service is shown with a limit of 50% of RAM or more, or none, say so: that is why it could take the machine down.
4. End with the suggestions that apply, as suggestions, and say that nothing was changed.
5. Say "grew", never "has a memory leak" or "has a bug". The report cannot tell a bug from a program that simply needs that much; its last lines say so. If the Verdict says it was level at the end, say that too.
6. Copy names, sizes and times exactly. Never invent or round. If the Verdict says nothing was found, say that and offer a longer window (`--days 7`); do not guess a cause.

## What this skill will not do

Restart or resize a VM, change a memory limit, add swap, stop or restart a service, or edit any file. It also cannot look inside a program to say why it uses the memory it uses.

## Setup (already done on Novee's VM)

Two things that are not in the repository: the config file `~/.config/novee/crash-diagnosis.json` (user@address of the host PC, see `examples/crash-diagnosis.example.json`) and the SSH key `~/.ssh/crash-diagnosis`, which the host PC accepts only for running `host/novee-crash-report`. On the host PC itself the script can also be run directly (`scripts/crashdiag.py` without a config falls back to the local copy). Details in `docs/SETUP.md`.
