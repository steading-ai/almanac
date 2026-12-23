package almanactest

import (
	"context"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/workflow"
)

// handover is how long the processes of these scenarios wait before they conclude that another
// is gone. It is long beside what a live one takes to be heard from again, even on a busy host.
const handover = 2 * time.Second

// describeProcesses is several processes of one almanac, across crashes and outages (R-54).
func describeProcesses(w *world) {
	updates := []workflow.Registered{dependencyUpdates}
	ginkgo.BeforeEach(func() {
		if w.processes == nil {
			ginkgo.Skip("this store has no lease")
		}
		w.registry.ChecksFail = true
	})
	process := func() (*runtime.Runtime, Process) {
		p := w.processes(handover)
		rt := w.runtime(updates, runtime.InMode(effect.Live), runtime.WithLease(p.Lease))
		rt.OutlastStore()
		return rt, p
	}
	holds := func(p Process) {
		ginkgo.GinkgoHelper()
		gomega.Expect(p.Lease.Hold(w.ctx)).NotTo(gomega.BeZero())
	}
	stands := func(p Process) {
		ginkgo.GinkgoHelper()
		gomega.Expect(p.Lease.Hold(w.ctx)).To(gomega.BeZero())
	}
	// working has rt claim one event and wait in its paid agent call, until stop.
	working := func(rt *runtime.Runtime) (ended <-chan []runtime.Outcome, stop func()) {
		ginkgo.GinkgoHelper()
		w.harness.Gated()
		w.ingest(rt, pr("d1", "owner/repo"))
		ctx, cancel := context.WithCancel(w.ctx)
		done := make(chan []runtime.Outcome, 1)
		go func() {
			defer close(done)
			outcomes, _ := rt.Drain(ctx)
			done <- outcomes
		}()
		gomega.Eventually(w.harness.Calls).WithTimeout(within).Should(gomega.Equal(1), "it is in its paid agent call")
		return done, func() {
			cancel()
			gomega.Eventually(done).WithTimeout(within).Should(gomega.BeClosed())
		}
	}
	// recovered is how many runs rt has requeued, however often it was asked.
	recovered := func(rts ...*runtime.Runtime) func() int {
		total := 0
		return func() int {
			for _, rt := range rts {
				// A store that is away recovers nothing.
				n, _ := rt.Recover(w.ctx)
				total += n
			}
			return total
		}
	}

	ginkgo.It("a run a crashed process left is requeued while a standby and the restarted process both live", func() {
		a, first := process()
		b, standby := process()
		holds(first)
		stands(standby)
		_, stop := working(a)
		first.Crash()
		stop()

		restarted, _ := process()
		gomega.Eventually(recovered(b, restarted)).WithTimeout(4*handover).WithPolling(handover/20).
			Should(gomega.Equal(1), "its key would never be claimable again")
	})

	ginkgo.It("a standby leaves alone a run its holder is still working after an outage of the store", func() {
		a, holder := process()
		b, standby := process()
		holds(holder)
		stands(standby)
		ended, _ := working(a)

		restore := w.outage()
		time.Sleep(handover * 3 / 2)
		restore()

		gomega.Consistently(recovered(b)).WithTimeout(3*handover).WithPolling(handover/20).
			Should(gomega.BeZero(), "the holder is alive, in the agent call for this run")
		w.harness.Release()
		var outcomes []runtime.Outcome
		gomega.Eventually(ended).WithTimeout(within).Should(gomega.Receive(&outcomes))
		ran(only(outcomes))
		gomega.Expect(w.harness.Calls()).To(gomega.Equal(1), "the agent is paid once")
	})

	ginkgo.It("a process started just after an outage leaves alone a run another is still working", func() {
		a, holder := process()
		holds(holder)
		ended, _ := working(a)
		w.outage()()

		b, _ := process()
		gomega.Consistently(recovered(b)).WithTimeout(3*handover).WithPolling(handover/20).
			Should(gomega.BeZero(), "the holder is alive, in the agent call for this run")
		w.harness.Release()
		var outcomes []runtime.Outcome
		gomega.Eventually(ended).WithTimeout(within).Should(gomega.Receive(&outcomes))
		ran(only(outcomes))
	})

	ginkgo.It("a standby applies no effect while its holder is still applying one after an outage", func() {
		slow := &slowForge{FakeForge: w.forge, entered: make(chan string, 8), leave: make(chan struct{})}
		process := func() (*runtime.Runtime, Process) {
			p := w.processes(handover)
			set := w.providers()
			providers.Provide[effect.Forge](set, slow)
			rt := w.runtimeWith(set, updates, runtime.InMode(effect.Live), runtime.WithLease(p.Lease))
			rt.OutlastStore()
			return rt, p
		}
		a, holder := process()
		b, standby := process()
		holds(holder)
		stands(standby)
		w.ingest(a, pr("d1", "owner/repo"))
		ran(only(w.drain(a)))
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = a.Deliver(w.ctx)
		}()
		ginkgo.DeferCleanup(func() {
			close(slow.leave)
			gomega.Eventually(done).WithTimeout(within).Should(gomega.BeClosed())
		})
		gomega.Eventually(slow.entered).WithTimeout(within).Should(gomega.Receive(), "the holder is inside the forge")

		restore := w.outage()
		time.Sleep(handover * 3 / 2)
		restore()

		over, cancel := context.WithTimeout(w.ctx, 3*handover)
		defer cancel()
		go func() {
			for over.Err() == nil {
				_, _ = b.Deliver(over)
				time.Sleep(handover / 20)
			}
		}()
		gomega.Consistently(slow.entered).WithTimeout(3*handover).ShouldNot(gomega.Receive(), "two processes apply at once")
	})
}

// slowForge stays inside each write until leave is closed, whatever its context says, as a
// request a forge already has does. It says which key entered.
type slowForge struct {
	*FakeForge
	entered chan string
	leave   chan struct{}
}

func (f *slowForge) Attest(ctx context.Context, key string, status effect.Attest) error {
	f.entered <- key
	<-f.leave
	return f.FakeForge.Attest(ctx, key, status)
}

func (f *slowForge) Push(ctx context.Context, key string, commit effect.Commit) error {
	f.entered <- key
	<-f.leave
	return f.FakeForge.Push(ctx, key, commit)
}
