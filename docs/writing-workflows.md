# Write a workflow for real pull requests

This takes an almanac from [Your first workflow](first-workflow.md) to one that reacts to GitHub events, reads current state, and posts a status. The example holds a pull request whose author wrote "do not merge".

Everything it uses is in the one module your almanac already depends on. `almanac new` pointed `go.mod` at your clone with a `replace`, because Almanac has no releases yet.

## Use a GitHub event as the trigger

The `github/events` package holds event types generated from GitHub's API description: `PullRequestOpened`, `PullRequestLabeled`, `PullRequestSynchronize`, `CheckSuiteCompleted`, and `Status`. Their kinds, such as `github.pull_request.opened`, are what `simulate` takes.

An event says something changed, and it can be stale by the time a run starts. Read what is true now with an observer, in an `Observe` step, so the result is recorded and a replay can reuse it. Create `workflows/hold-marked.go`:

```go
package workflows

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/github/events"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/vocab"
	"github.com/ivy/almanac/workflow"

	. "github.com/ivy/almanac/dsl"
)

// PullState is the pull request as GitHub shows it now.
type PullState struct {
	Head  hostile.Sha               `json:"head"`
	Draft bool                      `json:"draft"`
	Text  hostile.Of[PullStateText] `json:"text"`
}

// PullStateText is what the pull request's author wrote.
type PullStateText struct {
	Body string `json:"body"`
}

func readPull(ctx context.Context, from workflow.Lookup, opened events.PullRequestOpened) (PullState, error) {
	client, err := workflow.Get[*github.Client](from)
	if err != nil {
		return PullState{}, err
	}
	raw, err := client.Pull(ctx, opened.Repo, opened.Number)
	if err != nil {
		return PullState{}, err
	}
	return parsePull(raw)
}

func parsePull(raw hostile.Of[json.RawMessage]) (PullState, error) {
	var clean struct {
		Draft bool `json:"draft"`
		Head  struct {
			Sha hostile.Sha `json:"sha"`
		} `json:"head"`
	}
	if err := hostile.DecodeClean(raw, &clean); err != nil {
		return PullState{}, err
	}
	text, err := hostile.Decode[PullStateText](raw)
	if err != nil {
		return PullState{}, err
	}
	return PullState{Head: clean.Head.Sha, Draft: clean.Draft, Text: text}, nil
}

func isADraft(pull PullState) bool { return pull.Draft }

func bodySaysHold(text PullStateText) bool { return strings.Contains(text.Body, "do not merge") }

func saysHold(text hostile.Of[PullStateText]) bool { return hostile.Narrow(text, bodySaysHold) }

// The parts this workflow is made of.
var (
	pullOpened = vocab.Event[events.PullRequestOpened](Vocabulary, "github.pull_request.opened", "a pull request was opened")
	pullNow    = vocab.Observer(Vocabulary, "pull.now", "the pull request as GitHub shows it now",
		readPull, providers.Require[*github.Client]())
	pullIsDraft = vocab.Predicate(Vocabulary, "pull.draft", "the pull request is a draft", isADraft)
	pullMarked  = vocab.Narrowing(Vocabulary, "pull.marked", "its author wrote \"do not merge\"", saysHold)
)

// The facts it reads.
var (
	opened       = EventOf(pullOpened)
	openedRepo   = Field[hostile.Slug](opened, "repo")
	openedBranch = Field[hostile.Slug](opened, "head_branch")

	pull     = Fact[PullState]("pull")
	pullHead = Field[hostile.Sha](pull, "head")
	pullText = HostileField[PullStateText](pull, "text")
)

// HoldMarkedModel is the workflow.
var HoldMarkedModel = Define("hold-marked",
	Intent("Hold a pull request whose author says not to merge it."),
	On(pullOpened),
	Key(openedRepo, openedBranch),
	May(Attests),
	Limits(PerHour(20)),

	Observe("read", "Read the pull request", pull, pullNow, opened),
	Decide("policy", "Should it be held?",
		Rule("hold", "A draft, or marked \"do not merge\"", Any(pull.Is(pullIsDraft), pullText.Is(pullMarked)),
			Attest("demo/held", Pending, openedRepo, pullHead)),
		Otherwise("ready", "Nothing holds it", Attest("demo/held", Success, openedRepo, pullHead)),
	),
)
```

Add `HoldMarkedModel` to `Models` in `workflows/workflows.go`, as `almanac generate workflow` does for the workflows it makes.

Everything from outside is hostile until it is validated. `hostile.DecodeClean` reads only numbers, bools and validated text such as a `hostile.Sha`, and `hostile.Decode` keeps the rest hostile. The body only reaches a rule as the `bool` that `hostile.Narrow` returns.

## Supply what it needs

An observer declares the providers it reads through, here with `providers.Require[*github.Client]()`, and `synth` lists them under `requires`. Provide them in `providers.go`:

