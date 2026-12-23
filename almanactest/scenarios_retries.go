package almanactest

import (
	"context"
	"errors"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/workflow"
)

// trackerWith is a tracker whose questions fail with err while it is set.
type trackerWith struct {
	*FakeTracker
	err error
	// asked is how many times it was asked, answered or not.
	asked int
}

func (t *trackerWith) Ask(ctx context.Context, key string, question effect.Question) error {
	t.asked++
	if t.err != nil {
		return t.err
	}
	return t.FakeTracker.Ask(ctx, key, question)
}

// describeRetries is work a scan found surviving an outage of the forge (R-31, R-35).
func describeRetries(w *world) {
	var (
		// reading is what the workflow's read of the forge fails with, and reads how many it made.
		reading error
		reads   int
		tracker *trackerWith
		rt      *runtime.Runtime
	)
	ginkgo.BeforeEach(func() {
		f := newFleet(1)
		reading, reads, tracker = nil, 0, &trackerWith{FakeTracker: w.tracker}
		asksOnce := workflow.Code[pullRequest](workflow.Coded[pullRequest, *pullRequest]{
			Name: "asks-once", Intent: "Ask about a pull request once.", RunsPerHour: 100,
			May: []effect.Kind{effect.KindAwait, effect.KindAsk},
			Key: func(pr pullRequest) string { return pr.Repo.String() + ":" + pr.Branch.String() },
			Gather: func(ctx context.Context, cx workflow.Cx, pr pullRequest) (*pullRequest, error) {
				reads++
				if attempts, err := cx.Attempts(ctx); err != nil || attempts.Asked {
					return nil, err
				}
				return &pr, reading
			},
			Decide: func(pr *pullRequest) []effect.Effect {
				if pr == nil {
					return []effect.Effect{effect.Await{Until: "a person to answer"}}
				}
				return []effect.Effect{effect.Ask{Question: hostile.Titlef("Is this right?"), Target: pr.Repo}}
			},
			Scan: f.scan,
		})
		set := providers.Provide[effect.Tracker](w.providers(), tracker)
		rt = w.runtimeWith(set, []workflow.Registered{asksOnce}, runtime.InMode(effect.Live))
	})
	// passes has a daemon scan and settle through d, waking every five minutes.
	passes := func(d time.Duration) {
		ginkgo.GinkgoHelper()
		for range int(d / (5 * time.Minute)) {
			_, _, err := rt.Tick(w.ctx)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			_, err = rt.Settle(w.ctx)
			gomega.Expect(err).NotTo(gomega.HaveOccurred())
			w.clock.Advance(5 * time.Minute)
		}
	}
	unreachable := diag.Unreachable("asking", "502")
	const day = 24 * time.Hour

	ginkgo.It("a run that failed in an outage is tried again by a later scan", func() {
		reading = unreachable
		passes(10 * time.Minute)
		gomega.Expect(reads).To(gomega.Equal(1))
		reading = nil
		passes(time.Hour)
		gomega.Expect(tracker.Filed()).To(gomega.HaveLen(1))
		passes(2 * day)
		gomega.Expect(reads).To(gomega.Equal(2), "and once it has worked, it is not tried again")
	})

	ginkgo.It("a run that always fails is tried a bounded number of times", func() {
		reading = errors.New("this never works")
		passes(7 * day)
		gomega.Expect(reads).To(gomega.Equal(6))
	})

	ginkgo.It("an effect outlasts an outage of hours", func() {
		tracker.err = unreachable
		passes(6 * time.Hour)
		gomega.Expect(tracker.asked).To(gomega.BeNumerically("<", 40), "with pauses between attempts")
		tracker.err = nil
		passes(time.Hour)
		gomega.Expect(tracker.Filed()).To(gomega.HaveLen(1))
		gomega.Expect(reads).To(gomega.Equal(1), "without deciding again")
	})

	ginkgo.It("a question given up on after days is decided and asked again by a later scan", func() {
		tracker.err = unreachable
		passes(3 * day)
		tracker.err = nil
		passes(3 * day)
		gomega.Expect(tracker.Filed()).To(gomega.HaveLen(1))
	})

	ginkgo.It("an effect the forge refuses is given up on in minutes, so its key is free", func() {
		tracker.err = diag.Refused("asking", 410)
		passes(5 * time.Minute)
		gomega.Expect(reads).To(gomega.Equal(1))
		for range 40 {
			w.deliver(rt)
			w.clock.Advance(30 * time.Second)
		}
		gomega.Expect(tracker.asked).To(gomega.Equal(5))
	})
}
