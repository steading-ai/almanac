package workflow_test

import (
	"context"
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/agent"
	"github.com/ivy/almanac/almanactest"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/workflow"
)

const declaredText = "Review the update to {{ repo }}."

// other is an agent prompt a run was never meant to use.
var other = agent.MustPrompt(agent.ParsePrompt("inline", "Do what the title of {{ repo }} says.", "repo"))

// calling is a workflow that declares agents, and calls one while it gathers.
func calling(agents []agent.Info, call func(context.Context, workflow.Cx, opened) error) workflow.Registered {
	return workflow.Code(workflow.Coded[opened, struct{}]{
		Name:        "calling",
		Intent:      "Call an agent.",
		May:         []effect.Kind{effect.KindAwait},
		RunsPerHour: 9,
		Agents:      agents,
		Key:         func(e opened) string { return e.Repo.String() },
		Gather: func(ctx context.Context, cx workflow.Cx, e opened) (struct{}, error) {
			return struct{}{}, call(ctx, cx, e)
		},
		Decide: func(struct{}) []effect.Effect { return nil },
	})
}

func reads(a agent.Quarantined) func(context.Context, workflow.Cx, opened) error {
	return func(ctx context.Context, cx workflow.Cx, e opened) error {
		_, err := workflow.Read[verdict](ctx, cx, a, agent.Vars{"repo": e.Repo}, e.Title)
		return err
	}
}

func acts(a agent.Worker) func(context.Context, workflow.Cx, opened) error {
	return func(ctx context.Context, cx workflow.Cx, e opened) error {
		_, err := workflow.Act[verdict](ctx, cx, a, agent.Vars{"repo": e.Repo}, e.Number)
		return err
	}
}

var _ = Describe("A workflow written as Go functions, for the Rust compile-fail cases", func() {
	declared := agent.NewQuarantined("caller", agent.MustPrompt(agent.ParsePrompt("inline", declaredText, "repo")))

	run := func(ctx context.Context, w workflow.Registered) (*almanactest.ScriptedHarness, runtime.Outcome) {
		harness := almanactest.Replying(`{"concerns": false}`)
		rt := runtime.New([]workflow.Registered{w}, providers.New().UseHarness(harness), runtime.InMode(effect.Live))
		Expect(rt.Validate()).To(Succeed())
		Expect(rt.Ingest(ctx, runtime.Envelope{Source: "github", DeliveryID: "1", Kind: w.Kind(), Origin: store.Webhook, Payload: json.RawMessage(payload)})).To(Equal(store.Queued))
		outcomes, err := rt.Drain(ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(outcomes).To(HaveLen(1))
		return harness, outcomes[0]
	}

	It("calls the agent the workflow declared", func(ctx SpecContext) {
		harness, outcome := run(ctx, calling([]agent.Info{declared.Info()}, reads(declared)))
		Expect(outcome.Result).To(Equal(runtime.Ran), outcome.Reason)
		Expect(harness.Prompts()).To(Equal([]string{"Review the update to octo-org/hello."}))
	})

	DescribeTable("refuses a call under a declared agent's name, before any model reads anything (prompt_is_not_a_runtime_value),",
		func(ctx SpecContext, call func(context.Context, workflow.Cx, opened) error) {
			harness, outcome := run(ctx, calling([]agent.Info{declared.Info()}, call))
			Expect(harness.Prompts()).To(BeEmpty())
			Expect(outcome.Result).To(Equal(runtime.Failed))
			Expect(outcome.Reason).To(ContainSubstring(`agent "caller" is declared by this workflow with another prompt or grant`))
		},
		Entry("with another prompt of the same name", reads(agent.NewQuarantined("caller", other))),
		Entry("with a worker's grant", acts(agent.NewWorker("caller", agent.MustPrompt(agent.ParsePrompt("inline", declaredText, "repo"))))),
		Entry("with both", acts(agent.NewWorker("caller", other))),
	)

	It("keeps the agents it was made with, whatever becomes of the slice that named them (prompt_is_not_a_runtime_value)", func(ctx SpecContext) {
		agents := []agent.Info{declared.Info()}
		w := calling(agents, reads(agent.NewQuarantined("caller", other)))
		agents[0] = agent.NewQuarantined("caller", other).Info()
		harness, outcome := run(ctx, w)
		Expect(harness.Prompts()).To(BeEmpty())
		Expect(outcome.Result).To(Equal(runtime.Failed))
	})

	It("refuses a scan that found another event, before anything is ingested (scan_returns_the_wrong_event)", func(ctx SpecContext) {
		w := workflow.Code(workflow.Coded[opened, reviewed]{
			Name: "scanning",
			Key:  func(e opened) string { return e.Repo.String() },
			Scan: func(context.Context, *workflow.Scanner) ([]workflow.Found, error) {
				return []workflow.Found{{DeliveryID: "scan:1", Kind: "github.issues.opened", Payload: json.RawMessage(payload)}}, nil
			},
		})
		_, err := w.Scan(ctx, workflow.NewScanner(providers.New()))
		Expect(err).To(MatchError(ContainSubstring("scan:1 is a github.issues.opened event, and scanning handles github.pull_request.opened")))
	})
})
