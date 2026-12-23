package runtime

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/ivy/almanac/store"
)

// ErrHeldElsewhere is what Drain, Deliver and Settle return when another process holds the
// almanac's lease. That process runs and delivers whatever is queued.
var ErrHeldElsewhere = errors.New("another process is running this almanac, and will run and deliver what is queued")

// WithLease has the runtime run, deliver and recover only while it holds l. Two processes that
// both delivered would apply an effect twice, since a forge is asked whether an effect is there
// before it is applied. Without a lease, the caller must see to it that there is one process.
func WithLease(l store.Lease) Option { return func(r *Runtime) { r.lease = l } }

// term is the term the runtime holds its lease in, and ErrHeldElsewhere if it does not.
func (r *Runtime) term(ctx context.Context) (int64, error) {
	if r.lease == nil {
		return 0, nil
	}
	term, err := r.lease.Hold(ctx)
	if err == nil && term == 0 {
		err = ErrHeldElsewhere
	}
	return term, err
}

// work is the runs this process is working. Claims share claiming, and recovery takes it
// alone, so a run is never recovered between being claimed and being listed.
type work struct {
	claiming sync.RWMutex
	mu       sync.Mutex
	runs     []string
}

func (w *work) began(runID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.runs = append(w.runs, runID)
}

func (w *work) ended(runID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.runs = slices.DeleteFunc(w.runs, func(id string) bool { return id == runID })
}

func (w *work) list() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.runs)
}
