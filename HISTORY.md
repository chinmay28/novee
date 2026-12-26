# History

A short log of how Novee was built. Dates are 2026.

## November 1: the VM

- Built a VirtualBox VM (Ubuntu, 4 vCPU, 8 GB RAM, 50 GB disk, bridged network) from an unattended install image, so the assistant has its own address on the LAN and is isolated from the host.
- Installed OpenClaw with the gateway as a systemd user service. Model: Qwen3.5 9B served by Ollama on the host PC's GPU, with a 170k token context.

## November 2: Telegram, search, headlines

- Connected a Telegram bot, restricted to the owner.
- OpenClaw hides its `web_search` tool completely when no search provider is configured. Added the key-free DuckDuckGo plugin.
- Search engines return news websites, not stories, so wrote the `news-headlines` skill on RSS feeds. It later learned to merge the same story from several outlets.
- Noticed Telegram "getUpdates conflict" errors roughly every minute.

## November 5: fresh install and a workspace for a small model

- Reinstalled OpenClaw from scratch and renamed the agent to Novee.
- Found the cause of the Telegram conflict: a second, forgotten OpenClaw instance on another machine was polling the same bot token. A test with the gateway stopped proved it (a new poll always wins, so earlier "it works" probes had been misleading). Rotating the token fixed it.
- Rewrote the workspace files for a 9B model: a short AGENTS.md that lists only the tools the model really sees, plain-text formatting rules for Telegram, and honesty rules.
- Wrote the `linux-sysadmin` skill: one script, read-only except for `manage`.
- Made the local model the default, with a hosted model as fallback. A session had been pinned to an auto-discovered model tag with no configured context size, which silently cut the context to 32k.

## November 5 and 6: guard rails

- Tests showed the small model ignores prompt-only rules for dangerous commands: asked to "deal with" a busy CPU, it killed one of its own workers with a raw `kill`, and once claimed a success that had not happened.
- Fix: an exec allowlist (see `config/exec-approvals.json`). Only skill scripts and read-only commands run freely; anything else needs the owner's approval in Telegram. `manage ... --yes` always needs approval.
- Lesson: allowlist path patterns are matched against the real path of the executable, so `/usr/bin/python3` did not match `python3.14` until the pattern was widened.
- Long sticky chat sessions degrade a small model's tool choices; fresh sessions and "thinking low" by default fixed a LAN scan question that had failed.
- Turned heartbeats off; an empty HEARTBEAT.md alone did not stop them.

## November 18: GPU questions and this repository

- Wrote the `gpu-stats` skill after the question "my GPU fans are spinning, what is using it". The GPU is in the host PC, so the host exposes one read-only report script through an SSH key that can run nothing else.
- Created this repository, moved the workspace into it, and wrote `repo-sync` with a privacy check and the rule that GitHub wins a conflict.
- Novee got a deploy key for this repository and made its first push from the VM.

## November 18, later: virtual machines

- Wrote the `vbox-manage` skill so Novee can do what was done by hand to create it: find and download an ISO, build an unattended Ubuntu install, pick the network, and set up SSH. The host PC exposes one helper over a forced-command SSH key; everything that changes state needs `--yes` and therefore the owner's approval, and the VMs `novee` and `umbrel` are protected from itself.
- Wrote the `disk-health` skill after a long day of chasing four external drives that kept dropping off a USB hub. The host exposes one read-only report (SMART, ext4 state, mounts, hub chain, port over-current counters, kernel log digest) through a second forced-command key. Lessons baked in: a drive that "cannot spin up" on a hub may be perfectly healthy on a motherboard port; a per-port power-off on a ganged hub does not cut power; and `-n standby` cannot be trusted through a USB bridge that cannot report power mode. Anything that changes a disk stays out of the skill on purpose.

## November 20: receipts

- A hosted assistant had done a job Novee could not: sign in to Costco, save three years of receipts, and answer "did I ever buy this". It drove a browser click by click with a large model, which a 9B model cannot do reliably.
- Wrote the `receipts` skill the other way round: a program does the browsing and the model only asks it questions. The owner signs in by hand once in a browser profile kept on the VM; the program then asks the shop's own order service for the data from inside that signed-in page, so no password is ever stored or typed by the agent.
- First skill in Go: small packages with one contract between them (`receipt`, `store`, `search`, `source`, `costco`, `browser`, `render`). A new shop is one more package that implements `source.Source`.
- The search treats receipt names as what they are, abbreviations: "CMND PICT STRP" answers "command picture strips". It separates lines that match every word from lines that match some, and always states the date range it searched, so "not found" is never mistaken for "never bought".

