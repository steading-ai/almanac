# Switch from the Rust almanac

Almanac was first written in Rust, and is now written in Go ([ADR 3](adrs/0003-go-and-a-workflow-model.md)). This page is for an operator whose deployment still runs the Rust version: how to move it to Go, and how to go back.

Go runs read-only beside Rust first, and then takes over.

## Hand this to your agent

Paste this into an agent that can run commands on the host:

```text
Move my Almanac deployment from the Rust version to the Go one, following
https://almanac.stead.ing/docs/switching-from-rust/ section by section.

First look at what is installed (binaries, systemd user units, env files and
databases) and tell me where it differs from the page. Run each section's
Verify step and stop if one fails. Never run both versions live at once. Do
not start the switch until I have seen the read-only results and said yes.
Keep the Rust binaries and database so that we can go back.
```

A Go binary pointed at a Rust database refuses to start and leaves it unchanged, so a rebuild from a newer checkout can't switch you by accident.

**Keep your Rust binaries.** This repository no longer holds the Rust code, so the Rust `almanac-broker` and `almanac-renovate` you have installed are what you go back to. If you have lost them, build them from a checkout of commit `5ce02a7`, from before the Rust code was removed:

```bash
git worktree add ../almanac-rust 5ce02a7
make -C ../almanac-rust package
```

That needs the Rust toolchain that checkout's `mise.toml` names, and puts both binaries in `../almanac-rust/dist/`.

**Never run both live at once.** Each keeps its own database and knows nothing of the other's runs, so both would repair the same pull request and ask the same question.

The steps assume a deployment made by following [Run Almanac on your repositories](deploying.md).

## 1. Run Go read-only beside Rust

Build the Go binaries, which go in `dist/`, and install the almanac under a second name, since both versions are called `almanac-renovate`:

```bash
make package
install dist/almanac-renovate ~/.local/bin/almanac-renovate-go
createdb almanac_go
install -m 600 ~/.config/almanac/almanac-renovate.env ~/.config/almanac/almanac-renovate-go.env
```

In `almanac-renovate-go.env`:

- Point `DATABASE_URL` at `almanac_go`. The two versions use the same table names, so they can't share a database. The URL must reach PostgreSQL directly, or through a pooler in session mode.
- Remove `ALMANAC_MODE=live`.
- Add `ALMANAC_READ_ONLY=1`.
- Remove `ALMANAC_LISTEN` if it is there, so that Go answers on its own port, `8790`. If `ALMANAC_CONFIG` names a file that sets `listen`, set `ALMANAC_LISTEN=127.0.0.1:8790` instead.

Then start it. The systemd unit takes the binary's name, so it needs no change:

```bash
systemctl --user enable --now almanac@almanac-renovate-go
```

**Verify:** `curl -f http://127.0.0.1:8790/healthz`, and a `scheduled scan finished` line in `journalctl --user -u almanac@almanac-renovate-go`.

It writes nothing to GitHub and calls no model. It gets no webhooks at this stage, and finds its work by scanning.

**Stop:** `systemctl --user disable --now almanac@almanac-renovate-go`. The Rust almanac isn't affected.

## 2. Decide whether it is ready

[Compare the Go and Rust versions](comparing.md) says how to run `compare` and `compare-effects`, and what each verdict means. A reasonable bar is a week that included at least one failing build and one security update, with every `differ`, `disagree` and `only-` line explained.

No comparison covers what an agent does, because a read-only run stops before one. The first live repair is the first test of that, so be there to watch it.

## 3. Switch

Webhooks that arrive during the switch fail, and the next scan finds what they were about.

1. Stop Rust. A run in progress gets 30 seconds.

   ```bash
   systemctl --user disable --now almanac@almanac-renovate almanac-broker
   ```

2. Carry the run number over. Both versions count runs from 1 and put the number in the commits and comments they post, so Go must continue from Rust's last one.

   ```bash
   last=$(psql -At almanac -c "SELECT last_value FROM run_seq")
   psql almanac_go -c "SELECT setval('run_seq', greatest($last, (SELECT last_value FROM run_seq)))"
   ```

3. Swap the broker, keeping the Rust one:

   ```bash
   mv ~/.local/bin/almanac-broker ~/.local/bin/almanac-broker-rust
   install dist/almanac-broker ~/.local/bin/almanac-broker
   ```

   In `broker.env`, point `DATABASE_URL` at `almanac_go`, and add `ALMANAC_BROKER_LISTEN=127.0.0.1:8787`. That is the Rust broker's address, so the ingress and the GitHub App need no change.

4. In `almanac-renovate-go.env`, remove `ALMANAC_READ_ONLY=1` and add `ALMANAC_MODE=live`.

5. Start Go:

   ```bash
   systemctl --user enable --now almanac-broker
   systemctl --user restart almanac@almanac-renovate-go
   ```

**Verify:** `curl -f http://127.0.0.1:8787/readyz` and `curl -f http://127.0.0.1:8790/healthz`. The journal's `running` line says `"mode":"live"`. Send a ping from **Recent Deliveries** on the App and look for a `202`. Then watch one repair from start to finish.

### What doesn't carry over

Go starts with no history, and only GitHub shows it what Rust did:

- **Repair attempts start again.** A pull request Rust gave up on gets up to three more repairs from Go, each a paid agent session. To avoid that, close it or fix it before the switch.
- **A question may be asked again**, on a pull request that is still broken.
- **Work Rust left unfinished stays in its database.** Go finds it again by scanning, if the pull request still needs it.

[What is configured differently](#what-is-configured-differently) lists the settings that changed, and [Stop Almanac, or find out what it did](operating.md) says how Go behaves through an outage, a crash and a restart.

### What is configured differently

Go reads the same `almanac.toml` keys and `ALMANAC_*` variables, and every limit can still only tighten. [Configuration](configuration.md) has them all. These changed:

| Setting | Rust | Go |
|---|---|---|
| `listen`, `ALMANAC_LISTEN` | Defaults to `127.0.0.1:8788` | Defaults to `127.0.0.1:8790`. Must be a loopback IP address and port. |
| `ALMANAC_BROKER_LISTEN` | Defaults to `127.0.0.1:8787` | Defaults to `127.0.0.1:8789`. Must be a loopback IP address and port. |
| Attempts to apply an effect | 5 | 100, over about a day, and 5 when GitHub refuses it |

## Why not stay on Rust

The Rust code gets no more fixes, and some bugs are fixed only in Go:

- A GitHub outage can drop work that a scan found, until something about the pull request changes.
- A question or issue can be posted twice when GitHub's answer to the first is lost, or when `backfill` runs beside the daemon.
- `/healthz` can keep answering `503` after a database outage, while the daemon works.
- `Resolve` can close the wrong issue, or a pull request. No workflow that ships here uses it.
- Every scan and report asks GitHub about each repository in turn, which can use up the hourly request limit on an account with hundreds of them.

## Go back to Rust

Keep the Rust binaries, or a checkout of commit `5ce02a7` to build them from, and the `almanac` database until you are sure. To go back:

1. Stop Go: `systemctl --user disable --now almanac@almanac-renovate-go almanac-broker`.
2. Carry the run number back, with the two databases swapped in the commands above.
3. Put the Rust broker back in place: `mv ~/.local/bin/almanac-broker-rust ~/.local/bin/almanac-broker`.
4. In `broker.env`, point `DATABASE_URL` at `almanac` again, and remove `ALMANAC_BROKER_LISTEN`.
5. Start Rust: `systemctl --user enable --now almanac-broker almanac@almanac-renovate`.

Rust doesn't know what Go did, so attempts and questions start again from where Rust left off.
