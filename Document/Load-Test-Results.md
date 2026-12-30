# Giraffe.JobBoard — Load Test Results

> **Status:** All scenarios ran on 2026-12-25. No claim was lost, and every scenario meets the current targets. For `boards` and `burst` that is only because the project owner raised their claim-next target from 300 ms to 5 s after the measurement (section 4).
> **Related:** [Design.md](Design.md) §12 (capacity targets) · [Tech-Stack.md](Tech-Stack.md) §4 · [Architecture.md](Architecture.md) §7 (instance clock)

This document records what the load tests of `Project/JobBoard/load/` measured. A number here comes from a run, with its date, commit and settings. A missed target is recorded as missed. Only the project owner changes a target, and this document then says so and keeps the measured figures.

---

## 1. How to run

Install `k6`, then from the repository root:

```bash
bash Project/JobBoard/load/run.sh <scenario>
```

`run.sh` builds the program, starts an instance on a temporary data folder and a free loopback port with its own `JOBBOARD_HOME`, and removes them afterwards, also after a failure. An interrupted run cleans up too (section 4.6). It ends only the processes it started. Results stay in the git-ignored folder `Build/JobBoard/load/<scenario>/`: `run.txt` (date, commit, settings), `k6.txt`, `summary.json`, `metrics.txt` and `server.log`.

Run one scenario at a time, with nothing else heavy on the machine, such as `ci.sh`. The load tests are not part of `ci.sh`. `LOAD_AGENTS` and `LOAD_SECONDS` make a run smaller to try a script; such a run confirms no target. Every run, a smaller one too, first deletes the earlier results of its scenario.

On macOS all enrollments come from one address, because the other loopback addresses do not exist there, so the limit of 30 enrollments a minute makes the setup of 500 agents take about 17 minutes.

## 2. Scenarios

| Scenario | Load | Passes when |
| --- | --- | --- |
| `smoke` | 10 agents, about a minute with the build, short work | no errors, no lost claim, claim-next p99 < 300 ms |
| `steady` | 500 agents on one board, 10 minutes | the same |
| `boards` | 2,000 agents on 4 boards, 10 minutes | no errors, no lost claim, claim-next p99 < 5 s, for each board too |
| `burst` | 500 agents that call claim-next at the same moment, 3 rounds a minute apart | no errors, no lost claim, claim-next p99 < 5 s |
| `restart` | as `steady`, 6 minutes; after 2 minutes the instance is stopped, and started again 10 seconds later | as `steady`, and every agent works on to the end |
| `outage` | 500 agents with a claim each; the instance is down for 30 minutes, then runs for more than an hour, on the accelerated clock | every claim with a heartbeat is still held, and the claims of the 10 silent agents went stale only after the grace period |

**What an agent does** in `smoke`, `steady`, `boards` and `restart`: claim-next, work for 30–60 seconds with a heartbeat every 15 seconds, hand the ticket over, review-next, review another agent's ticket for 5–15 seconds, approve it, and create a new ticket in Ready, so the board never runs out of work. That is about one ticket a minute and 20 times the default heartbeat rate, much more than a real agent. `smoke` uses 3–6 seconds of work.

**What is measured.** `claim_next_answer` is the time k6 sees for a claim-next without a wait, so no waiting for work is in it. When that call finds no work, the agent asks again with a wait, which is not in it. A call that a rate limit refused is counted in `rate_limited` and repeated; `claim_next_total` is the time from the first call to the ticket, all included. Refused connections are repeated too and are left out of `claim_next_answer`, like calls that a rate limit refused; the time to set up a connection is not in it either. k6 runs on the same machine as the instance, so its CPU use counts against the result. `metrics.txt` has the instance's own times.

**Settings.** The instance runs with the defaults of the Solo profile, the only one that can run for now. The boards let agents review and approve tickets into Ready. `boards` uses the Team profile's rate limits (600 requests a minute per account, 120,000 for the instance), because the target of 2,000 agents is for that profile. The setup enrolls 25 agents per loopback address, like agents on many machines.

**Accelerated clock.** `outage` runs a program built with the build tag `loadtest`, whose instance clock and wall clock for timers run 20 times as fast: 30 minutes pass in 90 seconds, and heartbeats come every 15 seconds instead of every 5 minutes. The code is only in files with that tag (`internal/instance/clock_loadtest.go`); no build or release script sets it, and a unit test checks that a normal build ignores its settings.

## 3. Reference machine

| | |
| --- | --- |
| Machine | HP Spectre x360 13-aw2xxx laptop, on mains power, Windows power plan "Balanced" |
| CPU | Intel Core i7-1165G7, 4 cores, 8 threads |
| Memory | 16 GB, about 7 GB free before the runs |
| Disk | KIOXIA KXG60ZNV512G, 512 GB NVMe SSD |
| System | Windows 11 Home, build 26300, with Microsoft Defender real-time protection on |
| Programs | Go 1.27.5, k6 2.4.0; the instance and k6 ran on this one machine, with no other work besides normal desktop programs |

## 4. Results

All runs are from 2026-12-25, on commit `fc1745f`, at full size, each run once, with the settings of section 2. Times are UTC.

**Two targets were changed after these runs.** When they ran, the claim-next target was p99 < 300 ms everywhere, and `boards` and `burst` missed it. Later on the same day the project owner accepted the measured performance and set the target of these two to p99 < 5 s. Nothing was run again for this: the verdicts compare the figures measured then with the targets of now.

