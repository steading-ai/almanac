package store

import (
	"context"
	"errors"
)

// ErrHeldElsewhere is matched by the error of a claim or a recovery by a worker
// that does not hold the scope's lease.
var ErrHeldElsewhere = errors.New("another process is running this almanac, and will run and deliver what is queued")

// Lease is the right to start runs, deliver effects and recover runs for one
// scope. At most one process has it. Package store/lease implements it on any
// store's Roster.
type Lease interface {
	// Hold confirms with the store that this process holds the lease, taking
	// it if the process that last held it is gone. It returns the zero Term if
	// another process holds it, or may.
	Hold(ctx context.Context) (Term, error)
}

// Term is one unbroken time of holding a lease. Another process may have acted
// between two terms that are not equal. The zero Term is not holding it.
type Term struct {
	// Worker is what the holder is called in the store's Roster.
	Worker string
	// ID counts the times the scope's lease was taken, from 1.
	ID int64
	// Ends is closed when the holder may no longer act: it lost the lease, or
	// has gone too long without confirming it. A nil Ends never is.
	Ends <-chan struct{}
}

// Over reports whether the term has ended.
func (t Term) Over() bool {
	select {
	case <-t.Ends:
		return true
	default:
		return false
	}
}

// During is ctx, ending with the term if that is sooner.
func (t Term) During(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-t.Ends:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// Roster is the processes working one scope, each a worker with a counter it
// moves to show that it lives, and which of them last took the scope's lease.
//
// A worker is gone once it is not listed, and a worker that was removed is
// never listed again. So a run whose worker is gone is nobody's, and a lease
// whose holder is gone is free. Callers use a Roster from one goroutine at a
// time.
type Roster interface {
	// Join lists a new worker.
	Join(ctx context.Context, worker string) error
	// Beat moves worker's counter, if it is listed, and calls the roll.
	Beat(ctx context.Context, worker string) (Roll, error)
	// Remove takes worker off the list if its counter still stands at beat, and
	// reports whether it did.
	Remove(ctx context.Context, worker string, beat int64) (bool, error)
	// Take gives worker the lease if worker is listed, and last still has it and
	// is gone. It returns the new term's ID, and 0 if it did not.
	Take(ctx context.Context, worker, last string) (int64, error)
	// Close ends the roster's connection to the store, and removes nobody.
	Close()
}

// Roll is a Roster at one moment.
type Roll struct {
	// Beats is each listed worker's counter.
	Beats map[string]int64
	// Holder last took the lease, and is empty if nobody has. Term is the ID of
	// the term it took.
	Holder string
	Term   int64
}

// Lists reports whether worker is listed.
func (r Roll) Lists(worker string) bool {
	_, ok := r.Beats[worker]
	return ok
}
