# 3. Record task receipts before inference

## Status

Proposed.

## Context

A model call can fail or the process can stop before its answer is recorded. The run log then has no durable account of the exact task submitted for inference. An external task tracker also needs an idempotency key to avoid duplicate tickets when a response is lost.

## Decision

A binary can register `dyn TaskTickets` as an optional provider. `Bound::invoke` asks `Cx` to persist the rendered prompt and serialized input before calling the harness. `Cx` records a validated `TaskTicket` independently of the model answer. Its key combines the run ID, agent name, and occurrence. A retry with no local receipt asks the provider for the same key. A replay with a receipt validates the saved content without another provider call.

The provider must persist and read back the task before returning. An empty ticket ID or changed prompt or input prevents inference. The harness still receives the original compiled prompt and input, never tracker-supplied instructions. The outgoing `TaskRequest` contains the compiled prompt and serialized input. The external readback is an `Untrusted<TaskTicket>`, which `Cx` validates through its crate-private taint accessor. The saved receipt retains that tag, and serialized `Untrusted` tags remain in the input. No public extraction accessor is added.

`SkiftTickets` uses the existing Connect client and applies `untrusted-input` to every task node. Tracker access remains in the host process. Agent grants, cooldown proofs, `SkiftTracker`, and `Resolve` are unchanged. Ticket persistence is not a model's approval or an effect proposed by a workflow. It records the task before work starts, like `Cx::hold` records a pending status before inference.

## Options rejected

- **Require tickets in every binary.** An external tracker is a deployment choice, not a library requirement. Dry runs and binaries without this provider keep their existing behaviour.
- **Record the ticket together with the answer.** A failed model call would lose the receipt needed to resume safely.
- **Run the tracker from the agent.** This would give hostile-input agents unnecessary transport access or credentials.
- **Use the readback as a new prompt.** A tracker edit must not become an instruction to the model. Equality validation fails closed instead.

## Consequences

A live binary that opts in cannot invoke a declared agent while its task backend fails or returns changed content. Providers must deduplicate keys across process restarts, including writes whose responses were lost. Keep the provider registered when resuming ticketed runs. Classifiers through `Cx::screen` remain unchanged.
