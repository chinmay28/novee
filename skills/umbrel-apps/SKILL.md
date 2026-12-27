---
name: umbrel-apps
description: An app on Chinmay's Umbrel (mempool, bitcoin, electrs, or another app on the Raspberry Pi) is not coming up, not loading, looks stuck or dead. Finds whether its containers run, what its log says, and whether it is only waiting for Bitcoin Core to finish starting after a restart. Read-only; it never restarts anything. Use for "mempool is not coming up", "the mempool page won't load", "why is X down on umbrel", "is bitcoin synced", "check the umbrel apps", "umbrel app X is stuck".
metadata:
  {
    "openclaw":
      {
        "emoji": "☂️",
        "os": ["linux"],
        "requires": { "bins": ["novee-ssh"] },
      },
  }
---

# umbrel-apps

Umbrel runs on the Raspberry Pi (`pi5`), not on this VM, inside a docker container called `big-bear-umbrel`. Each app's services are their own docker containers on the Pi, named `APP_SERVICE_1`: `mempool_web_1`, `mempool_api_1`, `bitcoin_app_1`, `electrs_electrs_1`, and so on. Docker on the Pi needs `sudo`. Every command below runs there through remote-ssh:

```bash
novee-ssh run chinmay@pi5 "sudo docker ..."
```

The usual complaint is "the app's page will not load". Nine times out of ten nothing is broken: the Pi or the app stack restarted, and the app is waiting for something it depends on — above all Bitcoin Core, which takes about ten minutes after any restart to load its block index and mempool before it answers anyone. During that window an app like mempool logs errors and its page looks dead, then it heals by itself. Your job is to tell that case apart from a real failure, not to fix anything.

## The diagnosis, in order

1. Are the containers running, and since when?

```bash
novee-ssh run chinmay@pi5 "sudo docker ps -a --format '{{.Names}}\t{{.Status}}' | grep -iE 'mempool|bitcoin|electrs'"
```

Everything "Up 9 minutes" together means the whole stack restarted then; that number is the start of the story. "Exited" or "Restarting" on any container is a real failure: quote it and go to step 4. All "Up" = keep going.

2. What does the app's own log say? The talking service for mempool is `mempool_api_1`; for another app, the container with `app` or `api` in its name.

```bash
novee-ssh run chinmay@pi5 "sudo docker logs --tail 30 mempool_api_1"
```

Lines that mean "waiting for Bitcoin Core", not "broken":

- `Exception in $updateCoreVersion. Reason: Loading block index…`
- `$updateBlocks stalled at "getting block data for N"`

3. Is Bitcoin Core still starting, or done?

```bash
novee-ssh run chinmay@pi5 "sudo docker logs --tail 25 bitcoin_app_1"
```

Still starting: `Loading block index`, `Progress loading mempool transactions from file: N%`, `txindex is catching up`. Done: `UpdateTip: ... height=H ... progress=1.000000` and `initload thread exit`. Note the height H.

4. Is the app serving again? For mempool, ask its API on the Pi and compare to H:

```bash
novee-ssh run chinmay@pi5 "curl -s --max-time 15 http://localhost:3006/api/blocks/tip/height"
```

Equal to H = fully recovered. A few blocks behind = catching up; check once more after a minute or two before answering.

## Answering

- First sentence is the verdict. The usual one: nothing is broken — the stack restarted at TIME, mempool was waiting for Bitcoin Core to finish loading, and it is recovered (or will be in a few minutes). Copy heights, times and log lines exactly; never round or invent.
- If a container shows "Exited" or "Restarting", or the app is still stalled well past 15 minutes after Bitcoin Core printed `UpdateTip ... progress=1.000000`, say what you found and stop. That is a real problem for Chinmay to decide on.
- Say plainly that you changed nothing.

## What this skill will not do

Restart, stop or recreate a container, restart the Pi, or edit anything. A container that shows "Up" and waits for a dependency must be left alone — restarting it only starts the wait over. Restarts are Chinmay's call, made separately.