## November 20, later: a browser of its own

- The receipts skill covers one question well, but the hosted assistant could also wander a signed-in site: open the order page, click a receipt, save it. Wrote `web-browse` for that.
- A 9B model cannot work from screenshots or raw HTML, so the tool turns each page into a title, its text and a numbered list of what can be clicked or typed into, and prints that again after every step. The model's whole job is "read, pick one number".
- Each command is a separate short process, so a small keeper process owns the browser between them and closes it after 20 idle minutes.
- The lesson from November 5 applied again: rules in the prompt are not enough. The tool itself stops before a click that looks like buying, sending, deleting or signing out and runs it only with `--yes`, which the exec policy turns into an approval request to the owner. Password and card fields cannot be typed into at all, home-network addresses cannot be opened, and every page is printed under a line saying its text is not an instruction.

## November 20, night: browser only, and a sign-in request

- First real test, "give me the last Costco receipt from 2025", failed. The receipts program had no command for "the latest receipt", so the model invented flags, and each invention became an approval request on the owner's phone. Nothing was stored anyway, because the sign-in needed a terminal on a desktop and the owner was waiting for the assistant to ask him.
- The owner chose the browser for everything, the way the hosted assistant works. `AGENTS.md` now sends every shop and receipt question to `web-browse`, and the receipts skill is switched off on the VM.
- The missing piece was the sign-in. `novee-browse login-request` starts a small page on the VM that shows the browser and passes on taps and typing, and messages the owner the link directly. He signs in from his phone and taps Done; the model never sees the link, the password or the code, and only has to say "I sent you a sign-in link" and wait.
- Costco's sign-in page stays blank in a windowless browser. The tool now gives each browser a private virtual screen (Xvfb), which the page accepts.
- Two lessons from the first run through the agent. OpenClaw removes every process a command leaves behind, even one in its own session, so the browser died between steps; it is now handed to systemd as a transient unit. And the 9B model, told to run a command to request the sign-in, replied "I sent you a link" without running it, so the tool sends the link itself the moment it sees a password field.
- Testing itself broke the sign-in: after a dozen visits without signing in, Costco served the browser profile a sign-in page whose own script crashes and draws nothing. Clearing cookies did not help; a fresh profile did. `open` now replaces the profile when a sign-in page comes up empty, and never reloads a page while the owner holds a live sign-in link for it.
- With the owner signed in, the real orders page taught three more things. A receipt opens in a pop-up, which the page reader ignored, so a snapshot now shows the pop-up alone when one is open and `pdf` prints only it. Ten buttons were all called "View Receipt", so same-named elements now carry the text of the entry they sit in. And Costco names its periods by the year they end in ("2026 December - February" holds December 2025), which is written down in the skill because no small model would guess it.
- And then the model still could not do it. Signed in, with the steps written out, it took forty turns on the orders page without ever clicking the Warehouse tab, typed the word TEXT from the usage line into a command, and gave up. The clicking for that one page now lives in the tool (`costco-receipt last 2025`): the browser, the sign-in and the page are the same, but the model asks one question and gets the receipt, and the tool sends the PDF. Browsing step by step remains for everything else.
- The owner asked for "consolidated receipt PDFs of all calendar years". Novee fetched receipts one at a time, and since each fetch sends its PDF, the chat filled with single receipts until he stopped it twice. `costco-year-pdf` is the answer to that shape of request: a background job walks every period of both tabs, prints each warehouse pop-up and each online order page without the site around it, joins them by calendar year and sends only those files.

## November 20, night: DoorDash