| Scenario | Start | claim-next p50 / p99 / max | Target for p99 | claim-next calls measured | Lost claims | Verdict |
| --- | --- | --- | --- | --- | --- | --- |
| `steady` | 10:20 | 4.5 ms / 21.9 ms / 65 ms | 300 ms | 5,437 | 0 | **met** |
| `boards` | 10:31 | 57 ms / **3,430 ms** / 12.2 s | 5 s (was 300 ms) | 20,511 | 0 | **met**; missed the earlier target |
| `burst` | 10:43 | 749 ms / **2,230 ms** / 2.3 s | 5 s (was 300 ms) | 1,500 | 0 | **met**; missed the earlier target |
| `restart` | 10:46 | 4.3 ms / 109 ms / 487 ms | 300 ms | 3,221 | 0 | **met** |
| `outage` | 10:54 | 5.6 ms / 19.7 ms / 23 ms | none | 500 | 0 | **met** |

No scenario had an unexpected error or an agent that did not finish, and no call of the scenarios was refused by a rate limit. After each run no process was left and the temporary folder was gone. `smoke` passed on the same commit at 10:17 (p99 5.9 ms, 50 calls).

### 4.1 `steady`: 500 agents on one board

61 requests a second on average and 8 claims a second. The time of a claim-next stayed flat over the ten minutes. The instance used about 0.3 of a CPU core in a 20-second sample.

### 4.2 `boards`: 2,000 agents on 4 boards

227 requests a second on average and 30 claims a second. All agents finished and no claim was lost, but p99 was 3.30 to 3.47 seconds on each board: within 5 s, but more than ten times the earlier target of 300 ms. **It was still getting slower when the run ended**, with a p99 of 5.3 seconds in the last minute, so a longer run could miss 5 s too. In a 20-second sample the instance used about 1.5 CPU cores and k6 0.2; the machine was not out of CPU or memory (6.2 GB free).

The instance's own log shows when it slowed down. The load asked for was the same all the time:

| Minute (UTC) | 10:33 | 10:34 | 10:35 | 10:36 | 10:37 | 10:38 | 10:39 | 10:40 | 10:41 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| claim-next p50, ms | 7 | 11 | 14 | 38 | 79 | 319 | 813 | 865 | 1,046 |
| claim-next p99, ms | 111 | 173 | 163 | 553 | 1,179 | 1,716 | 3,496 | 3,870 | 5,333 |
| requests a second | 262 | 272 | 272 | 269 | 265 | 254 | 241 | 235 | 227 |

- For about three minutes p99 stayed under 300 ms. Then every kind of write became slow together, heartbeats included (p99 4.4 s), which fits a queue for the single write connection.
- The cost of some writes grows with the data. In `steady`, where nearly nothing queues, the fastest 5 % of approvals went from 2.8 ms to 3.9 ms while about 5,000 tickets were finished, and ticket creation from 2.1 to 2.6 ms; heartbeats stayed at 0.5 ms. At 270 requests a second there is no room for that growth. Which statement gets slower was not measured.

### 4.3 `burst`: 500 agents at the same moment

The instance handed out 500 tickets in about 2.3 seconds, one write after another, roughly 4 to 5 ms each, so the last agents waited that long. No claim was lost. All three rounds were alike: p99 was 1.9, 2.2 and 2.3 seconds, within 5 s but not within the earlier 300 ms.

In the first round 273 new connections were refused by the operating system, all within one second. Those agents tried again after about a second, and all got a ticket. The refused attempts are not in the claim-next time; with them (`claim_next_total`) p99 is also 2.23 seconds. The later rounds reused open connections and had no refusals.

### 4.4 `restart`: an instance restart under load

The instance stopped at 10:48:47 within a second and answered again 11 seconds later. The agents' 2,390 failed connection attempts in between were repeated; every agent worked on to the end, with every claim intact. The p99 of 109 ms covers the claim-next calls answered before and after the restart, not the time during it, when no call was answered.

### 4.5 `outage`: 30 minutes down

On the accelerated clock (speed 20) the instance was down from 10:54:48 to 10:56:18, 30 minutes of its time. All 490 claims with a heartbeat were still held more than an hour of instance time after the start. The 10 silent agents still had their claims 20 minutes after the start, and lost them as stale after the grace period, as they should.

### 4.6 Interrupting a run

Checked once, on 2026-12-25 at 14:36 UTC on commit `ffd33d6`, with `smoke` in Git Bash on the reference machine. After 20 seconds of load, `kill -INT` sent SIGINT to the process group of `run.sh`, which held the script, the instance and k6. `run.sh` ended with exit code 130 about a second later. The instance had stopped in an orderly way, none of the three processes was left, and the temporary folder was gone.

A terminal also sends SIGINT to the whole group on Ctrl+C, but no key was pressed in a console window here. The review of these tests also interrupted `run.sh smoke` during the build, in the same way in Git Bash on Windows, and it cleaned up. How a Windows console passes on a real Ctrl+C, an interrupt during the setup, and other systems were not tested.

### 4.7 Limits of these results

- `boards` ran for ten minutes and had not reached a steady state (section 4.2). Its verdict holds for a run of that length only.
- Each scenario ran once on one laptop. The instance and k6 shared its CPU.
- `boards` ran on the Solo profile with Team rate limits. The Team profile also writes to disk more strictly (`synchronous=FULL`) and uses TLS, so it can be slower than this.
- The load per agent is much heavier than that of a real agent (section 2). The results say nothing about how many real agents would fit.
