package runtime

import (
	"context"
	"errors"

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