```go
package main

import (
	"context"
	"os"

	"github.com/ivy/almanac/app"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/providers"
)

// setup makes what this almanac's workflows depend on: registries, clients and model harnesses.
// Leave out one that is not configured, and check names what is missing.
func setup(_ context.Context, s app.Setting) (*providers.Set, error) {
	set := providers.New()
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		return set, nil
	}
	var options []github.Option
	if s.Switches.ReadOnly {
		options = append(options, github.ReadOnly())
	}
	client := github.New("https://api.github.com", github.Token(token), options...)
	providers.Provide(set, client)
	providers.Provide[effect.Forge](set, github.NewForge(client, github.DefaultAuthor()))
	return set, nil
}
```

`go run . check` confirms it. Without the token it stops with `almanac::provider::missing`, naming what is absent. An observer that reads through a provider it did not declare fails when a run reaches it, so declare each one.

To ask a person or file work, also provide an `effect.Tracker`: `github.NewIssues`, or `skift.NewTracker`, which files nodes in a [skift](https://github.com/steading-ai/skift) graph. Give `skift.NewTracker` skift's unix socket path or its `http(s)` URL. The target, lowercased, is the skift project (dots are fine, `/`, `#` and whitespace are not), and the project is created if skift has none. Each node carries the label `almanac-key:<h>`, the first 16 hex characters of the SHA-256 of its delivery key, which is how a retry finds it. A node whose body quotes hostile text shows it in a fence it cannot close and carries the label `untrusted-input`, so a worker that cannot handle hostile input can refuse it when it claims work. A node that quotes nothing carries no such label. The label marks a body that held hostile text, not one an attacker wrote, and its absence proves nothing: nodes filed before the label existed never get it.

## Test it

Package `simforge` is a local GitHub that sends signed webhooks, and `almanactest` holds fakes, including a scripted agent. This runs the workflow against both, and needs no network:

```go
package workflows

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ivy/almanac/almanactest"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/engine"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/simforge"
	"github.com/ivy/almanac/workflow"
)

func TestHoldMarked(t *testing.T) {
	ctx := context.Background()
	sim := simforge.Start()
	defer sim.Close()
	sim.AddRepo(simforge.PublicRepo("owner/repo"))
	pull := simforge.RenovatePull("feature", "Add a page")
	pull.Body = "Please do not merge this yet."
	number := sim.AddPull("owner/repo", pull)

	// The simulated GitHub sends its webhook here.
	deliveries := make(chan []byte, 1)
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		deliveries <- body
	}))
	defer hook.Close()
	sim.DeliverTo(hook.URL, "secret")
	sim.PullRequest(ctx, "owner/repo", number, "opened")

	forge := &almanactest.FakeForge{}
	set := providers.New()
	providers.Provide(set, github.New(sim.URL(), github.Token("t"), github.ReadOnly()))
	providers.Provide[effect.Forge](set, forge)
	holdMarked, err := engine.New(Vocabulary, HoldMarkedModel)
	if err != nil {
		t.Fatal(err)
	}
	rt := runtime.New([]workflow.Registered{holdMarked}, set, runtime.InMode(effect.Live))
	if err := rt.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Ingest(ctx, runtime.Envelope{
		Source: "test", DeliveryID: "one", Kind: "github.pull_request.opened", Payload: <-deliveries,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Settle(ctx); err != nil {
		t.Fatal(err)
	}
	if got := forge.Statuses(); len(got) != 1 || got[0].State != effect.Pending {
		t.Errorf("posted %v, want one pending status", got)
	}
}
```

`almanacs/renovate/buildfailures/buildfailures_test.go` is a complete set, with an agent and a clock.

## Add an agent

An agent is a prompt and a profile, registered in the vocabulary. The prompt is a Markdown file in `prompts/`, and the almanac does not start if the variables you declare and the ones in the file disagree. `almanacs/renovate/agents.go` declares a fixer and a reviewer. `almanacs/renovate/buildfailures/buildfailures.go` is the complete workflow, and `almanacs/renovate/wiring/wiring.go` shows how to build the harness and the sandbox a fixer needs.

## Catch up on missed events

Webhooks can be lost, so a workflow that must not miss anything declares `Scan(...)`, a function registered with `vocab.Scan` that lists current subjects as events the workflow handles. Make each one with `workflow.Scanned` or `workflow.ScannedPull`. A stable delivery ID makes scanning twice harmless.

## Run it

Your almanac runs like `almanac-renovate`: as `your-almanac run` under `contrib/systemd/almanac@.service`, with the same `DATABASE_URL` as the broker. The broker needs no change, because it passes every GitHub delivery to the shared log, and each almanac ignores kinds it has no workflow for. Two almanacs on one host need two `listen` addresses. [Run Almanac on your repositories](deploying.md) covers the broker and the service.

## React to something other than these events

Another GitHub event means adding it to `github/events/projection.toml` and running `make generate`, in your clone of Almanac. A source other than GitHub needs changes to Almanac, because the broker verifies only GitHub's signatures today. `simulate` and `backfill` still work for your own event types, as in the tutorial, and a scan can produce them from any API. `almanac generate source NAME` writes a starting event type.
