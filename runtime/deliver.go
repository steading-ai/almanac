package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/store"
)

// Delivery is what one attempt to apply an effect did.
type Delivery struct {
	// Key is the effect's idempotency key, which providers receive.
	Key string
	// Err is why this attempt failed, and nil when the effect was applied.
	Err error
}

// Deliver applies recorded effects, oldest first, and only in live mode: a dry run applies
// nothing, whatever its store holds. Only the holder of the lease applies an effect. A failure
// leaves an effect to be retried by a later call, after a pause that grows, until it has failed
// MaxDeliveryAttempts times, or MaxRefusedAttempts if its provider refuses it. Providers
// receive a stable key, so a crash between applying an effect and marking it delivered changes
// nothing when it is applied again.
func (r *Runtime) Deliver(ctx context.Context) ([]Delivery, error) {
	if r.mode != effect.Live {
		return nil, nil
	}
	term, err := r.term(ctx)
	if err != nil {
		return nil, err
	}
	entries, err := r.store.Undelivered(ctx)
	if err != nil {
		return nil, err
	}
	report := make([]Delivery, 0, len(entries))
	for _, entry := range entries {
		if entry.RetryAt.After(r.clock.Now()) {
			continue
		}
		now, err := r.term(ctx)
		if err != nil {
			return report, err
		}
		if now != term {
			// Another process may have delivered from this list in between, so read it again.
			rest, err := r.Deliver(ctx)
			return append(report, rest...), err
		}
		applying, done := term.During(ctx)
		applied := r.apply(applying, entry)
		done()
		if applied != nil && term.Over() {
			// The term's end cut it short, to be out of the way before another process applies it.
			// That is no failure of the effect.
			rest, err := r.Deliver(ctx)
			return append(report, rest...), err
		}
		if errors.Is(applied, store.ErrUnavailable) {
			return report, applied
		}
		err = r.persist(ctx, func(ctx context.Context) error {
			if applied == nil {
				return r.store.Delivered(ctx, entry.Key)
			}
			return r.store.DeliveryFailed(ctx, entry.Key, applied.Error(), retryAt(r.clock.Now(), entry.Attempts+1, applied))
		})
		if err != nil {
			return report, err
		}
		report = append(report, Delivery{Key: entry.Key, Err: applied})
	}
	return report, nil
}

// apply hands one stored effect to its provider. An effect that cannot be read fails only its
// own delivery.
func (r *Runtime) apply(ctx context.Context, entry store.Entry) error {
	key := entry.Key
	var planned effect.Planned
	if err := json.Unmarshal(entry.Effect, &planned); err != nil {
		return fmt.Errorf("%s: %w, so it is not applied: %w", key, errUnreadable, err)
	}
	switch {
	case planned.Await != nil:
		return nil
	case planned.Attest != nil:
		forge, err := provided[effect.Forge](r.providers, "Forge")
		if err != nil {
			return err
		}
		return forge.Attest(ctx, key, *planned.Attest)
	case planned.Push != nil:
		forge, err := provided[effect.Forge](r.providers, "Forge")
		if err != nil {
			return err
		}
		return forge.Push(ctx, key, *planned.Push)
	case planned.File != nil:
		tracker, err := provided[effect.Tracker](r.providers, "Tracker")
		if err != nil {
			return err
		}
		return tracker.File(ctx, key, *planned.File)
	case planned.Ask != nil:
		tracker, err := provided[effect.Tracker](r.providers, "Tracker")
		if err != nil {
			return err
		}
		return tracker.Ask(ctx, key, *planned.Ask)
	case planned.Resolve != nil:
		tracker, err := provided[effect.Tracker](r.providers, "Tracker")
		if err != nil {
			return err
		}
		closing, err := r.closing(ctx, entry, *planned.Resolve)
		if err != nil {
			return err
		}
		return tracker.Resolve(ctx, key, closing)
	}
	return fmt.Errorf("%s: %w: it holds no effect", key, errUnreadable)
}

// closing is what entry's Resolve closes, as a tracker receives it. Filed work is looked up as
// the workflow behind entry filed it, so a workflow reaches only its own.
func (r *Runtime) closing(ctx context.Context, entry store.Entry, resolve effect.Resolution) (effect.Closing, error) {
	closing := effect.Closing{Target: resolve.Target, Evidence: resolve.Evidence}
	key, filed := resolve.Item.FiledUnder()
	if !filed {
		closing.Name, _ = resolve.Item.Name()
		return closing, nil
	}
	var found bool
	err := r.persist(ctx, func(ctx context.Context) error {
		run, ok, err := r.store.Run(ctx, entry.RunID)
		if found = ok; err != nil || !ok {
			return err
		}
		closing.Keys, err = r.store.Filed(ctx, run.Workflow, key)
		return err
	})
	if err != nil {
		return effect.Closing{}, fmt.Errorf("%s: %w", entry.Key, err)
	}
	if !found {
		return effect.Closing{}, fmt.Errorf("%s: a Resolve of filed work names no run, so there is no workflow to close it for: this is a bug in almanac", entry.Key)
	}
	return closing, nil
}

func provided[T any](set *providers.Set, name string) (T, error) {
	found, ok := providers.Lookup[T](set)
	if !ok {
		return found, fmt.Errorf("no %s is provided, so this effect cannot be applied: provide one where the almanac sets up its providers; start-up checks this in live mode", name)
	}
	return found, nil
}
