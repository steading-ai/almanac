# AGENTS.md

@AGENTS.local.md

## Purpose

- Almanac is a Go library and CLI for building almanacs: self-contained binaries of event-driven workflows, deterministic up to the point of inference.
- The goal is a ready-to-run almanac that gets every Renovate pull request across the operator's repositories into a mergeable state. Success is defined in `docs/prd.md` under "Done when".
- Everything must work locally against fakes and a simulated forge. No live service, model, or network is needed to build or test.
- Almanac is a [Steading](https://stead.ing/) component. The [Steading wiki](https://github.com/steading-ai/wiki) owns suite-level facts: Almanac's role, status, and direction are on its [almanac page](https://github.com/steading-ai/wiki/blob/main/pages/almanac.md), and contributing, governance, and the tech stack on their own pages. Where this repository's docs disagree with the wiki on those, the wiki is right.

## Repo map

One Go module, `github.com/ivy/almanac`. Library packages are public so an almanac can import them.

```text
dsl/, vocab/, model/  a workflow written in Go, the parts it is made of, and the data it becomes
check/, engine/       what refuses or accepts a model, and what runs one
hostile/, wire/       taint, and the boundary where a raw payload becomes a typed event
workflow/             the seam between workflows and the runtime: Cx, scans, manifests
agent/, cooled/, patch/, effect/
                      agent profiles and prompts, the cooldown proof, the patch policy, the closed set of effects
runtime/, store/      routing, limits, runs and replay; and the state they keep, in memory or PostgreSQL
providers/, clock/    what a workflow depends on, supplied once, and the time
app/                  an almanac binary: its verbs, the daemon, the deliveries consumer
config/, diag/, version/
                      limits and settings, errors with codes and pages, and the build's version
broker/, deliveries/  the one webhook ingress, which knows no workflows, and the shared log it writes
github/               GitHub providers, and events generated from specs/github
skift/                a tracker that files work and questions as skift nodes, over Connect JSON
registry/, advisory/  publish times and package diffs, read as data; and vulnerability advisories
sandbox/              the Sandbox provider: rootless Podman and a fake
harness/claude/       a Harness on the Claude Code CLI, its sandbox tools, and a stub model
views/                a workflow's outcomes and flow, as text, JSON or an HTML page
almanactest/          fakes, the runtime's behaviour scenarios, and sample workflows in definitions/
simforge/             a local GitHub for tests: HTTP API, scenarios, signed webhooks, failure injection
internal/             helpers for this module's specs
cmd/almanac/          the scaffolding binary and its templates
cmd/almanac-broker/   the broker binary
almanacs/renovate/    the Renovate almanac: vocabulary, both workflows, wiring, report, and the comparison with the Rust version
images/               sandbox images: fixer for the specs, polyglot for a deployment
contrib/              example systemd user units and environment files, and an isolated demo
specs/                pinned API specs for sources
spikes/               throwaway proofs behind decisions in docs/adrs
tools/                the publication check, the taint analyzer, the event generator, and a check of the units
docs/                 user docs, plus vision, principles, requirements, roadmap
site.yaml             the front page of almanac.stead.ing, and how its docs are arranged
.github/workflows/    go.yml, which runs the gate; site.yml, which builds that site from site.yaml, README.md,
                      and docs/; actions.lock, which pins each action's commit; and actions-lock.yml, which verifies it
renovate.json5        Renovate config: updates the workflows' actions and actions.lock
```

## How to work here

- **Set up:** `mise install`, then `hk install --mise`. If a global `core.hooksPath` is set, first run `git config --local core.hooksPath .git/hooks`.
- **The gate:** `make check` runs `lint`, `test`, `test-db`, `test-sandbox`, `test-e2e`, `check-public`, `verify-units` and `check-isolated-demo`. A change is not done until it passes. `.github/workflows/go.yml` runs all but the last two on every pull request. Run one suite at a time in a checkout: each builds its specs there, and two at once delete each other's.
- **Slower tests:** `make test-db`, `make test-sandbox`, and `make test-e2e` need podman, and the last two need the `claude` CLI. None calls a model.
- **Specs** are Ginkgo and Gomega. `testing` appears only in `*_suite_test.go`. A spec needing PostgreSQL carries the `db` label, one needing Podman or the `claude` CLI the `sandbox` label, the end-to-end suite `e2e`.
- **Change GitHub's event types:** edit `github/events/projection.toml`, run `make generate`, and commit `github/events/events.go`. `make lint` fails while it is stale.
- **Change a query or migration:** `store/postgres` writes its SQL in `queries.sql` and generates `internal/queries` with `sqlc`. Run `make generate` and commit the result. `make lint` fails while it is stale.
- **Try an almanac:** `go run ./almanacs/renovate/cmd/almanac-renovate synth`.
- **A worktree** needs `private/denylist.txt` copied from the main checkout, or `check-public` checks machine details only.

## How the code is arranged

- **Workflows** are models (`model/`) of parts registered in a vocabulary (`vocab/`), written with the DSL (`dsl/`) and refused or accepted by `check/`. A workflow's spec runs `check.Check` on it. `engine.New(vocabulary, model)` runs one as a `workflow.Registered`. [ADR 3](docs/adrs/0003-go-and-a-workflow-model.md) is the design.
- **Safety rules:** [docs/safety-rules.md](docs/safety-rules.md) lists each way of breaking one, what refuses it, and which spec proves it. A spec fails while a case has no row.
- **Taint:** `tools/hostilevet` runs in `make lint`. Only the packages its `boundaries` list names may import `hostile/reveal`; adding one is a reviewed change. Another module declares its own packages with the `-hostilevet.boundaries` and `-hostilevet.wrappers` flags ([ADR 4](docs/adrs/0004-declared-boundaries-and-wrappers.md)).
- **Processes:** only `sandbox/podman` and `harness/claude` may import `os/exec`.
- **Errors** have a code and a page in `docs/errors/`, which is embedded in every binary for `explain`.
- **The Renovate almanac** is `almanacs/renovate`: its vocabulary, registered in `renovate.Vocabulary`, and in `almanacs/renovate/wiring` its providers, set up from the environment `docs/configuration.md` lists. What a pull request claims leaves taint only by decoding into validated slugs with `hostile.DecodeClean`.
- **Trackers:** `github.NewIssues` files work as GitHub issues, and `skift.NewTracker` as skift nodes, over Connect JSON on a unix socket or HTTP. The skift tracker's key labels and request ids are how it finds nodes already filed, so they must not change. `skift.NewClient` only reads nodes, and returns them hostile. Its replies are named as the proto is (`next_page_token`), so a fake skift must be too.
- **An almanac binary** is an `app.Almanac` (name, vocabulary, models, providers, its own verbs) whose `main` calls `Main()`. `app` holds the verbs, the daemon behind `run` and the deliveries consumer; `app/internal/almanac-demo` is a small one its specs run as a process.
- **Scaffolding** is `cmd/almanac`, with its files in `cmd/almanac/templates/`. Its specs build what it makes, so a change to the DSL or `app` that breaks a new almanac fails `make test`.
- **The first iteration was in Rust.** `almanacs/renovate/compare` and [docs/switching-from-rust.md](docs/switching-from-rust.md) stay for operators still running it. Commit `5ce02a7` has its code.

## Working in the open

This repository is public, and everything pushed to it stays public.

- Commit small, coherent changes with conventional commit messages, and open a pull request against `main` once the gate passes. Any maintainer in the steading-ai organization can merge: see [governance](https://github.com/steading-ai/wiki/blob/main/pages/governance.md#merging).
- Never publish anything that identifies anyone's infrastructure or private work: hostnames, network names, home-directory paths, private repository names, or unreleased project names.
- Fixtures are synthetic or come from public repositories. Reports, patches, and anything else derived from a private repository go in the gitignored `private/` directory.
- `tools/check-public.sh` runs before every push. Never bypass it. It only catches what it knows about, so read what you are about to publish.
- If something private is pushed, stop and report it. Do not try to rewrite public history.
- If `docs/` is wrong, fix it in the same change. Documents state current facts.
- Record decisions you can make yourself in `docs/adrs/`.

## Change hygiene

- `docs/core-principles.md` overrides convenience. A change that violates a principle needs that principle revisited first, in writing.
- Never weaken a case in a `safety_test.go` or in `tools/hostilevet/taint/testdata` to make a build pass. Those cases are the safety rules. A case must fail for its intended reason, not for an unrelated error.
- Never add a public way out of `hostile.Of`, a merge effect, or a config key that widens a limit.
- Every error reachable from input follows principle 9: what happened, why it matters, what to do next.
- Prefer mature modules.
- No live calls in tests. Use the fakes in `almanactest`, `simforge`, and fixtures.
- Comments explain this code, not upstream libraries. Link upstream docs instead.
- Prose in Markdown is one line per paragraph.

## Where to look first

- `almanacs/renovate/buildfailures/buildfailures.go`: what authoring looks like.
- `hostile/`: the taint rules, and `docs/safety-rules.md` for what refuses each way around them.
- `runtime/`: routing, limits, and replay. `store/` holds dedupe, keys, and the run log.
- `check/` and `engine/`: what a model may say, and how one runs.
- `docs/prd.md`: numbered requirements, cited as `R-n`. `docs/coverage.md` says which test proves each.
