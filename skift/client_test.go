package skift_test

import (
	"encoding/json"
	"errors"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/hostile/reveal"
	"github.com/ivy/almanac/skift"
)

var _ = Describe("The skift client", func() {
	var graph *fake
	var client *skift.Client
	mine := skift.NodeFilter{Projects: []string{"repo"}, Labels: []string{"almanac"}}

	BeforeEach(func(ctx SpecContext) {
		graph = &fake{projects: []string{"repo"}}
		server := httptest.NewServer(graph)
		DeferCleanup(server.Close)
		client = skift.NewClient(server.URL)
		tracker := skift.NewTracker(server.URL)
		for _, k := range []string{key, "run-1:1", "run-1:2"} {
			Expect(tracker.File(ctx, k, issue("Fix "+k, "details"))).To(Succeed())
		}
		graph.forget()
	})

	titles := func(nodes []hostile.Of[json.RawMessage]) []string {
		GinkgoHelper()
		var out []string
		for _, n := range nodes {
			read, err := hostile.Decode[struct {
				Title string `json:"title"`
			}](n)
			Expect(err).NotTo(HaveOccurred())
			out = append(out, reveal.Value(read).Title)
		}
		return out
	}

	It("reads the nodes of every page", func(ctx SpecContext) {
		graph.pageSize = 1
		nodes, err := client.Nodes(ctx, mine, skift.Summary)
		Expect(err).NotTo(HaveOccurred())
		Expect(titles(nodes)).To(Equal([]string{"Fix run-1:0", "Fix run-1:1", "Fix run-1:2"}))
		Expect(graph.asked("ListNodes")).To(HaveLen(3))
	})

	It("reads only the nodes in a status", func(ctx SpecContext) {
		graph.nodes[1]["status"] = "done"
		filter := mine
		filter.Status = skift.Open
		nodes, err := client.Nodes(ctx, filter, skift.Summary)
		Expect(err).NotTo(HaveOccurred())
		Expect(titles(nodes)).To(Equal([]string{"Fix run-1:0", "Fix run-1:2"}))
	})

	It("says with what code skift refused, and not what it said", func(ctx SpecContext) {
		_, err := client.Nodes(ctx, skift.NodeFilter{Projects: []string{"absent"}}, skift.Refs)
		var refusal *skift.Refusal
		Expect(errors.As(err, &refusal)).To(BeTrue())
		Expect(*refusal).To(Equal(skift.Refusal{Status: 404, Code: "not_found"}))
		Expect(err).To(MatchError("listing nodes: skift refused the request: HTTP 404, code `not_found`"))
	})
})
