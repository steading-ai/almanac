package github_test

import (
	"fmt"
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/simforge"
)

// Run numbers count up, so anyone can work out the next keys, and anyone may comment on a
// public repository.
var _ = Describe("A marker someone else wrote", func() {
	const marked = "nice <!-- almanac:run-57:1 -->"

	tracker := func(sim *simforge.Forge, auth github.Auth) *github.Issues {
		return github.NewIssues(github.New(sim.URL(), auth, github.Retrying(quick())), "")
	}
	stranger := func(sim *simforge.Forge) *github.Client {
		sim.AddUser("stranger", "stranger")
		return github.New(sim.URL(), github.Token("stranger"), github.Retrying(quick()))
	}

	for _, name := range []string{"a personal token", "an App"} {
		var auth github.Auth = github.Token("token")
		if name == "an App" {
			auth = app()
		}
		It("does not stop a question on a pull request, which is still asked once, as "+name, func(ctx SpecContext) {
			sim, number := scripted()
			Expect(stranger(sim).Post(ctx, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), map[string]string{"body": marked})).To(Succeed())

			for range 3 {
				Expect(tracker(sim, auth).Ask(ctx, "run-57:1", question(number, "details"))).To(Succeed())
			}
			Expect(creations(sim)).To(Equal(2), "the stranger's comment, and one question")
		})

		It("does not stop an issue being filed, which is still filed once, as "+name, func(ctx SpecContext) {
			sim, _ := scripted()
			// An issue template can put the label on an issue anyone opens.
			Expect(stranger(sim).Post(ctx, "/repos/"+repo+"/issues", map[string]any{"title": "x", "body": marked, "labels": []string{"almanac"}})).To(Succeed())

			for range 3 {
				Expect(tracker(sim, auth).File(ctx, "run-57:1", work("details"))).To(Succeed())
			}
			Expect(creations(sim)).To(Equal(2), "the stranger's issue, and one of its own")
		})
	}

	It("does not have the issue it is on closed", func(ctx SpecContext) {
		sim, _ := scripted()
		Expect(stranger(sim).Post(ctx, "/repos/"+repo+"/issues", map[string]any{"title": "x", "body": marked, "labels": []string{"almanac"}})).To(Succeed())
		before := len(sim.Writes())
		closing := effect.Closing{Target: slug, Keys: []string{"run-57:1"}, Evidence: "done"}
		Expect(tracker(sim, github.Token("token")).Resolve(ctx, "run-58:0", closing)).To(Succeed())
		Expect(sim.Writes()).To(HaveLen(before))
	})

	It("does not stop the evidence being given when an issue is closed", func(ctx SpecContext) {
		sim, _ := scripted()
		ours := tracker(sim, github.Token("token"))
		Expect(ours.File(ctx, "run-56:0", work("details"))).To(Succeed())
		Expect(stranger(sim).Post(ctx, "/repos/"+repo+"/issues/2/comments", map[string]string{"body": marked})).To(Succeed())
		closing := effect.Closing{Target: slug, Keys: []string{"run-56:0"}, Evidence: "done"}
		Expect(ours.Resolve(ctx, "run-57:1", closing)).To(Succeed())
		Expect(creations(sim)).To(Equal(3), "the issue, the stranger's comment, and the evidence")
	})

	// Posting without knowing would post again on every attempt.
	It("is an error, and nothing is posted, while GitHub does not say who Almanac is", func(ctx SpecContext) {
		sim, number := scripted()
		Expect(stranger(sim).Post(ctx, fmt.Sprintf("/repos/%s/issues/%d/comments", repo, number), map[string]string{"body": marked})).To(Succeed())
		sim.FailRequests("/user", simforge.ServerError(http.StatusForbidden))
		ours := tracker(sim, github.Token("token"))
		Expect(ours.Ask(ctx, "run-57:1", question(number, "details"))).To(MatchError(ContainSubstring("403")))
		Expect(creations(sim)).To(Equal(1))

		Expect(ours.Ask(ctx, "run-57:1", question(number, "details"))).To(Succeed())
		Expect(creations(sim)).To(Equal(2))
	})

	DescribeTable("does not pass for a commit Almanac pushed",
		func(ctx SpecContext, message string) {
			sim, number := scripted()
			commit := commitOf(sim, number, branch)
			sim.MoveBranch(repo, int(number), strings.Repeat("b", 40), message)
			Expect(forge(sim).Push(ctx, "run-57:1", commit)).To(MatchError(ContainSubstring("moved")))
		},
		Entry("by its trailer", "chore: mine\n\nAlmanac-Key: run-57:1"),
		Entry("by quoting the trailer", "chore: mine, not Almanac-Key: run-57:1 at all"),
	)

	It("does not pass for a commit under a key that starts the same", func(ctx SpecContext) {
		sim, number := scripted()
		commit := commitOf(sim, number, branch)
		Expect(forge(sim).Push(ctx, "run-57:10", commit)).To(Succeed())
		Expect(forge(sim).Push(ctx, "run-57:1", commit)).To(MatchError(ContainSubstring("moved")))
	})
})
