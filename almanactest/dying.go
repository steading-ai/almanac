package almanactest

import (
	"context"
	"encoding/json"
	"errors"
	"sync"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/store"
)

var errDied = errors.New("the process died here")

// dying is a store whose process dies as one of its writes lands: the write is kept, and
// nothing after it happens. A new runtime on the store underneath models the restart.
type dying struct {
	store.Store
	onRelease, onTrip bool
}

func (d *dying) Release(ctx context.Context, runID string, ending store.Ending, mode effect.Mode) error {
	if err := d.Store.Release(ctx, runID, ending, mode); err != nil || !d.onRelease {
		return err
	}
	return errDied
}

func (d *dying) Claim(ctx context.Context, request store.ClaimRequest) (store.Claim, error) {
	claim, err := d.Store.Claim(ctx, request)
	if err == nil && claim.Tripped != nil && d.onTrip {
		return store.Claim{}, errDied
	}
	return claim, err
}

// forgetful is a store that is lost the first time it is asked each thing, with writes landing
// before their answers are lost, as a connection cut at the worst moment does.
type forgetful struct {
	store.Store
	mu    sync.Mutex
	asked map[string]bool
}

func (f *forgetful) lost(what string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.asked[what] {
		return nil
	}
	if f.asked == nil {
		f.asked = map[string]bool{}
	}
	f.asked[what] = true
	return store.Unavailable(errors.New("the connection was cut"))
}

func (f *forgetful) Recorded(ctx context.Context, runID, name string, occurrence int) (json.RawMessage, bool, error) {
	if err := f.lost("recorded " + name); err != nil {
		return nil, false, err
	}
	return f.Store.Recorded(ctx, runID, name, occurrence)
}

func (f *forgetful) Record(ctx context.Context, runID, name string, occurrence int, value json.RawMessage) error {
	return errors.Join(f.Store.Record(ctx, runID, name, occurrence, value), f.lost("record "+name))
}

func (f *forgetful) Release(ctx context.Context, runID string, ending store.Ending, mode effect.Mode) error {
	return errors.Join(f.Store.Release(ctx, runID, ending, mode), f.lost("release "+runID))
}

func (f *forgetful) Delivered(ctx context.Context, key string) error {
	return errors.Join(f.Store.Delivered(ctx, key), f.lost("delivered "+key))
}
