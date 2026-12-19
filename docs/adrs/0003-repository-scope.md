# 0003: Tracker providers identify repository destinations

## Status

Accepted.

## Context

A repository allowlist must cover direct forge operations, queued workflow execution, and pending effects after a scope change. Tracker targets are not always repositories: GitHub Issues uses `owner/repo`, while Skift uses project slugs that reject `/`. Runtime guesses based on spelling or provider type would couple shared policy to each tracker.

## Decision

`Tracker::repository_target` identifies the repository an effect writes to, or returns `None` for a destination that is not a repository. The default treats the target as a repository. Skift declares its project targets non-repository destinations.

Before a pending effect is delivered, the runtime checks the repository of its originating run against the current scope. It then checks the effect's repository destination, when there is one. A missing referenced run fails closed under a repository scope. Runless system effects, such as budget alerts, check only their destination.

`Cx::hold` checks its repository before recording or posting the status. Store claims filter excluded pending work before spending budgets and leave that work queued. Replay retains its own scope check.

## Alternatives rejected

Treating every tracker target as a repository prevents scoped Skift delivery. Exempting tracker effects without checking their originating run lets old out-of-scope runs deliver to opaque projects. A runtime provider-type or string-shape exception would give the runtime knowledge the provider already owns. Claiming excluded work and stopping it afterwards spends budgets without doing allowed work.

## Evidence

`crates/almanac/tests/repository_scope.rs` covers destination checks, direct holds including replay, and pending effects from excluded runs. `crates/skift/tests/tracker.rs` covers scoped project delivery with `File`, `Ask`, and both forms of `Resolve`, plus runless project alerts. `testing::conformance::excluded_repositories_stay_queued_without_spending_budget` exercises both stores through their shared contract.
