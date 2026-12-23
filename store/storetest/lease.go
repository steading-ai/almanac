package storetest

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"

	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/store/lease"
)

// handover is long beside what a live process takes to be heard from again,
// even on a busy host.
const handover = 2 * time.Second

// Link is one process's way to its roster, which fails while Down has an error.
type Link struct {
	store.Roster
	Down func() error
	// Answered, if set, runs once the store has answered a Beat, before the process sees it.
	Answered func(ctx context.Context)
}

// Join implements store.Roster.
func (l *Link) Join(ctx context.Context, worker string) error {
	if err := l.Down(); err != nil {
		return err
	}
	return l.Roster.Join(ctx, worker)
}

// Beat implements store.Roster.
func (l *Link) Beat(ctx context.Context, worker string) (store.Roll, error) {
	if err := l.Down(); err != nil {
		return store.Roll{}, err
	}
	roll, err := l.Roster.Beat(ctx, worker)
	if l.Answered != nil {
		l.Answered(ctx)
	}
	return roll, err
}

// Remove implements store.Roster.
func (l *Link) Remove(ctx context.Context, worker string, beat int64) (bool, error) {
	if err := l.Down(); err != nil {
		return false, err
	}
	return l.Roster.Remove(ctx, worker, beat)
}

// Take implements store.Roster.
func (l *Link) Take(ctx context.Context, worker, last string) (int64, error) {
	if err := l.Down(); err != nil {
		return 0, err
	}
	return l.Roster.Take(ctx, worker, last)
}

// Process is one of several processes of an almanac.
type Process struct {
	*lease.Lease
	cut atomic.Bool
	// running is held while the process is stalled.
	running sync.Mutex
}

// NewProcess opens a process on st's scope, closed when the spec ends.
func NewProcess(st store.Store, handover time.Duration) *Process {
	p := &Process{}
	p.Lease = lease.New(&Link{
		Roster: st.Roster(),
		Down: func() error {
			p.running.Lock()
			defer p.running.Unlock()
			if p.cut.Load() {
				return store.Unavailable(errors.New("this process is cut off"))
			}
			return nil
		},
		Answered: func(ctx context.Context) {
			if stop, ok := ctx.Value(stopKey{}).(*Stop); ok {
				stop.once.Do(func() {
					close(stop.Stopped)
					<-stop.Resume
				})
			}
		},
	}, handover)
	ginkgo.DeferCleanup(p.Close)
	return p
}

// Cut has the process and its roster hear nothing of each other, until Mend.
// To the others, a process cut for good has crashed.
func (p *Process) Cut() { p.cut.Store(true) }

// Stall stops the process in the middle of its next question to the roster, as
// a suspended host does, until resume.
func (p *Process) Stall() (resume func()) {
	p.running.Lock()
	return p.running.Unlock
}

// Stop stops a process once, between the store's answer to a question and its reading of it.
type Stop struct {
	// Stopped is closed once the process has stopped. Close Resume to have it go on.
	Stopped, Resume chan struct{}
	once            sync.Once
}

type stopKey struct{}

// StopAnswered is ctx for the one question to stop in.
func StopAnswered(ctx context.Context) (context.Context, *Stop) {
	stop := &Stop{Stopped: make(chan struct{}), Resume: make(chan struct{})}
	return context.WithValue(ctx, stopKey{}, stop), stop
}

// Mend ends a Cut.
func (p *Process) Mend() { p.cut.Store(false) }