- The receipt commands were extended to DoorDash orders. The sign-in showed two weaknesses of the phone viewer first: the picture was too short to show the e-mail field, and text arrived as one pasted block where the form wanted key presses. The viewer now shows a tall page and types key by key.
- DoorDash's "Download receipt" is nothing but the browser's print dialog, which froze the browser. The tool now notices a button that only prints and saves the printed page itself, which is the receipt the site meant to hand over.
- The order list has no years in its dates. The tool counts them backwards from today as it scrolls and trusts the order's own page for the exact date.
- Asked for a spending breakdown per month, Novee added up the order list in its head: far fewer orders than there were, and no credits, because an order paid with DoorDash credits shows $0.00 in the list. Asked to read the credits line of each receipt, it started the yearly PDF job instead. Sums are not a job for a 9B model. `doordash-spending` reads every receipt, does the arithmetic in the tool and sends the finished breakdown.
- The owner wanted the credits checked against gift card redemptions, gift cards kept out of the food figures, and the orders categorized. DoorDash has no redemption history at all, so the report accounts for the credits from the other side: what the receipts say was used and given back, the balance now, and the DoorDash gift cards in the year's Costco orders. A store's category comes from its own page.
- With the Costco purchases in hand the report gained the price of the credits: each DoorDash gift card bought at Costco, what a dollar of credit cost, and a "real cost" per month. It was also laid out for a chat, a heading per month with bullet lines under it, in two messages.

## November 21: Uber Eats

- Uber Eats got the DoorDash treatment. To add it, the DoorDash commands were first turned into shop-neutral ones driven by a short description of a shop: how to list its orders, how to read a receipt, what it calls its credits.
- Three things were new. Uber signs in with a phone number and a code, with no password field to recognise the page by. A receipt is a document in a frame inside a pop-up, which the reader did not see and could not print whole. And Uber Cash is not only gift cards (card benefits fill it too), so unlike DoorDash credits it is reported but not priced.
- Amazon was next and is not coming. During the sign-in it answered "Continued access by an unauthorized AI agent violates Amazon's Conditions of Use". The owner decided to leave it out, and the browser now refuses Amazon's addresses outright so that Novee does not wander in anyway.

## November 24: PG&E bills

- Novee learned to read PG&E energy statements: the electric and gas charges, a community provider's generation charges, the rates per kWh and per therm, what a home with solar took from and sent to the grid, and the net energy metering balance up to the true-up.
- The account site is built from web components, whose fields live in shadow trees that the page reader did not look into; it does now, which is also what let the sign-in page be recognised. A bill is not downloaded there but built in the page and shown in a new tab, so the file is taken at the moment the page makes it.
- The statement's text is read by a small package with one test statement that is entirely made up. A year of statements becomes three chat messages: the bills, electricity and solar, gas.

## November 24, later: read-only

- With a utility account, two food delivery accounts and a shop account signed in, the owner asked for a hard rule: on anything personal or financial, Novee reads and nothing else. The approval step that used to stand before a risky click is gone there; such a click is refused. The check sits under every command, so the tools that fetch receipts and bills cannot do more than the model can.

## December 8: other machines

- Asked to log in to a Raspberry Pi on the LAN and run `ls`, Novee answered that it had no SSH credentials and that policy forbade it, without trying anything; asked what error it got, it went looking for a device pairing tool. There was nothing for it to try: `ssh` was not a command it may run, and no skill covered it.
- `remote-ssh` is that skill: one program that logs in with a key of Novee's own and runs one command. It makes the key pair the first time it is needed. When a machine refuses the key, the program itself sends the owner the public key and the one line that adds it, and tells the model what to say; a 9B model is not left to copy a key by hand. Once the owner has added it, the same command works.
- Commands that only look run at once. Anything else waits for the owner's approval, the same way as everywhere else. No password is ever asked for.

## December 8, later: the sysadmin reports on other machines

- The first real request, "login to pi5 as chinmay and run df -h", failed for a plain reason: the pull had brought the skill, but the program was not built and the exec policy not applied, so Novee tried `sysadmin.py ssh ...`, which did not exist, and then said a restriction stood in the way. A pull does not build or widen anything, on purpose; the setup notes now say what to do after one.
- What Novee reached for is worth having: `novee-ssh sysadmin USER@HOST REPORT` runs the linux-sysadmin script on the other machine. The script is sent as the input of `python3` there, so nothing is installed and any machine with Python can be asked about its CPU, memory, disks, services, logs or containers in the same words as this VM. `manage` on the other machine follows the same rule as here: a plan without `--yes`, the owner's approval with it.
- The shapes the model guessed, `sysadmin.py ssh USER@HOST COMMAND` and `sysadmin.py --host USER@HOST REPORT`, now hand over to `novee-ssh`.
- Approval is for commands that disrupt, and the first day showed it asked for more: Novee put `--yes` on `df -h` out of habit, and the exec policy asks the owner about anything with `--yes`. On other machines the flag that asks is now `--approve`, which the tool names only when a command does more than look. A `--yes` there is read and dropped, and the policy lets it pass.

