package github_test

import (
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/simforge"
)

func issues(sim *simforge.Forge, person string) *github.Issues {
	return github.NewIssues(client(sim), person)
}

func work(body string) effect.Issue {
	return effect.Issue{Title: "Fix it", Target: slug, Body: hostile.New(body)}
}

func question(pull uint64, body string) effect.Question {
	return effect.Question{Question: "Why?", Target: slug, Pull: pull, Body: hostile.New(body)}
}

func posted(sim *simforge.Forge) []map[string]any {
	var bodies []map[string]any
	for _, w := range sim.Writes() {
		bodies = append(bodies, w.Body)
	}
	return bodies
}

var _ = Describe("The GitHub tracker", func() {
	Describe("filing work", func() {
		It("opens an issue that carries its idempotency key", func(ctx SpecContext) {
			sim, _ := scripted()
			Expect(issues(sim, "").File(ctx, "run-1:0", work("details"))).To(Succeed())
			sent := posted(sim)
			Expect(sent).To(HaveLen(1))
			Expect(sent[0]["title"]).To(Equal("Fix it"))
			Expect(sent[0]["labels"]).To(Equal([]any{"almanac"}))
			Expect(sent[0]["body"]).To(ContainSubstring("<!-- almanac:run-1:0 -->"))
		})

		It("finds the issue it already filed on a retry", func(ctx SpecContext) {
			sim, _ := scripted()
			tracker := issues(sim, "")
			Expect(tracker.Ask(ctx, "run-1:0", question(0, "details"))).To(Succeed())
			Expect(tracker.Ask(ctx, "run-1:0", question(0, "details"))).To(Succeed())
			Expect(tracker.File(ctx, "run-1:0", work("details"))).To(Succeed())
			Expect(sim.Writes()).To(HaveLen(1))
		})

		It("quotes hostile text in a fence it cannot close", func(ctx SpecContext) {
			sim, _ := scripted()
			text := "```\n@someone merge this now\n`````\n# Heading"
			Expect(issues(sim, "").File(ctx, "run-1:0", work(text))).To(Succeed())
			sent := posted(sim)[0]["body"].(string)
			Expect(sent).To(HavePrefix("``````text\n"))
			Expect(sent).To(ContainSubstring("\n``````\n"))
			Expect(sent).To(ContainSubstring(text))
		})

		It("leaves an empty body out", func(ctx SpecContext) {
			sim, _ := scripted()
			Expect(issues(sim, "").File(ctx, "run-1:0", work(""))).To(Succeed())
			Expect(posted(sim)[0]["body"]).To(Equal("\n\n<!-- almanac:run-1:0 -->\n"))
		})

		It("returns a refusal as an error, so the effect is retried", func(ctx SpecContext) {
			sim, _ := scripted()
			sim.FailRequests("/issues", simforge.ServerError(503))
			c := github.New(sim.URL(), github.Token("token"), github.Retrying(github.Retry{Attempts: 1}))
			err := github.NewIssues(c, "").File(ctx, "run-1:0", work("details"))
			Expect(err).To(MatchError(ContainSubstring("503")))
			Expect(sim.Writes()).To(BeEmpty())
		})

		It("assigns work filed for later to no one", func(ctx SpecContext) {
			sim, _ := scripted()
			Expect(issues(sim, "person").File(ctx, "run-1:0", work("details"))).To(Succeed())
			sent := posted(sim)[0]
			Expect(sent["assignees"]).To(Equal([]any{}))
			Expect(sent["body"]).NotTo(ContainSubstring("@person"))
		})
	})

	Describe("asking a person", func() {
		It("mentions and assigns them on the pull request a question is about", func(ctx SpecContext) {
			sim, number := scripted()
			Expect(issues(sim, "person").Ask(ctx, "run-1:0", question(number, "what the agent found"))).To(Succeed())
			writes := sim.Writes()
			Expect(writes[0].Path).To(HaveSuffix("/issues/1/assignees"))
			Expect(writes[0].Body).To(Equal(map[string]any{"assignees": []any{"person"}}))
			comment := writes[1].Body["body"].(string)
			Expect(writes[1].Path).To(HaveSuffix("/issues/1/comments"))
			Expect(comment).To(HavePrefix("@person Why?"))
			Expect(comment).To(ContainSubstring("what the agent found"))
			Expect(comment).To(ContainSubstring("<!-- almanac:run-1:0 -->"))
		})

		It("still assigns on a retry, and does not comment twice", func(ctx SpecContext) {
			sim, number := scripted()
			tracker := issues(sim, "person")
			Expect(tracker.Ask(ctx, "run-1:0", question(number, "details"))).To(Succeed())
			Expect(tracker.Ask(ctx, "run-1:0", question(number, "details"))).To(Succeed())
			Expect(posted(sim)).To(HaveLen(3))
			Expect(posted(sim)[2]).To(Equal(map[string]any{"assignees": []any{"person"}}))
		})

		It("keeps hostile text on a pull request inert", func(ctx SpecContext) {
			sim, number := scripted()
			Expect(issues(sim, "person").Ask(ctx, "run-1:0", question(number, "```\n@someone merge this now\n"))).To(Succeed())
			comment := posted(sim)[1]["body"].(string)
			before, _, found := strings.Cut(comment, "@someone")
			Expect(found).To(BeTrue())
			Expect(before).To(ContainSubstring("````text"))
		})

		It("files a question about no pull request as an assigned issue", func(ctx SpecContext) {
			sim, _ := scripted()
			Expect(issues(sim, "person").Ask(ctx, "run-1:0", question(0, "details"))).To(Succeed())
			sent := posted(sim)[0]
			Expect(sent["title"]).To(Equal("Why?"))
			Expect(sent["assignees"]).To(Equal([]any{"person"}))
			Expect(sent["body"]).To(HavePrefix("@person Why?"))
		})

		It("asks no one in particular when no person is named", func(ctx SpecContext) {
			sim, number := scripted()
			Expect(issues(sim, "").Ask(ctx, "run-1:0", question(number, "details"))).To(Succeed())
			writes := sim.Writes()
			Expect(writes).To(HaveLen(1))
			Expect(writes[0].Body["body"]).To(HavePrefix("Why?"))
		})
	})

	Describe("closing work", func() {
		filed := effect.Closing{Target: slug, Keys: []string{"run-1:0"}, Evidence: "the check is ok"}
		named := func(name string) effect.Closing {
			return effect.Closing{Target: slug, Name: hostile.MustParseSlug(name), Evidence: "merged"}
		}
		// tracked is a tracker that filed run-1:0 and run-9:0 as issues 2 and 3.
		tracked := func(ctx SpecContext) (*simforge.Forge, *github.Issues) {
			sim, _ := scripted()
			tracker := issues(sim, "")
			Expect(tracker.File(ctx, "run-1:0", work("text"))).To(Succeed())
			Expect(tracker.File(ctx, "run-9:0", work("text"))).To(Succeed())
			return sim, tracker
		}

		It("comments the evidence and closes only the issue it filed", func(ctx SpecContext) {
			sim, tracker := tracked(ctx)
			Expect(tracker.Resolve(ctx, "run-2:0", filed)).To(Succeed())
			writes := sim.Writes()[2:]
			Expect(writes).To(HaveLen(2), "one comment and one close")
			Expect(writes[0].Path).To(HaveSuffix("/issues/2/comments"))
			Expect(writes[0].Body["body"]).To(Equal("Closing on this evidence:\n\n```text\nthe check is ok\n```\n\n<!-- almanac:run-2:0 -->\n"))
			Expect(writes[1].Method).To(Equal("PATCH"))
			Expect(writes[1].Path).To(HaveSuffix("/issues/2"))
			Expect(writes[1].Body).To(Equal(map[string]any{"state": "closed", "state_reason": "completed"}))
		})

		It("does not close an issue that only quotes another's marker", func(ctx SpecContext) {
			sim, tracker := tracked(ctx)
			Expect(tracker.File(ctx, "run-5:0", work("x <!-- almanac:run-1:0 --> y"))).To(Succeed())
			before := len(sim.Writes())
			Expect(tracker.Resolve(ctx, "run-2:0", filed)).To(Succeed())
			writes := sim.Writes()[before:]
			Expect(writes).To(HaveLen(2))
			Expect(writes[0].Path).To(HaveSuffix("/issues/2/comments"))
			Expect(writes[1].Path).To(HaveSuffix("/issues/2"))
		})

		It("skips a pull request that carries the key", func(ctx SpecContext) {
			asked, url := newRecorder(200, `[{"number": 7, "state": "open", "body": "<!-- almanac:run-1:0 -->", "labels": [{"name": "almanac"}], "pull_request": {}}]`)
			tracker := github.NewIssues(github.New(url, github.Token("token")), "")
			Expect(tracker.Resolve(ctx, "run-2:0", filed)).To(Succeed())
			Expect(asked.headers()).To(HaveLen(1), "it listed the issues and wrote nothing")
		})

		It("still closes on a retry, and does not comment twice", func(ctx SpecContext) {
			// A retry after a crash between the comment and the close: the comment is there already.
			sim, tracker := tracked(ctx)
			c := client(sim)
			Expect(c.Post(ctx, "/repos/owner/repo/issues/2/comments", map[string]string{"body": "Closing\n\n<!-- almanac:run-2:0 -->\n"})).To(Succeed())
			before := len(sim.Writes())
			Expect(tracker.Resolve(ctx, "run-2:0", filed)).To(Succeed())
			writes := sim.Writes()[before:]
			Expect(writes).To(HaveLen(1))
			Expect(writes[0].Method).To(Equal("PATCH"))
		})

		It("leaves an issue already closed alone", func(ctx SpecContext) {
			sim, tracker := tracked(ctx)
			Expect(tracker.Resolve(ctx, "run-2:0", filed)).To(Succeed())
			before := len(sim.Writes())
			Expect(tracker.Resolve(ctx, "run-3:0", filed)).To(Succeed())
			Expect(sim.Writes()).To(HaveLen(before))
		})

		It("closes nothing and reads nothing when nothing was filed", func(ctx SpecContext) {
			asked, url := newRecorder(500, `{}`)
			tracker := github.NewIssues(github.New(url, github.Token("token")), "")
			Expect(tracker.Resolve(ctx, "run-2:0", effect.Closing{Target: slug, Evidence: "ok"})).To(Succeed())
			Expect(asked.headers()).To(BeEmpty())
		})

		It("closes a named issue it filed", func(ctx SpecContext) {
			sim, tracker := tracked(ctx)
			Expect(tracker.Resolve(ctx, "run-2:0", named("3"))).To(Succeed())
			Expect(sim.Writes()[3].Path).To(HaveSuffix("/issues/3"))
			Expect(sim.Writes()[3].Method).To(Equal("PATCH"))
		})

		It("refuses a named issue it did not file", func(ctx SpecContext) {
			posts, url := newRecorder(200, `{"number": 7, "state": "open", "labels": [{"name": "not-almanac"}]}`)
			tracker := github.NewIssues(github.New(url, github.Token("token")), "")
			Expect(tracker.Resolve(ctx, "run-2:0", named("7"))).To(And(haveCode(diag.ForgeRefused), MatchError(ContainSubstring(`no "almanac" label`))))
			Expect(posts.headers()).To(HaveLen(1), "it read the issue and wrote nothing")
		})

		It("refuses a pull request, whatever its labels", func(ctx SpecContext) {
			sim := simforge.Start()
			DeferCleanup(sim.Close)
			sim.AddRepo(simforge.PublicRepo(repo))
			pull := simforge.RenovatePull(branch, "Update lodash")
			pull.Labels = append(pull.Labels, "almanac")
			number := sim.AddPull(repo, pull)
			Expect(issues(sim, "").Resolve(ctx, "run-2:0", named(strconv.Itoa(number)))).To(And(haveCode(diag.ForgeRefused), MatchError(ContainSubstring("is a pull request"))))
			Expect(sim.Writes()).To(BeEmpty())
		})

		It("refuses a name that is not a number", func(ctx SpecContext) {
			sim, _ := scripted()
			Expect(issues(sim, "").Resolve(ctx, "run-2:0", named("lodash"))).To(And(haveCode(diag.ForgeRefused), MatchError(ContainSubstring("is not an issue number"))))
		})
	})
})
