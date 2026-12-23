package writes

import (
	"context"

	"github.com/ivy/almanac/effect"
)

// A test calls a forge to say what it does.
func spec(ctx context.Context, forge effect.Forge) error {
	return forge.Push(ctx, "key", effect.Commit{})
}
