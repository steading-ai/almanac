# Write a workflow for real pull requests

This takes an almanac from [Your first workflow](first-workflow.md) to one that reacts to GitHub events, reads current state, and posts a status. The example holds a pull request whose author wrote "do not merge".

## Add the GitHub crate

Almanac is not published to crates.io, so depend on your clone by path, as `almanac new` did:

```toml
[dependencies]
almanac = { path = "/path/to/almanac/crates/almanac" }
github = { path = "/path/to/almanac/crates/github" }
serde_json = "1"
```

## Use a GitHub event as the trigger

The `github` crate generates event types from GitHub's API description: `PullRequestOpened`, `PullRequestLabeled`, `PullRequestSynchronize`, `CheckSuiteCompleted`, and `Status`. Their kinds, such as `github.pull_request.opened`, are what `simulate` takes.

An event says something changed, and it can be stale by the time a run starts. Read what is true now, through `cx.observe`, so the result is recorded and a replay can reuse it:

```rust
use almanac::prelude::*;
use github::PullRequestOpened;
use github::client::GithubClient;
use serde_json::json;

observed! {
    pub struct PullState {
        pub head: Sha,
        pub draft: bool,
        pub body: Untrusted<String>,
    }
}

async fn read_pull(
    client: &GithubClient,
    repo: &Slug,
    number: u64,
) -> Result<PullState, StepError> {
    let pull = client.pull(&repo.to_string(), number).await?;
    Ok(PullState {
        head: pull["head"]["sha"].as_str().unwrap_or_default().parse()?,
        draft: pull["draft"] == json!(true),
        body: Untrusted::new(pull["body"].as_str().unwrap_or_default().to_string()),
    })
}

clean! {
    pub struct Facts {
        pub repo: Slug,
        pub head: Sha,
        pub held: bool,
    }
}

fn says_do_not_merge(body: &String) -> bool {
    body.contains("do not merge")
}

#[workflow(
    on = PullRequestOpened,
    key = "{repo}:{head_branch}",
    intent = "Hold a pull request whose author says not to merge it.",
    may = [Attest],
    runs_per_hour = 20,
    decide = policy,
)]
pub async fn hold_marked(cx: &Cx, event: &PullRequestOpened) -> Result<Facts, Halt> {
    let client = cx.get::<GithubClient>()?;
    let pull = cx
        .observe("pull", read_pull(&client, &event.repo, event.number))
        .await?;
    Ok(Facts {
        repo: event.repo.clone(),
        head: pull.head,
        held: pull.draft || pull.body.narrow(says_do_not_merge),
    })
}

pub fn policy(facts: &Facts) -> Vec<Effect> {
    let state = match facts.held {
        true => AttestState::Pending,
        false => AttestState::Success,
    };
    vec![Effect::Attest {
        context: "demo/held",
        state,
        repo: facts.repo.clone(),
        sha: facts.head.clone(),
    }]
}
```

Everything from outside is `Untrusted` until it is validated, so the body only reaches `Facts` as the `bool` that `narrow` returns.

## Supply what it needs

`synth` now lists `github::client::GithubClient` under `requires`, because the macro found it in the body. Provide it in `src/providers.rs`:

```rust
use almanac::prelude::*;
use github::client::{Auth, GithubClient};
use github::forge::{CommitAuthor, GithubForge};
use std::sync::Arc;

const API: &str = "https://api.github.com";

fn client() -> Option<GithubClient> {
    let token = std::env::var("GITHUB_TOKEN").ok()?;
    Some(GithubClient::new(API, Auth::Token(token)))
}

pub fn all(_config: &Config) -> Providers {
    let (Some(reader), Some(writer)) = (client(), client()) else {
        return Providers::new();
    };
    let forge: Arc<dyn Forge> = Arc::new(GithubForge::new(writer, CommitAuthor::default()));
    Providers::new()
        .provide::<GithubClient>(Arc::new(reader))
        .provide::<dyn Forge>(forge)
}
```

