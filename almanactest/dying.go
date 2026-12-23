package almanactest

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/workflow"
)

var errDied = errors.New("the process died here")

// dying is a store whose process dies as one of its writes lands: the write is kept, and
// nothing after it happens. A new runtime on the store underneath models the restart.
type dying struct {
	store.Store
	onRelease, onTrip bool
}

func (d *dying) Release(ctx context.Context, runID string, links []workflow.Subject, effects []json.RawMessage, mode effect.Mode) error {
	if err := d.Store.Release(ctx, runID, links, effects, mode); err != nil || !d.onRelease {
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
