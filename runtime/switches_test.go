package runtime_test

import (
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("The tracker of a read-only runtime", func() {
	It("refuses every write", func(ctx SpecContext) {
		refused := MatchError(ContainSubstring("read-only"))
		Expect(runtime.RefusedTracker.File(ctx, "run-1:0", effect.Issue{})).To(refused)
		Expect(runtime.RefusedTracker.Ask(ctx, "run-1:0", effect.Question{})).To(refused)
		Expect(runtime.RefusedTracker.Resolve(ctx, "run-1:0", effect.Closing{})).To(refused)
	})
})