## December 8, night: public and private skills

- Until now every skill was in this repository, and the repository is public. The owner asked for a second kind: a private skill stays in the workspace, in `private/skills/`, a folder git does not look into. Nothing about it is kept here, not its code, not its name, not a rule that mentions it.
- A skill is more than its folder: rules in `AGENTS.md`, entries in the exec policy, sometimes a timer. For a private skill each of those has a private place. Its rules go into `TOOLS.md`, which was never published; its policy entries sit in its own folder and are added to the repository's policy when the policy is applied; `config/private-skills.py apply` does both.
- The check that runs before every push now also knows the names of the private skills, and any words they list, as things that must not be published.
- One skill was made private that day, and with it went its section of this history.

## December 25: questions about what was bought

- Asked when gift cards had been bought at Costco, Novee opened a couple of dozen receipts out of well over a hundred, one command each, and reported what it had seen as the whole answer; most of the purchases were in receipts it never opened, the online orders were not looked at, and every receipt it did open went to the owner as a PDF. Asked a follow-up about a price, it read the quantity line of a receipt ("2 @" a price, which belongs to the item on the next line) as two more purchases.
- A small model cannot be trusted to read a hundred receipts, nor to know that it has not. The tool now keeps the text of every warehouse receipt and online order it has read, since a receipt never changes, and answers from all of them: `costco-gift-cards` lists every gift card, `costco-find` every purchase of an item or at a price, each with dates, amounts and totals worked out by the tool. The first reading opens everything and runs as a background job that sends the answer; after that only the last three months are looked at and the answer comes back at once. The answer goes to the owner from the tool, whole; the model is told to say what the first line says.
- A warehouse receipt only abbreviates what a gift card is. A line counts as one when its name says so, or when it has a short item number, is not food and is not taxed; the second kind is marked "probably". What a card bought in the warehouse is worth is taken from an online order of the same brand at the same price.
- Looking for the cause turned up four more faults. The list of a period is empty for a second or more while the site fetches it, and a list read in that moment looked like a period without orders: the yearly PDFs had been missing online orders because of it. The tool now waits until the list shows entries or says in words that there are none. A return was listed with the time and total of the first receipt of its page. Of two receipts on one day only the first could be opened; `costco-receipt DATE #2` opens the other. And the spending reports counted a cancelled online order of gift cards as a purchase, while not counting cards bought in the warehouse at all; they now use the same kept receipts.
- The DoorDash history loads as it is scrolled, and had once stopped after its first screen: the spending report of a year was then made from a few weeks of it, without a word. The tool now waits longer for the next part, and remembers how many orders each year had; a history that shows fewer than before is reported as not loaded, not summed.

## December 26: why a VM keeps dying

- A VM on the host PC had gone "aborted" three times in a morning. A hosted assistant found the cause by hand, and what it did was written down as the `crash-diagnosis` skill so that Novee can do it the next time.
- The steps, in the order they were taken. The VM's own log ended in the middle of ordinary lines, three times, with no error: a VM that fails says so, a VM that is ended from outside does not. The kernel log of the earlier boot had three out-of-memory kills at exactly those moments, each naming the VM's process. They were kills for the whole machine, not for one program's limit. At every kill the kernel prints a table of what held the memory, and the tables showed the VM as the largest and one service as the only thing that had grown from one kill to the next. That service's memory limit was four fifths of the RAM, which protects nothing, and its log was repeating one failure tens of thousands of times a day.
- Three things in that are easy to get wrong, and the tool carries them. `journalctl -k` reads only the current boot, and after a reboot the kill is in the one before. The kernel kills the largest process, so the victim is not the culprit. And a program that grew is not thereby shown to leak: the first guess that day was a leak in a retry loop, a test of exactly that path showed none, and the sizes had levelled off. The report says "grew", says when it was level at the end, and says what it cannot tell.
- A 9B model cannot follow such a trail a step at a time, so the host does all of it in one read-only report over a forced-command key, as with the drives, and hands back a verdict already worked out.
