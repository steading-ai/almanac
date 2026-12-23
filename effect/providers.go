package effect

import (
	"context"

	"github.com/ivy/almanac/hostile"
)

// Forge is where statuses and checked patches go. Key is stable across retries, so a repeat
// must change nothing.
type Forge interface {
	// Attest publishes a status check.
	Attest(ctx context.Context, key string, status Attest) error
	// Push commits a patch to commit.Branch, which must be the head of pull request
	// commit.Pull in commit.Repo and still at commit.Base. Anything else is an error and
	// changes nothing.
	Push(ctx context.Context, key string, commit Commit) error
}

// Tracker is where work and questions go. Key is stable across retries, so a repeat must change
// nothing.
type Tracker interface {
	File(ctx context.Context, key string, issue Issue) error
	Ask(ctx context.Context, key string, question Question) error
	// Resolve closes work with its evidence attached. An entry already closed is not an error.
	Resolve(ctx context.Context, key string, closing Closing) error
}

// Closing is tracker work to close. Name says which entry, or else Keys says which entries.
type Closing struct {
	Target hostile.Slug
	// Name is the tracker's own name for the entry, such as an issue's number, or zero.
	Name hostile.Slug
	// Keys are the keys File was applied under, which a tracker already stores so that a retry
	// changes nothing. With no Name and no Keys, nothing was filed and there is nothing to close.
	Keys []string
	// Evidence is why the work is done, which code checked.
	Evidence string
}

// Sweep recovers deliveries the webhook source failed to send, where it can.
type Sweep interface {
	// Sweep asks for failed deliveries to be sent again, and returns how many.
	Sweep(ctx context.Context) (int, error)
}
