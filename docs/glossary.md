# Glossary

**agent.** A model session started for work that needs judgment, such as repairing a build. Every agent has a profile that fixes what it can do.

**almanac.** A self-contained binary of workflows, built with this library. `almanac-renovate` is one.

**`almanac/trust`.** The commit status Almanac posts. `pending` holds a merge, `success` releases it, and `failure` stops it and asks a person.

**attest.** Post a status on a commit.

**broker.** The one service GitHub's webhooks reach. It verifies each delivery and appends it to a log that almanacs read.

**closed set of effects.** The only things a workflow can ask for: `Attest`, `Await`, `File`, `Ask`, `Push`, and `Resolve`. Nothing else exists, and a merge is deliberately not one.

**cooled.** Old enough to read. An update has cooled once its release is past the workflow's minimum age, which gives a malicious release time to be found first.

**`Cx`.** What a run reaches the outside through. Every read and model call goes through it, so that it is recorded.

**decide.** The step that turns facts into effects: rules tried in order, where the first match ends the run.

**dry run.** A run that records what it would do and applies nothing. Dry runs keep state of their own, so they never use up work a live run has to do.

**effect.** Something a workflow asks to happen, proposed by a rule and applied afterwards by the runtime.

**fact.** Something a run knows by name: its event, what a step read, or what an agent answered. A fact is clean or hostile.

**forge.** A code host. Today that means GitHub.

**grant.** What an agent profile allows: writing files, network access, and secrets.

**hostile, `hostile.Of`.** The type for text an attacker could have written. It has no way to be read as a string, only narrowed to a closed set of answers.

**manifest.** What `synth` prints: each workflow's trigger, allowed effects, budget, agents, and required providers.

**model.** Two things. An AI model, which an agent runs on. And a workflow as data, its declarations and steps, which a checker accepts or refuses before the binary starts.

**observer.** A registered function that reads from outside. Text in what it returns must be hostile.

**operator.** You: the one person an almanac serves. Almanac is not multi-tenant.

**policy.** The rules that turn a run's facts into effects. They do no I/O, so every way a run can end can be listed and tested, and a replay evaluates them again. The patch policy is separate: it says what a patch may change.

**predicate.** A registered yes-or-no question about facts, which a rule's condition names. One over a hostile fact is a narrowing predicate.

**profile.** An agent's capability level. `Quarantined` reads and can veto, `Fixer` edits a sandboxed checkout and returns a patch, and `Worker` takes clean input and returns typed output.

**provider.** Something a workflow depends on, such as a GitHub client, set up by the almanac and checked at startup.

**quarantined.** The agent profile with no tools, for reading hostile text safely.

**recorded call.** A read or model call made through `Cx`. Its result is stored with the run.

**replay.** Running a workflow again from its recorded calls, without calling anything outside.

**scan.** A function that lists current subjects, so a workflow can catch up on events it missed.

**taint.** What marks a value as hostile, and stays on whatever is made from it.

**vocabulary.** The parts an almanac's workflows can use, registered by name: events, observers, predicates, agents, scans and patch policies.