// describeLease is what store/lease promises on any store's roster (R-54).
func describeLease(s *spec) {
	process := func(scope string) *Process { return NewProcess(s.open(scope), handover) }
	hold := func(p *Process) store.Term {
		ginkgo.GinkgoHelper()
		term, err := p.Hold(s.ctx)
		gomega.Expect(err).NotTo(gomega.HaveOccurred())
		return term
	}
	// held is the ID of the term p holds, 0 if it holds none or cannot tell.
	held := func(p *Process) func() int64 {
		return func() int64 {
			term, err := p.Hold(s.ctx)
			if err != nil {
				return 0
			}
			return term.ID
		}
	}

	ginkgo.It("is one process's at a time, for each scope, and free at once when it is given up", func() {
		first, second := process("a"), process("a")
		term := hold(first)
		gomega.Expect(term.ID).To(gomega.BeEquivalentTo(1))
		gomega.Expect(hold(first)).To(gomega.Equal(term), "the same term while it is held")
		gomega.Expect(hold(second)).To(gomega.BeZero())
		gomega.Expect(hold(process("b")).ID).To(gomega.BeEquivalentTo(1), "another almanac has a lease of its own")

		first.Close()
		gomega.Expect(term.Over()).To(gomega.BeTrue())
		gomega.Expect(hold(first)).To(gomega.BeZero())
		gomega.Expect(hold(second).ID).To(gomega.BeEquivalentTo(2))
		gomega.Expect(hold(process("a"))).To(gomega.BeZero())
	})

	ginkgo.It("goes to one process when several find it free at once", func() {
		first := process("a")
		hold(first)
		others := make([]*Process, 8)
		for i := range others {
			others[i] = process("a")
			gomega.Expect(hold(others[i])).To(gomega.BeZero())
		}
		first.Close()
		var holders atomic.Int32
		var wg sync.WaitGroup
		for _, p := range others {
			wg.Go(func() {
				if held(p)() != 0 {
					holders.Add(1)
				}
			})
		}
		wg.Wait()
		gomega.Expect(holders.Load()).To(gomega.BeEquivalentTo(1))
	})

	ginkgo.It("passes on a handover after its holder crashed, to a standby and a fresh process alike", func() {
		first, standby := process("a"), process("a")
		hold(first)
		gomega.Expect(hold(standby)).To(gomega.BeZero())
		first.Cut()
		crashed := time.Now()
		fresh := process("a")
		gomega.Eventually(func() int64 { return held(standby)() + held(fresh)() }).WithTimeout(3 * handover).Should(gomega.BeEquivalentTo(2))
		gomega.Expect(time.Since(crashed)).To(gomega.BeNumerically(">=", handover*8/10), "the last beat may be a little older than the crash")
	})

	ginkgo.It("stays its holder's through an outage longer than the handover", func() {
		first, second := process("a"), process("a")
		hold(first)
		gomega.Expect(hold(second)).To(gomega.BeZero())
		first.Cut()
		second.Cut()
		time.Sleep(handover * 3 / 2)
		second.Mend()
		time.Sleep(handover / 4)
		first.Mend()
		gomega.Consistently(held(second)).WithTimeout(2 * handover).Should(gomega.BeZero())
		gomega.Expect(hold(first).ID).To(gomega.BeEquivalentTo(1))
	})

	ginkgo.It("is not taken by a process that could not watch throughout, until it has", func() {
		first, second := process("a"), process("a")
		hold(first)
		gomega.Expect(hold(second)).To(gomega.BeZero())
		first.Cut()
		time.Sleep(handover * 6 / 10)
		second.Cut()
		_, err := second.Hold(s.ctx)
		gomega.Expect(err).To(gomega.MatchError(store.ErrUnavailable))
		second.Mend()
		gomega.Consistently(held(second)).WithTimeout(handover * 8 / 10).Should(gomega.BeZero())
		gomega.Eventually(held(second)).WithTimeout(2 * handover).Should(gomega.BeEquivalentTo(2))
	})

	ginkgo.It("is not taken by a process that was stalled itself, until it has watched for a handover since", func() {
		first, second := process("a"), process("a")
		hold(first)
		gomega.Expect(hold(second)).To(gomega.BeZero())
		resume := second.Stall()
		first.Cut()
		time.Sleep(handover * 5 / 4)
		resume()
		gomega.Consistently(held(second)).WithTimeout(handover * 8 / 10).Should(gomega.BeZero())
		gomega.Eventually(held(second)).WithTimeout(2 * handover).Should(gomega.BeEquivalentTo(2))
	})

	ginkgo.It("ends for a holder that cannot confirm it, before another can take it", func() {
		first, second := process("a"), process("a")
		term := hold(first)
		gomega.Expect(hold(second)).To(gomega.BeZero())
		first.Cut()
		_, err := first.Hold(s.ctx)
		gomega.Expect(err).To(gomega.MatchError(store.ErrUnavailable))
		gomega.Eventually(held(second)).WithTimeout(3 * handover).WithPolling(handover / 100).ShouldNot(gomega.BeZero())
		gomega.Expect(term.Over()).To(gomega.BeTrue())

		first.Mend()
		gomega.Eventually(func() error { _, err := first.Hold(s.ctx); return err }).Should(gomega.Succeed())
		gomega.Expect(hold(first)).To(gomega.BeZero(), "it comes back as a standby")
		gomega.Expect(hold(second).ID).To(gomega.BeEquivalentTo(2))
	})

	// stopped has p ask for the lease and stop before it reads the answer. The channel gets whether
	// the term it was then given was live.
	stopped := func(p *Process) (stop *Stop, live <-chan bool) {
		ginkgo.GinkgoHelper()
		ctx, stop := StopAnswered(s.ctx)
		got := make(chan bool, 1)
		go func() {
			term, err := p.Hold(ctx)
			got <- err == nil && term != (store.Term{}) && !term.Over()
		}()
		gomega.Eventually(stop.Stopped).Should(gomega.BeClosed())
		return stop, got
	}

	ginkgo.It("is not held on an answer its holder read only after another had taken it", func() {
		first, second := process("a"), process("a")
		hold(first)
		gomega.Expect(hold(second)).To(gomega.BeZero())
		stop, live := stopped(first)
		gomega.Eventually(held(second)).WithTimeout(3 * handover).WithPolling(handover / 40).Should(gomega.BeEquivalentTo(2))
		close(stop.Resume)
		gomega.Eventually(live).Should(gomega.Receive(gomega.BeFalse()), "two processes hold a live term at once")
		gomega.Expect(hold(second).ID).To(gomega.BeEquivalentTo(2))
	})

	ginkgo.It("is still held by a process that was stopped for long while nobody else was there", func() {
		only := process("a")
		hold(only)
		stop, live := stopped(only)
		time.Sleep(handover * 5 / 4)
		close(stop.Resume)
		gomega.Eventually(live).Should(gomega.Receive(gomega.BeTrue()), "it asks again")
	})

	ginkgo.It("does not go to a worker that is not listed", func() {
		roster := s.open("a").Roster()
		ginkgo.DeferCleanup(roster.Close)
		gomega.Expect(roster.Join(s.ctx, "one")).To(gomega.Succeed())
		gomega.Expect(roster.Take(s.ctx, "one", "")).To(gomega.BeEquivalentTo(1))
		gomega.Expect(roster.Remove(s.ctx, "one", 0)).To(gomega.BeTrue())
		gomega.Expect(roster.Take(s.ctx, "removed while it asked", "one")).To(gomega.BeZero())
		gomega.Expect(roster.Join(s.ctx, "two")).To(gomega.Succeed())
		gomega.Expect(roster.Take(s.ctx, "two", "one")).To(gomega.BeEquivalentTo(2))
	})

	ginkgo.It("tells one that awaits it as soon as the holder shows it is alive, or is known to be gone", func() {
		first, second := process("a"), process("a")
		gomega.Expect(first.Await(s.ctx)).To(gomega.Succeed(), "nobody ever held it")
		hold(first)
		started := time.Now()
		gomega.Expect(second.Await(s.ctx)).To(gomega.Succeed())
		gomega.Expect(time.Since(started)).To(gomega.BeNumerically("<", handover*8/10))
		gomega.Expect(hold(second)).To(gomega.BeZero())

		first.Cut()
		third := process("a")
		gomega.Expect(third.Await(s.ctx)).To(gomega.Succeed())
		gomega.Eventually(held(second)).Should(gomega.BeEquivalentTo(2), "the holder is gone by the time Await returns")
	})

	ginkgo.It("is needed to claim and to recover, and a worker's runs are its own while it is listed", func() {
		st := s.open("a")
		first, second := process("a"), process("a")
		as := func(worker string) store.ClaimRequest {
			r := request(budgets...)
			r.Worker = worker
			return r
		}
		s.admit(st, "d1", "claimed before workers were recorded", "1")
		s.started(st)
		s.admit(st, "d2", "first's", "1")
		s.admit(st, "d3", "second's", "1")

		one := hold(first).Worker
		gomega.Expect(st.Recover(s.ctx, one)).To(gomega.Equal(1), "a run that names no worker is nobody's")
		gomega.Expect(s.claim(st, as(one)).Run.Key).To(gomega.Equal("first's"))
		first.Close()
		two := hold(second).Worker
		_, err := st.Claim(s.ctx, as(one))
		gomega.Expect(err).To(gomega.MatchError(store.ErrHeldElsewhere))
		_, err = st.Recover(s.ctx, one)
		gomega.Expect(err).To(gomega.MatchError(store.ErrHeldElsewhere))

		mine := s.claim(st, as(two)).Run
		gomega.Expect(mine.Key).To(gomega.Equal("second's"))
		gomega.Expect(st.Recover(s.ctx, two, mine.ID)).To(gomega.Equal(1), "first is gone, and second is working its own")
		gomega.Expect(st.Recover(s.ctx, two)).To(gomega.Equal(1), "second says it is not working its own")

		roster := st.Roster()
		ginkgo.DeferCleanup(roster.Close)
		gomega.Expect(roster.Join(s.ctx, "a bystander")).To(gomega.Succeed())
		_, err = st.Claim(s.ctx, as("a bystander"))
		gomega.Expect(err).To(gomega.MatchError(store.ErrHeldElsewhere), "being listed is not holding it")
	})

	ginkgo.It("does not let its holder recover a run of any other worker that is listed", func() {
		st := s.open("a")
		roster := st.Roster()
		ginkgo.DeferCleanup(roster.Close)
		gomega.Expect(roster.Join(s.ctx, "one")).To(gomega.Succeed())
		gomega.Expect(roster.Join(s.ctx, "two")).To(gomega.Succeed())
		gomega.Expect(roster.Take(s.ctx, "one", "")).To(gomega.BeEquivalentTo(1))
		s.admit(st, "d1", "k", "1")
		r := request(budgets...)
		r.Worker = "one"
		gomega.Expect(s.claim(st, r).Run).NotTo(gomega.BeNil())
		gomega.Expect(roster.Take(s.ctx, "two", "one")).To(gomega.BeZero(), "one is listed")

		// No Lease lists a worker again. Doing it here has a listed worker with a run and no lease.
		gomega.Expect(roster.Remove(s.ctx, "one", 0)).To(gomega.BeTrue())
		gomega.Expect(roster.Take(s.ctx, "two", "one")).To(gomega.BeEquivalentTo(2))
		gomega.Expect(roster.Join(s.ctx, "one")).To(gomega.Succeed())
		gomega.Expect(st.Recover(s.ctx, "two")).To(gomega.BeZero())
		gomega.Expect(roster.Remove(s.ctx, "one", 0)).To(gomega.BeTrue())
		gomega.Expect(st.Recover(s.ctx, "two")).To(gomega.Equal(1))
	})
}
