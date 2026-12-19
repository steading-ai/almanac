# Configuration and limits

Settings come from `almanac.toml`, then `ALMANAC_*` variables, which win. Configuration can only tighten what the binary declares, and secrets come from the environment only: a secret in the file is refused.

## `almanac.toml`

| Key | Variable | Default | Meaning |
|---|---|---|---|
| `listen` | `ALMANAC_LISTEN` | `127.0.0.1:8788` | Where the daemon answers `/healthz`. |
| `repos` | `ALMANAC_REPOS` | all visible repositories | Restricts processing to exact `owner/repo` names. |
| `max_chain_depth` | `ALMANAC_MAX_CHAIN_DEPTH` | 3 | How many events can follow from one another. Can only be lowered. |
| `runs_per_hour_cap` | `ALMANAC_RUNS_PER_HOUR_CAP` | none | Lowers each workflow's own budget. |
| `overall_runs_per_hour_cap` | `ALMANAC_OVERALL_RUNS_PER_HOUR_CAP` | none | Caps all workflows together. |
| `concurrency` | `ALMANAC_CONCURRENCY` | 4 | Runs at once. Can only be lowered. |
| `scan_interval_minutes` | `ALMANAC_SCAN_INTERVAL_MINUTES` | 15 | How often scans run. Can only be lengthened. |

`ALMANAC_CONFIG` names the file, and defaults to `almanac.toml`.

## Repository scope

`repos = ["example/api", "example/web"]` restricts the process to those repositories. `ALMANAC_REPOS=example/api,example/web` replaces the file's list. Spaces around comma-separated names are ignored. Names match exactly, including case. Empty lists, empty entries, and names without both an owner and a repository are refused. Unset both settings to keep the default scope. For workflows run through the shared runtime, configuration can only narrow a scope declared by the binary.

The restriction covers webhooks, simulations, backfills, scheduled scans, and Renovate reports. Events without a matching `repository.full_name` are rejected before a workflow runs. Excluded queued and recovered work stays queued without spending a run budget. Replay also checks the current scope.

Pending effects check their originating run's repository before delivery, even if they were recorded before the scope changed. Repository operations also check their destination, including direct status holds and tracker `File`, `Ask`, and `Resolve` effects that target a repository. Tracker providers identify repository destinations. Skift project slugs are not repositories, so an allowed run can still write to its configured project.

Process-wide budget alerts have no originating run. An alerts repository must be in scope, but a Skift alerts project needs no repository entry. A refused pending effect follows the usual retry limit. Changing scope does not undo completed effects or retry deliveries already marked seen.

A scoped process does not request installation-wide redelivery of failed webhooks. Scans and reports still list visible repositories to intersect them with the configured scope, but read pull requests only from matching repositories. `backfill --repo` cannot widen the scope and fails if the named repository is outside it.

## Environment

### Any almanac

| Variable | Meaning |
|---|---|
| `DATABASE_URL` | PostgreSQL. Without it, state is held in memory. |
| `ALMANAC_MODE` | `live` applies effects. Anything else is a dry run. |

### `almanac-renovate`

| Variable | Required | Meaning |
|---|---|---|
| `ALMANAC_OWNER` | Yes | The account to scan. |
| `ALMANAC_RENOVATE_AUTHOR` | Yes | The login that opens your Renovate pull requests. |
| `GITHUB_APP_ID`, `GITHUB_APP_INSTALLATION_ID`, `GITHUB_APP_PRIVATE_KEY` | One of these or `GITHUB_TOKEN` | A GitHub App. Required to run live. |
| `GITHUB_TOKEN` | See above | A token, for read-only use. |
| `ANTHROPIC_API_KEY` | One of these to repair | A model API key. Used in preference to a token. |
| `CLAUDE_CODE_OAUTH_TOKEN` | See above | A token from `claude setup-token`. |
| `ALMANAC_BOT_LOGIN` | To run live | Your App's login, so Almanac recognises its own actions. |
| `ALMANAC_ASK` | No | Who is mentioned and assigned when a person is needed. Defaults to `ALMANAC_OWNER`. |
| `ALMANAC_ALERTS_REPO` | No | Where a tripped budget files an issue. |
| `ALMANAC_READ_ONLY` | No | `1` refuses every write and every model call. |
| `ALMANAC_SANDBOX_IMAGE` | No | Defaults to `localhost/almanac-fixer:latest`. |
| `ALMANAC_REGISTRY_URL`, `ALMANAC_ADVISORIES_URL`, `GITHUB_API_URL`, `ANTHROPIC_BASE_URL` | No | Point at a mirror or a test double. |

### The broker

| Variable | Required | Meaning |
|---|---|---|
| `ALMANAC_WEBHOOK_SECRET` | Yes | The secret set on the GitHub App. |
| `DATABASE_URL` | Yes | The same database as the almanacs. |
| `ALMANAC_BROKER_LISTEN` | No | Defaults to `127.0.0.1:8787`. |

## Fixed limits in `almanac-renovate`

| Limit | Value |
|---|---|
| Runs per hour, each workflow | 20 |
| Repair attempts per pull request | 3 |
| Spend per agent session | $6 |
| Minimum release age before an agent reads an update | 72 hours |
| Time CI gets to report on a security update before a person is asked | 1 hour |
| Attempts to apply an effect | 5 |

A tripped budget holds its work, which resumes as the hourly window opens.
