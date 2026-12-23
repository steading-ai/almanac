package memory

import (
	"context"
	"maps"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/store"
)

// roster is the Store's workers and lease. Every handle on one is the same.
type roster struct{ s *Store }

// Roster implements store.Store.
func (s *Store) Roster() store.Roster { return roster{s} }

// holding refuses a worker that does not hold the lease. No worker means the
// caller knows it is the only process. The caller holds s.mu.
func (s *Store) holding(worker string) error {
	if _, listed := s.workers[worker]; worker != "" && (s.holder != worker || !listed) {
		return diag.Store(store.ErrHeldElsewhere)
	}
	return nil
}

// Join implements store.Roster.
func (r roster) Join(_ context.Context, worker string) error {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.workers[worker] = 0
	return nil
}

// Beat implements store.Roster.
func (r roster) Beat(_ context.Context, worker string) (store.Roll, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if _, listed := r.s.workers[worker]; listed {
		r.s.workers[worker]++
	}
	return store.Roll{Beats: maps.Clone(r.s.workers), Holder: r.s.holder, Term: r.s.term}, nil
}

// Remove implements store.Roster.
func (r roster) Remove(_ context.Context, worker string, beat int64) (bool, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if stands, listed := r.s.workers[worker]; !listed || stands != beat {
		return false, nil
	}
	delete(r.s.workers, worker)
	return true, nil
}

// Take implements store.Roster.
func (r roster) Take(_ context.Context, worker, last string) (int64, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	_, listed := r.s.workers[worker]
	if _, lives := r.s.workers[last]; !listed || lives || r.s.holder != last {
		return 0, nil
	}
	r.s.holder = worker
	r.s.term++
	return r.s.term, nil
}

// Close implements store.Roster.
func (roster) Close() {}
