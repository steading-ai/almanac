# Authoring API

What a workflow and an almanac are written with. A workflow is a model, written with package `dsl` over the parts registered in a vocabulary with package `vocab`. `go doc ./dsl` and `go doc ./vocab`, run in your clone, document the rest.

## Application entrypoint

`app.Almanac` is one binary, and its `Main()` method runs the command line. `Execute` does the same with arguments and output you pass, for tests.

| Field | Meaning |
|---|---|
| `Name` | The binary's name. Its rows and its cursor in the deliveries log are kept under it. |
| `Vocabulary` | What the models are written in. |
| `Models` | The workflows. Each is checked when the binary starts, and a binary with one that is refused does not start. |
| `Workflows` | Workflows written as Go functions, such as `workflow.Code` values in tests. |
| `Limits` | The limits the binary declares. Config can only tighten them. |
| `Setup` | Makes the providers. Leave out one that is not configured, and every verb names what is missing. |
| `Verbs`, `Commands` | Commands of the almanac's own. |

## Declarations

`dsl.Define(name, parts...)` takes declarations in any order, and steps in the order a run takes them. It never fails: the checker says what is wrong with the result. Package `dsl` is meant to be dot-imported.

| Declaration | Required | Meaning |
|---|---|---|
| `Intent` | Yes | One sentence, shown in the manifest. |
| `On` | Yes | The event that triggers it. |
| `Key` | Yes | Clean fields of the event, joined with `:`, that correlate events. One run is active per key. |
| `May` | For any effect | The kinds of effect it may produce: `Attests`, `Awaits`, `Files`, `Asks`, `Pushes`, `Resolves`. A model that produces another is refused. |
| `Limits(PerHour(n))` | Yes | Its budget. |
| `Limits(MaxAttempts(n))` | To test `Spent` | How many patches a key may have in 14 days. |
| `When` | No | A condition over the event alone, to ignore an event before a run starts. |
| `Scan` | No | A registered scan, for catching up. |
| `Subjects` | No | What the event is about, such as `RepoSubject(repo)`, which connects workflows. |
| `Links` | No | Other subjects, known only once a run has gathered. |

## Facts

A step reads and produces facts through typed handles.

| Handle | Meaning |
|---|---|
| `EventOf(part)` | The event that triggered the run. |
| `Fact[T](name)` | A clean fact. A condition can test it, and an effect can be filled from it. |
| `Field[F](fact, name)` | A clean field of a fact, by its JSON name. |
| `Hostile[T](name)` | A hostile fact. Only a narrowing predicate, a map, an observer or an agent reads it. |
| `HostileField[F](fact, name)` | A hostile field of a clean fact. |
| `Age`, `Attempts`, `AttemptsUsed`, `Checked` | Built in: the release's age, what was tried on this key before, and what the patch policy said. |

## Steps

Each takes an ID and a label a person reads.

| Step | What it does |
|---|---|
| `Observe` | Reads a fact from outside with a registered observer, and records it. |
| `Measure` | Measures a release's age against a minimum, producing `Age`. A fixer needs one before it. |
| `CountAttempts` | Reads what was tried on this key before, producing `Attempts`. Without it, `Attempts` is read when first needed. |
| `Hold` | Posts a status as `pending` straight away, before an agent starts. |
| `Screen` | Asks a classifier about hostile text, and can stop the run before any agent starts. It gates spending, never safety. |
| `Read` | Asks a quarantined agent. Its answer is hostile. |
| `Repair` | Asks a fixer. Its answer is hostile, usually a patch. |
| `Act` | Asks a worker. Its input and its answer are clean. |
| `CheckPatch` | Checks an agent's patch with a policy, producing `Checked`. |
| `Decide` | Tries its rules in order. The first that matches ends the run with its effects. If none does, the run goes on. |

An agent step takes `Input(name, fact)` for what the agent reads, `Var(name, fact)` for a prompt variable, and `CheckoutAt(repo, sha)`.

## Rules and conditions

`Rule(id, label, condition, effects...)` ends the run when its condition holds, and one with no effects decides to do nothing. `Otherwise(id, label, effects...)` always matches. The flow ends with a `Decide` whose last rule is an `Otherwise`, so every way a run can end has a name.

A condition is `fact.Is(predicate)`, `Both(a, b, predicate)`, or `All`, `Any` and `Not` of others. These predicates are built in:

| Predicate | Holds when |
|---|---|
| `Cooled`, `Young`, `Unknown` | `Age` is past the minimum, short of it, or nothing dates the release. |
| `Spent`, `Asked` | `Attempts` has reached `MaxAttempts`, or a person was already asked. |
| `Accepted`, `Empty`, `Refused` | `Checked` is a patch the policy accepted, one that changes nothing, or one it refused. |

## Effects

