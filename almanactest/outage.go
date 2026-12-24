package almanactest

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/store/storetest"
)

// Breaker is an outage of a store that cannot have one, such as store/memory: every handle
// from Store refuses what runs and deliveries ask of it while the breaker is open.
type Breaker struct{ open atomic.Bool }

// Outage opens the breaker until restore.
func (b *Breaker) Outage() (restore func()) {
	b.open.Store(true)
	return func() { b.open.Store(false) }
}

// Store is s behind the breaker.
func (b *Breaker) Store(s store.Store) store.Store { return breakable{s, b} }

func (b *Breaker) err() error {
	if b.open.Load() {
		return store.Unavailable(errors.New("the store is away"))
	}
	return nil
}

type breakable struct {
	store.Store
	breaker *Breaker
}

func (s breakable) Claim(ctx context.Context, request store.ClaimRequest) (store.Claim, error) {
	if err := s.breaker.err(); err != nil {
		return store.Claim{}, err
	}
	return s.Store.Claim(ctx, request)
}

func (s breakable) Release(ctx context.Context, runID string, ending store.Ending, mode effect.Mode) error {
	if err := s.breaker.err(); err != nil {
		return err
	}
	return s.Store.Release(ctx, runID, ending, mode)
}

func (s breakable) Recorded(ctx context.Context, runID, name string, occurrence int) (json.RawMessage, bool, error) {
	if err := s.breaker.err(); err != nil {
		return nil, false, err
	}
	return s.Store.Recorded(ctx, runID, name, occurrence)
}

func (s breakable) Record(ctx context.Context, runID, name string, occurrence int, value json.RawMessage) error {
	if err := s.breaker.err(); err != nil {
		return err
	}
	return s.Store.Record(ctx, runID, name, occurrence, value)
}

func (s breakable) Undelivered(ctx context.Context) ([]store.Entry, error) {
	if err := s.breaker.err(); err != nil {
		return nil, err
	}
	return s.Store.Undelivered(ctx)
}

func (s breakable) Delivered(ctx context.Context, key string) error {
	if err := s.breaker.err(); err != nil {
		return err
	}
	return s.Store.Delivered(ctx, key)
}

func (s breakable) DeliveryFailed(ctx context.Context, key, reason string, retryAt time.Time) error {
	if err := s.breaker.err(); err != nil {
		return err
	}
	return s.Store.DeliveryFailed(ctx, key, reason, retryAt)
}

func (s breakable) Recover(ctx context.Context, worker string, working ...string) (int, error) {
	if err := s.breaker.err(); err != nil {
		return 0, err
	}
	return s.Store.Recover(ctx, worker, working...)
}

func (s breakable) Roster() store.Roster {
	return &storetest.Link{Roster: s.Store.Roster(), Down: s.breaker.err}
}
