# Giraffe.JobBoard — Load Test Results

> **Status:** The scripts work; the full scenarios have not run yet.
> **Related:** [Design.md](Design.md) §12 (capacity targets) · [Tech-Stack.md](Tech-Stack.md) §4 · [Architecture.md](Architecture.md) §7 (instance clock)

This document records what the load tests of `Project/JobBoard/load/` measured. A number here comes from a run, with its date, commit and settings. A missed target is recorded as missed and gets its own ticket; the load and the target are not changed to make it pass.

---

## 1. How to run

Install `k6`, then from the repository root:

```bash
bash Project/JobBoard/load/run.sh <scenario>
```

`run.sh` builds the program, starts an instance on a temporary data folder and a free loopback port with its own `JOBBOARD_HOME`, and removes them afterwards, also after a failure or Ctrl+C. It ends only the processes it started. Results stay in the git-ignored folder `Build/JobBoard/load/<scenario>/`: `run.txt` (date, commit, settings), `k6.txt`, `summary.json`, `metrics.txt` and `server.log`.

Run one scenario at a time, with nothing else heavy on the machine, such as `ci.sh`. The load tests are not part of `ci.sh`. `LOAD_AGENTS` and `LOAD_SECONDS` make a run smaller to try a script; such a run confirms no target.

On macOS all enrollments come from one address, because the other loopback addresses do not exist there, so the limit of 30 enrollments a minute makes the setup of 500 agents take about 17 minutes.

## 2. Scenarios

| Scenario | Load | Passes when |
| --- | --- | --- |
| `smoke` | 10 agents, about a minute with the build, short work | no errors, no lost claim, claim-next p99 < 300 ms |
| `steady` | 500 agents on one board, 10 minutes | the same |
| `boards` | 2,000 agents on 4 boards, 10 minutes | the same, for each board too |
| `burst` | 500 agents that call claim-next at the same moment, 3 rounds a minute apart | the same |
| `restart` | as `steady`, 6 minutes; after 2 minutes the instance is stopped, and started again 10 seconds later | the same, and every agent works on to the end |
| `outage` | 500 agents with a claim each; the instance is down for 30 minutes, then runs for more than an hour, on the accelerated clock | every claim with a heartbeat is still held, and the claims of the 10 silent agents went stale only after the grace period |

**What an agent does** in `smoke`, `steady`, `boards` and `restart`: claim-next, work for 30–60 seconds with a heartbeat every 15 seconds, hand the ticket over, review-next, review another agent's ticket for 5–15 seconds, approve it, and create a new ticket in Ready, so the board never runs out of work. That is about one ticket a minute and 20 times the default heartbeat rate, much more than a real agent. `smoke` uses 3–6 seconds of work.

**What is measured.** `claim_next_answer` is the time k6 sees for a claim-next without a wait, so no waiting for work is in it. When that call finds no work, the agent asks again with a wait, which is not in it. A call that a rate limit refused is counted in `rate_limited` and repeated; `claim_next_total` is the time from the first call to the ticket, all included. k6 runs on the same machine as the instance, so its CPU use counts against the result. `metrics.txt` has the instance's own times.

**Settings.** The instance runs with the defaults of the Solo profile, the only one that can run for now. The boards let agents review and approve tickets into Ready. `boards` uses the Team profile's rate limits (600 requests a minute per account, 120,000 for the instance), because the target of 2,000 agents is for that profile. The setup enrolls 25 agents per loopback address, like agents on many machines.

**Accelerated clock.** `outage` runs a program built with the build tag `loadtest`, whose instance clock and wall clock for timers run 20 times as fast: 30 minutes pass in 90 seconds, and heartbeats come every 15 seconds instead of every 5 minutes. The code is only in files with that tag (`internal/instance/clock_loadtest.go`); no build or release script sets it, and a unit test checks that a normal build ignores its settings.

## 3. Reference machine

To be filled in with the full runs.

## 4. Results

No full run yet.

| Scenario | Date | Commit | claim-next p99 (target 300 ms) | Lost claims | Verdict |
| --- | --- | --- | --- | --- | --- |
| `steady` | — | — | — | — | not run |
| `boards` | — | — | — | — | not run |
| `burst` | — | — | — | — | not run |
| `restart` | — | — | — | — | not run |
| `outage` | — | — | — | — | not run |
