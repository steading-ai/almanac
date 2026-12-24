package buildfailures_test

import (
	"context"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/simforge"
)

// requestTries is how often this world's GitHub client tries a request before it gives up.
const requestTries = 2

// unreliable is a forge that cannot be reached for pushes while it is down.
type unreliable struct {
	effect.Forge
	down bool
}

func (u *unreliable) Push(ctx context.Context, key string, commit effect.Commit) error {
	if u.down {
		return diag.Unreachable("pushing", "502")
	}
	return u.Forge.Push(ctx, key, commit)
}

// The webhook was lost, so a scan finds the red build.
var _ = Describe("A red build found by a scan as GitHub goes down", func() {
	var w *world
	BeforeEach(func() {
		w = newWorld(fixedMain).released(cooledAge)
		w.sim.AddSuite(repoName, simforge.FinishedSuite(w.head(), branch, "failure", buildLog))
	})
	// passes has a daemon scan and settle every quarter of an hour for d.
	passes := func(d time.Duration) {
		GinkgoHelper()
		for range int(d / (15 * time.Minute)) {
			w.Clock.Advance(15 * time.Minute)
			_, _, err := w.rt.Tick(w.ctx)
			Expect(err).NotTo(HaveOccurred())
			_, err = w.rt.Settle(w.ctx)
			Expect(err).NotTo(HaveOccurred())
		}
	}

	It("is repaired once GitHub answers, though the run that met the outage failed", func() {
		Expect(w.backfill().Queued).To(Equal(1))
		w.sim.FailRequests("/pulls", slices.Repeat([]simforge.Failure{simforge.ServerError(502)}, requestTries)...)
		outcomes, err := w.rt.Settle(w.ctx)
		Expect(err).NotTo(HaveOccurred())
		Expect(outcomes).To(ConsistOf(HaveField("Result", runtime.Failed)))

		passes(2 * time.Hour)
		Expect(w.pushes()).To(Equal(1))
		Expect(w.fixer.Calls()).To(Equal(1))
	})

	It("gets the repair already decided on, though the push met an outage of hours", func() {
		forge := &unreliable{Forge: github.NewForge(w.Client, github.DefaultAuthor()), down: true}
		providers.Provide[effect.Forge](w.set, forge)
		Expect(w.backfill().Queued).To(Equal(1))
		w.settle()
		passes(3 * time.Hour)
		Expect(w.pushes()).To(BeZero())

		forge.down = false
		passes(time.Hour)
		Expect(w.pushes()).To(Equal(1))
		Expect(w.fixer.Calls()).To(Equal(1), "the fixer was paid once")
	})
})
