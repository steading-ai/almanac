# Run Almanac on your repositories

To see what it would do first, with only a token, follow [See what Almanac would do](try-it-read-only.md).

This runs the broker and `almanac-renovate` as systemd user services on one host, with PostgreSQL and rootless Podman. Each stage has a step to verify it and a way to stop.

## What you need

- A host with Podman, PostgreSQL, the `claude` CLI, and a user with linger enabled: `loginctl enable-linger $USER`. Linger keeps user services running with no login session, which rootless Podman needs.
- A public HTTPS ingress that forwards to `127.0.0.1:8787`. The broker listens only on loopback. Any reverse proxy or tunnel works, and the signature covers the body, so a path rewrite is safe.
- A credential for the model: an `ANTHROPIC_API_KEY`, or a token from `claude setup-token` as `CLAUDE_CODE_OAUTH_TOKEN`. If both are set the key is used. [ADR 1](adrs/0001-agent-sandbox.md) says how the two differ.

## 1. Build

```bash
make package
podman build -t localhost/almanac-fixer:latest images/polyglot
```

`make package` puts `almanac-broker` and `almanac-renovate` in `dist/`. Copy both to `~/.local/bin/`.

The image holds Node, npm, Go, and bun, because a sandbox has no network. Add a repository's other toolchains to it. pnpm comes through corepack, and a repository with a root `pnpm-lock.yaml` gets it from the fetch step.

## 2. Create the GitHub App

One App, one webhook URL, for every repository. Personal accounts have no account-level webhook.

**Webhook:** set the URL to your ingress plus `/webhooks/github`, and a random secret. Subscribe to `check_suite`, `pull_request`, and `status`.

**Repository permissions**, each no broader than it must be:

| Permission | Access | Why |
|---|---|---|
| Metadata | Read | Required by GitHub |
| Pull requests | Write | Reads state, labels, and changed files, and asks a person on the pull request |
| Checks | Read | Reads check suites and runs |
| Actions | Read | Reads failed job logs |
| Commit statuses | Write | Posts `almanac/trust` |
| Contents | Write | Reads the source and pushes a checked patch |
| Issues | Write | Assigns a person, and files a question that has no pull request |

**Do not grant Workflows.** Without it, GitHub itself refuses a push that changes `.github/workflows`, a second guard behind the patch policy.

Generate a private key, and install the App on **one repository** for now.

## 3. Configure

Create a database, then two environment files readable only by you:

```bash
createdb almanac
install -d -m 700 ~/.config/almanac
install -m 600 contrib/broker.env.example ~/.config/almanac/broker.env
install -m 600 contrib/almanac-renovate.env.example ~/.config/almanac/almanac-renovate.env
```

Fill them in. Secrets belong there and never in `almanac.toml`. `GITHUB_APP_PRIVATE_KEY` goes on one line in double quotes, with `\n` for each newline, which both systemd and a shell keep as written. This prints that form:

```bash
awk 'NF { printf "%s\\n", $0 }' your-app.private-key.pem
```

 Set `ALMANAC_BOT_LOGIN` to your App's bot login, which is its slug followed by `[bot]`, so Almanac recognises its own echoes.

## 4. Configure Renovate

Add to your Renovate configuration:

```json
{
  "gitIgnoredAuthors": ["almanac[bot]@users.noreply.github.com"],
  "vulnerabilityAlerts": { "labels": ["security"] }
}
```

- `gitIgnoredAuthors` matches a commit's author and committer emails, and Almanac sets both to the same address. Without it, Renovate treats a patched branch as edited and will not automerge it. Change the value if you set a different commit author.
- A patch survives until a conflict. Failed CI on a cooled update can take the [bounded target-branch integration path](adrs/0003-bounded-base-integration.md). Other conflicts stay with Renovate: with `rebaseWhen: "conflicted"`, it rewrites the branch from the base branch and drops the patch. Almanac sees the new commit and tries again, up to its attempt cap.
- For `almanac/trust` to hold a merge, set `platformAutomerge: false`, or make it a required check. A platform automerge ignores any status that is not required, and `report` shows those repositories as `blocked-by-config`.

## 5. Start the broker

```bash
cp contrib/systemd/almanac-broker.service contrib/systemd/almanac@.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now almanac-broker
```

**Verify:** `curl -f http://127.0.0.1:8787/readyz`, then use **Recent Deliveries** on the App to send a ping. A signed delivery gets `202`.

**Stop:** `systemctl --user stop almanac-broker`. GitHub records the failures, and catch-up scans cover them.

Expect some failed deliveries around a change to your ingress. Scans recover what they miss.

## 6. Dry run on one repository

A run is dry unless `ALMANAC_MODE=live` is set, and a read-only pass cannot write or call a model. Both commands read `almanac-renovate.env`, which systemd loads for the service and a shell does not:

```bash
set -a; . ~/.config/almanac/almanac-renovate.env; set +a
ALMANAC_READ_ONLY=1 almanac-renovate report
ALMANAC_READ_ONLY=1 almanac-renovate backfill --repo owner/repo --dry-run
```

A read-only pass needs `ALMANAC_OWNER` and GitHub credentials: the App's, or `GITHUB_TOKEN`. It needs no model credential, and with no `DATABASE_URL` it keeps its state in memory.

`report` has no `--repo`. It covers what its credentials can see, so an App installed on one repository reports on that repository, and a token reports on all of yours. `backfill --repo` fails if the credentials cannot see the repository you named.

**Verify:** every open Renovate pull request has a state. A run that stops with `an agent would run here` is what a repair looks like at this stage.

**Stop:** nothing is running.

## 7. Go live on one repository

Live, the almanac acts on every repository its credentials can see, through both scans and webhooks, and `--repo` does not apply to the daemon. The App's installation is the only limit, so a read-only pass can cover more repositories but going live needs the installation narrowed to one. Use the App rather than `GITHUB_TOKEN`, which sees all of your repositories.

Check that `almanac-renovate report` covers one repository. Then set `ALMANAC_MODE=live` in the environment file, and:

```bash
systemctl --user enable --now almanac@almanac-renovate
```

**Verify:** `curl -f http://127.0.0.1:8788/healthz`, and `journalctl --user -u almanac@almanac-renovate`. Watch one repair: `almanac/trust` goes `pending`, a commit lands on the pull request's branch, and the status becomes `success` once CI passes.

**Stop:** `systemctl --user stop almanac@almanac-renovate`. No new run starts, an in-flight run gets 30 seconds, and anything unfinished resumes on the next start. To stop writes while staying up, remove `ALMANAC_MODE=live` and restart.

## 8. Widen

Install the App on the remaining repositories. Nothing else changes, because the broker needs no change for a new repository or workflow.

**Verify:** `almanac-renovate report`. Every pull request is `mergeable` or names who or what it is waiting on.

**Stop:** uninstall the App from a repository to stop all activity there.

## Living with it

- A pushed patch runs in CI, which may hold secrets. The patch policy denies CI and toolchain files, but a patch can still change a test or a package script that CI runs. Check that branch-triggered workflows hold only what they need.
- A security update with broken CI waits out the cooldown before it is repaired, up to 72 hours.
- An abandoned sandbox ends itself within two hours.
- During a long database outage at boot, `TimeoutStartSec=infinity` keeps the unit waiting instead of restarting it.
- Errors have codes: `almanac-renovate explain almanac::store::failed`.
