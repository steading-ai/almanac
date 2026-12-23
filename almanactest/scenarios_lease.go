package almanactest

import (
	"context"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/workflow"
)

// scriptedLease is held in each of terms in turn, once per question, and then in the last.
type scriptedLease struct {
	terms []int64
	alone bool
}

func (l *scriptedLease) Hold(context.Context) (int64, error) {
	term := l.terms[0]
	if len(l.terms) > 1 {
		l.terms = l.terms[1:]
	}
	return term, nil
}

func (l *scriptedLease) Alone(context.Context) (bool, error) { return l.alone, nil }

// describeLease is one process running and delivering at a time (R-54).
func describeLease(w *world) {
	leased := func(l *scriptedLease) *runtime.Runtime {
		w.registry.ChecksFail = true
		return w.runtime([]workflow.Registered{dependencyUpdates}, runtime.InMode(effect.Live), runtime.WithLease(l))
	}
	// decided is a run that ended, leaving two effects to deliver.
	decided := func() {
		ginkgo.GinkgoHelper()
		before := leased(&scriptedLease{terms: []int64{1}})
		w.ingest(before, pr("d1", "owner/repo"))
		ran(only(w.drain(before)))
	}

	ginkgo.It("a process without the lease queues, and runs and delivers nothing", func() {
		decided()
		rt := leased(&scriptedLease{terms: []int64{0}})
		w.ingest(rt, pr("d2", "owner/other"))
		outcomes, err := rt.Settle(w.ctx)
		gomega.Expect(err).To(gomega.MatchError(runtime.ErrHeldElsewhere))
		gomega.Expect(outcomes).To(gomega.BeEmpty())
		_, err = rt.Deliver(w.ctx)
		gomega.Expect(err).To(gomega.MatchError(runtime.ErrHeldElsewhere))
		gomega.Expect(w.forge.Calls()).To(gomega.BeEmpty())
		gomega.Expect(w.harness.Calls()).To(gomega.Equal(1), "the run before")
	})

	ginkgo.It("a process that loses the lease stops delivering at the next effect", func() {
		decided()
		delivered, err := leased(&scriptedLease{terms: []int64{1, 1, 0}}).Deliver(w.ctx)
		gomega.Expect(err).To(gomega.MatchError(runtime.ErrHeldElsewhere))
		gomega.Expect(delivered).To(gomega.HaveLen(1))
		gomega.Expect(w.deliver(leased(&scriptedLease{terms: []int64{1}}))).To(gomega.HaveLen(1), "the other is left for the new holder")
	})

	ginkgo.It("a process that lost the lease and took it back reads again what is undelivered", func() {
		decided()
		// Another process delivers everything between the list being read and the first effect.
		between := &interrupting{scriptedLease: scriptedLease{terms: []int64{1, 2}}, then: func() {
			gomega.Expect(w.deliver(leased(&scriptedLease{terms: []int64{1}}))).To(gomega.HaveLen(2))
		}}
		rt := w.runtime([]workflow.Registered{dependencyUpdates}, runtime.InMode(effect.Live), runtime.WithLease(between))
		gomega.Expect(w.deliver(rt)).To(gomega.BeEmpty())
		gomega.Expect(w.forge.Calls()).To(gomega.HaveLen(1))
		gomega.Expect(w.tracker.Calls()).To(gomega.HaveLen(1))
	})

	ginkgo.DescribeTable("recovers runs only when no other process could be working them",
		func(term int64, alone bool, requeued int) {
			crash, cancel := context.WithCancel(w.ctx)
			w.harness.Gated()
			before := leased(&scriptedLease{terms: []int64{1}})
			w.ingest(before, pr("d1", "owner/repo"))
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				_, _ = before.Drain(crash)
			}()
			gomega.Eventually(w.harness.Calls).WithTimeout(within).Should(gomega.Equal(1))
			gomega.Expect(leased(&scriptedLease{terms: []int64{term}, alone: alone}).Recover(w.ctx)).To(gomega.Equal(requeued))
			cancel()
			gomega.Eventually(stopped).WithTimeout(within).Should(gomega.BeClosed())
		},
		ginkgo.Entry("another holds the lease", int64(0), false, 0),
		ginkgo.Entry("it holds the lease, and a former holder is still there", int64(1), false, 0),
		ginkgo.Entry("it holds the lease alone", int64(1), true, 1),
	)
}

// interrupting is a lease whose second question finds that then has happened.
type interrupting struct {
	scriptedLease
	then  func()
	asked int
}

func (l *interrupting) Hold(ctx context.Context) (int64, error) {
	if l.asked++; l.asked == 2 {
		l.then()
	}
	return l.scriptedLease.Hold(ctx)
}