`cargo run -- check` confirms it. Without the token it stops with `almanac::provider::missing`, naming what is absent. To ask a person, also provide a `dyn Tracker`, such as `github::tracker::GithubIssues`, or `skift::SkiftTracker`, which files nodes in a [skift](https://github.com/steading-ai/skift) graph. Give `SkiftTracker::new` skift's unix socket path or its `http(s)` URL. The target, lowercased, is the skift project (dots are fine, `/`, `#` and whitespace are not), and the project is created if skift has none. Each node carries the label `almanac-key:<h>`, the first 16 hex characters of the SHA-256 of its delivery key, which is how a retry finds it. A node whose body quotes `Untrusted` text shows it in a fence it cannot close and carries the label `untrusted-input`, so a worker that cannot handle hostile input can refuse it when it claims work. A node that quotes nothing carries no such label. The label marks a body that held `Untrusted` text, not one an attacker wrote, and its absence proves nothing: nodes filed before the label existed never get it.

## Test it

Test `policy` as a plain function, as in the tutorial. To test the whole workflow, `crates/simforge` is a local GitHub and `almanac::testing` holds fakes, including a scripted agent. `almanacs/renovate/tests/build_failures.rs` shows both, and needs no network.

## Add an agent

Declare the prompt and the agent, then call it from `gather`. A prompt is a Markdown file in `prompts/`, checked against its struct at compile time. `almanacs/renovate/src/workflows/build_failures.rs` is the complete example, including the sandbox a `Fixer` needs, and `almanacs/renovate/src/providers.rs` shows how to build the harness.

## Record agent tasks before inference

Task tickets are optional. Add a `skift` path dependency alongside `almanac`, then register `dyn TaskTickets` in your binary's provider assembly:

```rust
use almanac::prelude::*;
use skift::SkiftTickets;
use std::sync::Arc;

pub fn with_tickets(providers: Providers, address: &str) -> Result<Providers, StepError> {
    let tickets = SkiftTickets::new(address, "example-almanac")?;
    Ok(providers.provide::<dyn TaskTickets>(Arc::new(tickets)))
}
```

Pass Skift's Unix socket path or service-origin HTTP URL as `address`. The namespace separates applications, and each workflow gets its own project. Keep this connection in the host process. Do not mount its socket or pass tracker credentials to an agent sandbox.

In live mode, `Cx` asks the provider to persist the exact rendered prompt and serialized input before each declared agent invocation. Skift returns an `Untrusted<TaskTicket>` read back from storage. `Cx` checks that the receipt matches the request before recording the tagged receipt separately from the model answer. Missing IDs, changed content, or provider errors stop the agent. The harness receives the original prompt and input, not instructions returned by Skift.

A retry uses the same run, agent, and occurrence key. Providers must return the same ticket even if a write succeeds but its response is lost. A replay validates the recorded receipt without calling Skift. If the model answer is also recorded, the replay reuses it. A failed model call leaves its receipt available for the retry. Keep the provider registered when resuming ticketed runs.

Task input retains its serialized `Untrusted` tags. Skift tickets always carry `untrusted-input`, so workers that cannot handle hostile content can refuse them. A ticket records intended inference. It does not approve a patch, complete tracker work, or change an agent's capabilities. The cooldown proof for `Fixer::repair` still applies. `Cx::screen` classifiers are not ticketed.

Dry runs skip ticket writes and retain the existing harness behaviour. Without `dyn TaskTickets`, agent calls work as before. You can implement the trait with another durable backend. The provider must persist and read back the task, preserve its content, and deduplicate its idempotency key.

## Catch up on missed events

Webhooks can be lost, so a workflow that must not miss anything declares `scan = ...`, a `#[scan]` function that lists current subjects and returns the workflow's own event type. A stable delivery ID makes scanning twice harmless.

## Run it

Your almanac runs like `almanac-renovate`: as `your-almanac run` under `contrib/systemd/almanac@.service`, with the same `DATABASE_URL` as the broker. The broker needs no change, because it passes every GitHub delivery to the shared log, and each almanac ignores kinds it has no workflow for. [Run Almanac on your repositories](deploying.md) covers the broker and the service.

## React to something other than these events

Another GitHub event means adding it to `crates/github/projection.toml` and running `make generate`, in your clone of Almanac. A source other than GitHub needs changes to Almanac, because the broker verifies only GitHub's signatures today. `simulate` and `backfill` still work for your own event types, as in the tutorial, and a `#[scan]` can produce them from any API.
