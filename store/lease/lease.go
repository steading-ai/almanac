// Package lease is the store.Lease of a process, on any store's Roster.
//
// Nothing shows directly that a process is alive. Each one moves a counter in
// the store, and judges another only by what it saw itself: a counter that did
// not move for a whole handover, while the store answered it throughout. An
// outage therefore proves nothing about anybody, and the wait starts again
// after one. No two clocks are compared.
package lease

import (
	"context"
	"crypto/rand"
	"sync"
	"time"

	"github.com/ivy/almanac/store"
)

// Handover is how long a worker's counter must stand still before another
// process concludes that it is gone. A crash costs its successor this long.
const Handover = 15 * time.Second

// Lease is a store.Lease. From when it is first asked for until Close, it keeps
// showing the store that this process lives, however long a run takes.
type Lease struct {
	roster   store.Roster
	handover time.Duration

	// mu is held for each exchange with the roster.
	mu sync.Mutex
	// worker is this process on the roster, and empty until it has joined.
	worker string
	// seen is when each other worker's counter was first seen where it stands,
	// and seenAt when the last roll was answered.
	seen   map[string]sighting
	seenAt time.Time

	tenure tenure

	watch sync.Once
	stop  chan struct{}
	done  chan struct{}
}

type sighting struct {
	beat  int64
	since time.Time
}

var _ store.Lease = (*Lease)(nil)

// New is a process's lease on the scope of roster. Others are concluded gone
// after handover, which every process of the scope must share. Nothing reaches
// the store until the lease is first asked for. Close it when done.
func New(roster store.Roster, handover time.Duration) *Lease {
	return &Lease{roster: roster, handover: handover, stop: make(chan struct{}), done: make(chan struct{})}
}

// These divide the handover so that a live process is always heard from within
// one, even if the store comes back while a question to it hangs, and so that a
// holder stops acting well before it could be concluded gone.
func (l *Lease) every() time.Duration   { return l.handover / 10 }
func (l *Lease) timeout() time.Duration { return l.handover / 5 }
func (l *Lease) longest() time.Duration { return l.handover / 2 }
func (l *Lease) valid() time.Duration   { return l.handover * 2 / 3 }

// Hold implements store.Lease.
func (l *Lease) Hold(ctx context.Context) (store.Term, error) {
	l.start()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed() {
		return store.Term{}, nil
	}
	for {
		held, err := l.ask(ctx)
		if err != nil || !held {
			return store.Term{}, err
		}
		if term := l.tenure.current(); term != (store.Term{}) {
			return term, nil
		}
		// This process was stopped before it read the answer, for so long that another may have
		// taken the lease since. So it asks again.
	}
}

// ask is whether the store says that this process holds the lease, after taking it if it is free.
func (l *Lease) ask(ctx context.Context) (bool, error) {
	ctx, cancel := l.limit(ctx)
	defer cancel()
	asked := time.Now()
	roll, err := l.look(ctx)
	if err != nil || roll.Holder == l.worker {
		return err == nil, err
	}
	if roll.Lists(roll.Holder) {
		return false, nil
	}
	term, err := l.roster.Take(ctx, l.worker, roll.Holder)
	if err != nil || term == 0 {
		return false, err
	}
	l.tenure.confirm(l.worker, term, asked.Add(l.valid()))
	return true, nil
}

// Await waits until it is known whether the process that last held the lease is
// alive, which takes a moment if it is and a handover if it is not. A one-shot
// command uses it, so as not to leave its work to a process that died.
func (l *Lease) Await(ctx context.Context) error {
	l.start()
	var holder string
	var stood int64
	for {
		l.mu.Lock()
		looking, cancel := l.limit(ctx)
		roll, err := l.look(looking)
		cancel()
		mine := roll.Holder == l.worker
		l.mu.Unlock()
		beat, listed := roll.Beats[roll.Holder]
		if err != nil || mine || !listed || (roll.Holder == holder && beat != stood) {
			return err
		}
		holder, stood = roll.Holder, beat
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(l.every()):
		}
	}
}

// Close gives the lease up and takes this process off the roster, so that
// another may act at once. Call it when nothing this process did is still under
// way. If the store cannot be reached, others wait a handover instead.
func (l *Lease) Close() {
	l.mu.Lock()
	if l.closed() {
		l.mu.Unlock()
		return
	}
	close(l.stop)
	l.mu.Unlock()
	l.watch.Do(func() { close(l.done) })
	<-l.done

	l.mu.Lock()
	defer l.mu.Unlock()
	l.tenure.end()
	if l.worker != "" {
		ctx, cancel := l.limit(context.Background())
		defer cancel()
		if roll, err := l.roster.Beat(ctx, l.worker); err == nil {
			_, _ = l.roster.Remove(ctx, l.worker, roll.Beats[l.worker])
		}
	}
	l.roster.Close()
}