| Effect | What it does |
|---|---|
| `Attest` | Posts a status on a commit: `Pending`, `Success` or `Failure`. |
| `Await` | Records that a run is waiting for something, and does nothing else. |
| `File` | Files an issue. |
| `Ask`, `AskOnce` | Asks a person. With `.OnPull(number)` it comments on that pull request, mentioning and assigning them. Without it, it files an issue that does the same. `AskOnce` asks once for each key, and `.ThenAwait(reason)` says what happens after that. |
| `Push` | Commits a checked patch to a pull request's own branch. The model is refused unless a patch the policy accepted reaches it. `.Holding(context)` posts `pending` on the new commit before the branch moves. |
| `Resolve` | Closes tracker work with its evidence attached. The item is `Named(name)` for the tracker's own name for an entry, or `Filed(key...)` for whatever this workflow filed under one of its keys. The GitHub tracker closes only issues labelled `almanac`. |

A title, a question's title and `Resolve`'s evidence are each `Title("format %d")`, a constant format filled from clean facts. `.With(body)` adds the text: `Saying` for a literal, `ShowingText` for hostile text, and `Showing(fact, map)` for any other hostile fact.

## The vocabulary

`vocab.New()` makes one, and each registration takes a name and a label and returns a typed part for the DSL.

| Registration | Registers |
|---|---|
| `vocab.Event[E]` | An event type. |
| `vocab.Observer` | A function that reads from outside, and the providers it needs. |
| `vocab.PublishTime` | A function that finds when a release was published, for `Measure`. |
| `vocab.Predicate`, `vocab.Predicate2` | A yes-or-no question about clean values. |
| `vocab.Narrowing`, `vocab.Narrowing2` | A yes-or-no question about hostile values. |
| `vocab.Classifier` | A function that sorts a hostile value into a closed set. |
| `vocab.Map` | A function that turns a hostile value into hostile text, for a body. |
| `vocab.Reader`, `vocab.Fixer`, `vocab.Worker` | An agent, by its profile. |
| `vocab.Scan` | A function that lists current subjects as events. |
| `vocab.Policy` | A patch policy. `DefaultPolicy` is built in. |

An observer, publish time or scan names each provider it reads through with `providers.Require[T]()`, and gets it with `workflow.Get[T]`. A part that asks for one it did not name fails when a run reaches it. `synth` lists the names, and start-up checks that each is provided.

## Types

| Type | Meaning |
|---|---|
| `hostile.Of[T]` | A value an attacker could have written. `hostile.Narrow` gets a `bool` from it, `hostile.Classify` a member of a closed set. `hostile.Map` and `hostile.Join` stay hostile, and `hostile.Zip` pairs two. |
| `hostile.Slug`, `hostile.Sha` | Validated identifiers. |
| `hostile.Title` | A title built only from a constant format and clean values, with `hostile.Titlef`. |
| `hostile.Closed` | Embedded in a type to declare a closed set of values. |

`hostile.DecodeClean` reads JSON from outside into a type that holds only numbers, bools and validated values, and `hostile.Decode` keeps the result hostile. A registered type with a bare `string` field is refused when the binary starts.

The functions given to `Narrow`, `Classify` and `Map` are named functions, not closures. `tools/hostilevet` checks that, and more: [Safety rules](safety-rules.md) lists each rule and what enforces it. It is a `go vet` tool, and an almanac outside this repository has to run it itself, as [Your first workflow](first-workflow.md) shows.

## Events

A type is an event when it has `Kind`, `AlsoKinds` and `Parse(p *wire.Payload)`. In `Parse`, `wire.Field` reads a clean value, `wire.OptionalField`, `wire.List` and `wire.Member` its variants, and `p.Text`, `p.OptionalText` and `p.TextList` read text as hostile. Package `github/events` has the generated ones.

## Prompts

`agent.MustPrompt(agent.LoadPrompt(files, "fixer.md", "repo"))` loads a Markdown file from an embedded `prompts/`. Each `{{ name }}` in it must be a variable declared here, and each declared variable must be used, or the binary does not start. A variable takes only a clean value.

## Agents

| Constructor | Profile | Can |
|---|---|---|
| `agent.NewQuarantined` | Quarantined | Read hostile input with no tools, and return a hostile answer. |
| `agent.NewFixer` | Fixer | Edit a sandboxed checkout with no network, and return a hostile patch. Needs a release that has cooled. |
| `agent.NewWorker` | Worker | Take clean input and return a clean answer. |

## Testing

| Tool | Use |
|---|---|
| `check.Check(vocabulary, model)` | Says what is wrong with a model, as start-up does. |
| `model.Workflow.Endings()` | Every way a run can end, for a test that walks them all. |
| `engine.New`, `runtime.New` | Run a model in a test, as [Write a workflow for real pull requests](writing-workflows.md#test-it) shows. |
| `almanactest` | Fakes: `ScriptedHarness`, an agent that replies from a script, `FakeForge`, `FakeTracker`, `FakeSweep` and `FixedClassifier`. |
| `clock.Fake` | A clock a test moves. |
| `simforge` | A local GitHub with signed webhooks and failure injection. |
