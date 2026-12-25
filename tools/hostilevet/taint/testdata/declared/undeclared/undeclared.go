// Package undeclared wraps a tracker, and nobody declared it.
package undeclared

import (
	"context"

	"github.com/ivy/almanac/effect"
)

type wrapper struct{ effect.Tracker }

func (w wrapper) File(ctx context.Context, key string, issue effect.Issue) error {
	return w.Tracker.File(ctx, key, issue) // want `only the runtime calls File`
}
