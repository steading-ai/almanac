package github_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/simforge"
)

var _ = Describe("Which repositories hold an author's pull requests", func() {
	elsewhere := hostile.MustParseSlug("owner/elsewhere")

	It("rules out the ones without any, reading past the first page", func(ctx SpecContext) {
		sim := simforge.Start()
		DeferCleanup(sim.Close)
		sim.AddRepo(simforge.PublicRepo("owner/busy"))
		sim.AddRepo(simforge.PublicRepo("owner/quiet"))
		sim.AddRepo(simforge.PublicRepo("owner/zebra"))
		for i := range 100 {
			sim.AddPull("owner/busy", simforge.RenovatePull(fmt.Sprintf("renovate/p%d", i), "Update"))
		}
		sim.AddPull("owner/zebra", simforge.RenovatePull("renovate/z", "Update"))
		human := simforge.RenovatePull("feature", "A person's change")
		human.Author = "someone"
		sim.AddPull("owner/quiet", human)

		holding, err := client(sim).Holding(ctx, "owner", simforge.Renovate)
		Expect(err).NotTo(HaveOccurred())
		Expect(holding.Has(hostile.MustParseSlug("owner/busy"))).To(BeTrue())
		Expect(holding.Has(hostile.MustParseSlug("Owner/Zebra"))).To(BeTrue(), "GitHub ignores case in names")
		Expect(holding.Has(hostile.MustParseSlug("owner/quiet"))).To(BeFalse())
		Expect(sim.Reads()).To(HaveLen(2))

		people, err := client(sim).Holding(ctx, "owner", "someone")
		Expect(err).NotTo(HaveOccurred())
		Expect(people.Has(hostile.MustParseSlug("owner/quiet"))).To(BeTrue(), "a person is searched for by login")
	})

	DescribeTable("rules nothing out when the search cannot be trusted",
		func(ctx SpecContext, status int, body string) {
			_, url := newRecorder(status, body)
			holding, err := github.New(url, github.Token("token")).Holding(ctx, "owner", simforge.Renovate)
			Expect(err).NotTo(HaveOccurred())
			Expect(holding.Has(elsewhere)).To(BeTrue())
		},
		Entry("GitHub calls it incomplete", 200, `{"total_count": 0, "incomplete_results": true, "items": []}`),
		Entry("there are more results than GitHub serves", 200, `{"total_count": 1001, "items": []}`),
		Entry("it ends early", 200, `{"total_count": 3, "items": []}`),
		Entry("an item names no repository", 200, `{"total_count": 1, "items": [{}]}`),
		Entry("GitHub refuses the query", 422, `{"message": "Validation Failed"}`),
	)

	It("reports any other refusal", func(ctx SpecContext) {
		_, url := newRecorder(403, `{}`)
		_, err := github.New(url, github.Token("token")).Holding(ctx, "owner", simforge.Renovate)
		Expect(err).To(HaveOccurred())
	})
})