func (l *Lease) closed() bool {
	select {
	case <-l.stop:
		return true
	default:
		return false
	}
}

// limit bounds one exchange with the store. It outlives ctx's cancellation,
// because an exchange cut short would cost the connection.
func (l *Lease) limit(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), l.timeout())
}

// start keeps looking until Close.
func (l *Lease) start() {
	l.watch.Do(func() {
		go func() {
			defer close(l.done)
			ticker := time.NewTicker(l.every())
			defer ticker.Stop()
			for {
				select {
				case <-l.stop:
					return
				case <-ticker.C:
				}
				l.mu.Lock()
				ctx, cancel := l.limit(context.Background())
				// A store that is lost is reported by whatever next needs it.
				_, _ = l.look(ctx)
				cancel()
				l.mu.Unlock()
			}
		}()
	})
}

// look shows the store that this process lives, removes every worker it has now
// seen stand still for a handover, and brings the tenure up to date.
func (l *Lease) look(ctx context.Context) (store.Roll, error) {
	asked := time.Now()
	roll, err := l.beat(ctx)
	if err != nil {
		l.seen = nil
		return store.Roll{}, err
	}
	answered := time.Now()
	if answered.Sub(l.seenAt) > l.longest() {
		// This process was not watching all along, perhaps because its host was suspended.
		l.seen = nil
	}
	seen := make(map[string]sighting, len(roll.Beats))
	for worker, beat := range roll.Beats {
		if worker == l.worker {
			continue
		}
		s, ok := l.seen[worker]
		if !ok || s.beat != beat {
			s = sighting{beat: beat, since: answered}
		} else if asked.Sub(s.since) >= l.handover {
			removed, err := l.roster.Remove(ctx, worker, beat)
			if err != nil {
				l.seen = nil
				return store.Roll{}, err
			}
			if removed {
				delete(roll.Beats, worker)
				continue
			}
		}
		seen[worker] = s
	}
	l.seen, l.seenAt = seen, answered

	if roll.Holder == l.worker {
		l.tenure.confirm(l.worker, roll.Term, asked.Add(l.valid()))
	} else {
		l.tenure.end()
	}
	return roll, nil
}

// beat calls the roll as this process's worker. A process that was concluded
// gone, or has not joined, joins as a new worker.
func (l *Lease) beat(ctx context.Context) (store.Roll, error) {
	if l.worker != "" {
		roll, err := l.roster.Beat(ctx, l.worker)
		if err != nil || roll.Lists(l.worker) {
			return roll, err
		}
		l.tenure.end()
		l.worker = ""
	}
	worker := rand.Text()
	if err := l.roster.Join(ctx, worker); err != nil {
		return store.Roll{}, err
	}
	l.worker = worker
	return l.roster.Beat(ctx, worker)
}

// tenure is the term this process holds, which ends by itself unless it is
// confirmed in time. It has a lock of its own, so that an exchange with a store
// that hangs does not keep a term from ending.
type tenure struct {
	mu    sync.Mutex
	term  store.Term
	ends  chan struct{}
	until time.Time
}

// current is the term, unless it is over. It does not wait for lapse, which can run late in a
// process that was stopped.
func (t *tenure) current() store.Term {
	t.mu.Lock()
	defer t.mu.Unlock()
	if passed(t.until) {
		t.endLocked()
	}
	return t.term
}

// passed goes by the wall clock too, because the monotonic one can stand still while the host
// sleeps.
func passed(until time.Time) bool {
	now := time.Now()
	return !now.Before(until) || !now.Round(0).Before(until.Round(0))
}

// confirm has the term id last until a time, starting it if it is a new one or
// had ended.
func (t *tenure) confirm(worker string, id int64, until time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.until = until
	if t.ends != nil && t.term.Worker == worker && t.term.ID == id {
		return
	}
	t.endLocked()
	ends := make(chan struct{})
	t.ends, t.term = ends, store.Term{Worker: worker, ID: id, Ends: ends}
	time.AfterFunc(time.Until(until), func() { t.lapse(ends) })
}

// lapse ends the term that ends marks, once it is due.
func (t *tenure) lapse(ends chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.ends != ends {
		return
	}
	if !passed(t.until) {
		time.AfterFunc(time.Until(t.until), func() { t.lapse(ends) })
		return
	}
	t.endLocked()
}

func (t *tenure) end() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.endLocked()
}

func (t *tenure) endLocked() {
	if t.ends != nil {
		close(t.ends)
	}
	t.ends, t.term = nil, store.Term{}
}
