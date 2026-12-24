package runtime

import (
	"context"
	"errors"
	"time"

	"github.com/ivy/almanac/store"
)

const (
	// firstWait and longestWait bound the pause between attempts to reach a lost store.
	firstWait   = 100 * time.Millisecond
	longestWait = 5 * time.Second
	// attemptTimeout is how long one read or write of the store may take before it counts as
	// lost: a connection cut without a word would otherwise hold a run for many minutes.
	attemptTimeout = 30 * time.Second
	// defaultPatience is how long a run waits for a lost store, unless OutlastStore is called.
	defaultPatience = time.Minute
)

// OutlastStore has a run wait for a lost store as long as it must, and not for a minute, which
// suits a daemon: nobody is waiting for it to give up.
func (r *Runtime) OutlastStore() { r.outlast.Store(true) }

// WaitingForStore reports whether a run or a delivery is held up by a lost store.
func (r *Runtime) WaitingForStore() bool { return r.waiting.Load() > 0 }

// persist reads or writes the store for work under way, trying again until a store that was
// lost answers. The work holds answers that cost money and effects already applied, so failing
// it would pay or apply twice. An error the store would repeat is returned at once.
//
// An attempt can land and lose its answer, so attempt must be harmless to repeat.
func (r *Runtime) persist(ctx context.Context, attempt func(context.Context) error) error {
	lost := time.Time{}
	for wait := firstWait; ; wait = min(wait*2, longestWait) {
		trying, cancel := context.WithTimeout(ctx, attemptTimeout)
		err := attempt(trying)
		cancel()
		switch {
		case err == nil, ctx.Err() != nil, !unavailable(err):
			return err
		case lost.IsZero():
			lost = time.Now()
			r.waiting.Add(1)
			defer r.waiting.Add(-1)
			r.log.Warn("lost the store with work under way, waiting for it", "error", err)
		case !r.outlast.Load() && time.Since(lost) > defaultPatience:
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func unavailable(err error) bool {
	return errors.Is(err, store.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded)
}
