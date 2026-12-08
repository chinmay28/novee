---
name: remote-ssh
description: Log in to another machine over SSH, by name or IP address, and run a command or a linux-sysadmin report there (a Raspberry Pi, a NAS, a server, a VM, any machine on the LAN or elsewhere). Use for "log in to X", "ssh to X", "run ls on X", "check the disk on the pi", "how is X doing", "cpu / memory / services / logs / docker on X", "what is running on X", "can you get into X", "what is your SSH key", "send me your public key". Creates Novee's own key pair when there is none and offers the public key when a machine does not accept it yet.
metadata:
  {
    "openclaw":
      {
        "emoji": "🔑",
        "os": ["linux"],
        "requires": { "bins": ["novee-ssh", "ssh"] },
      },
  }
---

# remote-ssh

One program logs in to another machine with Novee's own SSH key and runs one command there, or one report of the linux-sysadmin script.

```bash
novee-ssh run USER@HOST COMMAND
novee-ssh sysadmin USER@HOST REPORT
```

Which one: a command Chinmay wrote out ("run df -h on pi5") = `run`, with his command. A question about the machine ("how is pi5 doing", "what is using the memory on the NAS", "any failed services on 192.168.1.50") = `sysadmin`, with the report that answers it.

`novee-ssh` is a program on the PATH. (`python3 /home/chinmay/.openclaw/workspace/skills/remote-ssh/scripts/remote-ssh.py run USER@HOST COMMAND` does the same.)

Never run `ssh`, `scp`, `ssh-keygen` or `ssh-copy-id` yourself, and never ask for, read or type a password. Never say you have no credentials or no access before you have run `novee-ssh` and read its answer: the tool has a key, and makes one if it has none.

## Commands

- `run USER@HOST COMMAND`: run COMMAND there and print what it printed. HOST is a name or an IP address; add `:PORT` for a port other than 22. Without `USER@` the login is the same user name as on this VM. Examples: `novee-ssh run chinmay@pi5 ls`, `novee-ssh run chinmay@pi5 "df -h | grep sda"`. Put a command with `|`, `;` or `&&` in double quotes.
- `sysadmin USER@HOST REPORT [OPTIONS]`: run a report of the linux-sysadmin script on that machine. REPORT and its options are the ones of `sysadmin.py` (see `skills/linux-sysadmin/SKILL.md`, "Pick the command from the question"): `overview`, `cpu`, `memory`, `disk`, `processes`, `services`, `logs`, `network`, `scan`, `wifi`, `docker`, `hardware`, `users`, `packages`, `ping`, `trace`, `dns`, `portcheck`. No REPORT = `overview`. Examples: `novee-ssh sysadmin chinmay@pi5 overview`, `novee-ssh sysadmin chinmay@pi5 disk --path /var`, `novee-ssh sysadmin chinmay@pi5 services --logs nginx -n 50`, `novee-ssh sysadmin chinmay@pi5 docker logs NAME`. The report is about that machine: `scan` there scans the network that machine is on, `wifi --scan` uses its radio. The script is not installed there; that machine only needs `python3`. If it has none, the output says so: use `run` with plain commands.
- `sysadmin USER@HOST manage ...`: the changing commands of the script on that machine (`manage kill NAME`, `manage service restart UNIT`, `manage docker restart NAME`, `manage clean`). Without a flag it only prints the plan. With `--approve` before the machine (`novee-ssh sysadmin --approve USER@HOST manage service restart UNIT`) OpenClaw asks Chinmay first and then it is carried out. Plan first, `--approve` once, and stop if the approval is pending or denied. On another machine `--yes` does nothing.
- `check USER@HOST`: only test the login. Use it for "can you log in to X".
- `key`: Novee's public key, its fingerprint and its file. `key --send` also sends it to Chinmay as a message. Use it for "what is your SSH key", "send me your public key".
- `hosts`: the machines tried so far and whether the login worked the last time.

Options for `run` and `sysadmin`, placed before the machine: `--timeout SECONDS` (default 45, for `sysadmin` 180; at most 600), `--user USER`, `--approve`.

## What may run

- A command that only looks runs at once, with no approval and no flag (no `--yes`, no `--approve`); so does every `sysadmin` report. Such commands are: `ls`, `cat`, `head`, `tail`, `grep`, `find`, `df`, `du`, `free`, `uptime`, `ps`, `ss`, `ip addr`, `lsblk`, `uname`, `systemctl status`, `journalctl`, `docker ps`, `vcgencmd measure_temp` and the like, also joined with `|`, `&&` or `;`.
- Every other command (anything with `sudo`, anything that installs, writes, moves, deletes, restarts or stops, any redirection with `>`) stops with `APPROVAL NEEDED` and nothing runs. Only such a command needs approval: with `--approve` OpenClaw asks Chinmay in Telegram first. `--yes` does nothing here. Use `--approve` only when Chinmay asked for exactly that command on that machine, or agreed after you told him; run it once. If the approval is pending or denied, stop and tell him.
- One command per run. There is no terminal: a command that asks a question, opens an editor or never ends cannot be run this way.

## How to answer

- Start from the `Verdict:` line. Copy output, names and numbers exactly; never invent output.
- `OK`: give the output. If it is long, give the part that answers the question. For a `sysadmin` report, summarize it the way the linux-sysadmin skill says (keep names and numbers, repeat lines starting with `!`) and say which machine it is about.
- `THE COMMAND FAILED`: the login worked, the command did not. Quote the lines under `Errors:`.
- `NO KEY LOGIN` with `KEY SENT`: the machine does not accept Novee's key yet, and the tool has already sent Chinmay the public key and the line that adds it. Reply with the sentence after `Reply:` and stop. When he says it is done, run the same command again.
- `ALREADY SENT`: the key went out a few minutes ago. Say so, do not ask for another one.
- `THE KEY COULD NOT BE SENT`: give Chinmay the two lines the output shows, exactly as they are.
- `KEY CREATED`: Novee had no key and one was made. Mention it in one sentence.
- `UNKNOWN HOST`: the name does not resolve. Run the LAN scan the output names, find the machine there (by name or vendor), and run the same command with its IP address. If it is not clear which device it is, ask Chinmay.
- `NO ANSWER`: the machine is off or has no SSH server. Say so; do not retry unchanged.
- `HOST KEY CHANGED`: stop and tell Chinmay exactly that. Never remove a known_hosts entry yourself.
- `TIMED OUT`: say it did not finish. Run it again with a larger `--timeout` only if the command is one that ends.
- `APPROVAL NEEDED`: nothing was run; see above.
- `ERROR`: quote it. Do not retry unchanged and do not reach for `ssh`.
- The public key is safe to share. The private key (`~/.ssh/novee`) never leaves this VM: never print, read or send it.
- Machines with a skill of their own keep it: the GPU and the drives of the host PC go through gpu-stats and disk-health, virtual machines are created and managed through vbox-manage.

## Setup (see docs/SETUP.md)

A Go program in this folder, installed as `~/.local/bin/novee-ssh`. The key pair is `~/.ssh/novee` and `~/.ssh/novee.pub`, made on first use. The list of machines tried is in `~/.local/share/novee/ssh/`. None of that is in the git repository.
