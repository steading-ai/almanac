# Stop Almanac, or find out what it did

## Stop it writing

Remove `ALMANAC_MODE=live` from `~/.config/almanac/almanac-renovate.env`, then:

```bash
systemctl --user restart almanac@almanac-renovate
```

It keeps scanning and decides as before, and applies nothing.

## Stop it completely

```bash
systemctl --user stop almanac@almanac-renovate
```

No new run starts, a run in progress gets 30 seconds, and anything unfinished resumes on the next start. To stop it for one repository, remove the App from that repository.

## See where things stand

```bash
almanac-renovate report
```

[Report states](report-states.md) explains the output.

## See what it did

Each finished run is in the journal, with how many effects it produced:

```bash
journalctl --user -u almanac@almanac-renovate --since today
```

A repair is a commit by `almanac[bot]` on the pull request's branch, and its trailer names the run: `Almanac-Key: run-7:0`. A question is a comment on the pull request.

## Check it is healthy

```bash
curl -f http://127.0.0.1:8788/healthz
curl -f http://127.0.0.1:8787/readyz
```

The Go almanac of the rewrite answers on `127.0.0.1:8790/healthz`, and its broker on `127.0.0.1:8789/readyz`. A Go almanac's `/healthz` answers `503` until it has reached its database, and while it has lost it. A run that meets a lost database waits for it and finishes when it returns, without a restart, and `/healthz` answers `503` while one waits.

Two Go processes of one almanac do not act at once. The second takes deliveries and scans, logs `leaving runs and deliveries to another process`, and takes over within a minute or so of the first going away. An older Go build does not know this rule, so stop it before you start a newer one.

Each process shows in the database, every second or two, that it is alive. One that stops cleanly is replaced at once. One that crashed is replaced once another process has watched it stay silent for 15 seconds, so a restart after a crash takes that long to report ready, and then runs again what the crash interrupted. A database outage counts for nothing: however long it lasts, a process that was working before it keeps its runs after it.

A process that alone loses the database for 15 seconds, while another still reaches it, is replaced too. It stops applying effects before then. An agent it had running is paid for again by the other process, and what the first agent answers is dropped.

When GitHub is down, a Go almanac keeps what it decided and tries again, after 30 seconds at first and then up to 15 minutes apart, for about a day. An effect GitHub refuses, such as a push to a branch that moved, is dropped after five attempts, about eight minutes, because the pull request's next run waits behind it. A scan starts again the work of a run that failed, or whose repair or question never landed: at most five more times for one state of a pull request, 15 minutes after the first and three times longer after each, about 30 hours in all. After that, only a new event, such as a new commit, starts it. So scans start at most six runs for one state of a pull request, however often a paid agent in them fails.

The daemon also scans its repositories on a schedule, every 15 minutes unless configured longer, and logs `scheduled scan finished` each time, with how many pull requests it found and how long the scan took. A gap longer than the interval plus the last scan's duration means scanning has stopped.

## When it reports an error

Every error has a code. `almanac-renovate explain CODE` prints what happened, why it matters, and what to do.
