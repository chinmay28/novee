---
name: remote-ssh
description: Log in to another machine over SSH and run a command there (a Raspberry Pi, a NAS, a server, a VM, any machine on the LAN or elsewhere). Use for "log in to X", "ssh to X", "run ls on X", "check the disk on the pi", "what is running on X", "can you get into X", "what is your SSH key", "send me your public key". Creates Novee's own key pair when there is none and offers the public key when a machine does not accept it yet.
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

One program logs in to another machine with Novee's own SSH key and runs one command there.

```bash
novee-ssh run USER@HOST COMMAND
```

`novee-ssh` is a program on the PATH. (`python3 /home/chinmay/.openclaw/workspace/skills/remote-ssh/scripts/remote-ssh.py run USER@HOST COMMAND` does the same.)

Never run `ssh`, `scp`, `ssh-keygen` or `ssh-copy-id` yourself, and never ask for, read or type a password. Never say you have no credentials or no access before you have run `novee-ssh` and read its answer: the tool has a key, and makes one if it has none.

## Commands

- `run USER@HOST COMMAND`: run COMMAND there and print what it printed. HOST is a name or an IP address; add `:PORT` for a port other than 22. Without `USER@` the login is the same user name as on this VM. Examples: `novee-ssh run chinmay@pi5 ls`, `novee-ssh run chinmay@pi5 "df -h | grep sda"`. Put a command with `|`, `;` or `&&` in double quotes.
- `check USER@HOST`: only test the login. Use it for "can you log in to X".
- `key`: Novee's public key, its fingerprint and its file. `key --send` also sends it to Chinmay as a message. Use it for "what is your SSH key", "send me your public key".
- `hosts`: the machines tried so far and whether the login worked the last time.

Options for `run`, placed before the machine: `--timeout SECONDS` (default 45, at most 600), `--user USER`, `--yes`.

## What may run

- A command that only looks runs at once: `ls`, `cat`, `head`, `tail`, `grep`, `find`, `df`, `du`, `free`, `uptime`, `ps`, `ss`, `ip addr`, `lsblk`, `uname`, `systemctl status`, `journalctl`, `docker ps`, `vcgencmd measure_temp` and the like, also joined with `|`, `&&` or `;`.
- Every other command (anything with `sudo`, anything that installs, writes, moves, deletes, restarts or stops, any redirection with `>`) stops with `APPROVAL NEEDED` and nothing runs. With `--yes` OpenClaw asks Chinmay for approval in Telegram first. Use `--yes` only when Chinmay asked for exactly that command on that machine, or agreed after you told him; run it once. If the approval is pending or denied, stop and tell him.
- One command per run. There is no terminal: a command that asks a question, opens an editor or never ends cannot be run this way.

## How to answer

- Start from the `Verdict:` line. Copy output, names and numbers exactly; never invent output.
- `OK`: give the output. If it is long, give the part that answers the question.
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
