// Package wrapper is declared a wrapper: its tracker may pass work on to another. Nothing else in
// the package may write, and the tracker may not push or attest.
package wrapper

import (
	"context"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/hostile/reveal" // want `only a boundary package may import hostile/reveal`
)

type wrapper struct {
	inner effect.Tracker
	forge effect.Forge
}

var _ effect.Tracker = wrapper{}

func (w wrapper) File(ctx context.Context, key string, issue effect.Issue) error {
	_ = reveal.Value(issue.Body)
	return w.inner.File(ctx, key, issue)
}

// Ask files the question, as a tracker with one kind of entry does.
func (w wrapper) Ask(ctx context.Context, key string, question effect.Question) error {
	retry := func() error { return w.File(ctx, key, effect.Issue{Title: question.Question}) }
	return retry()
}

func (w wrapper) Resolve(ctx context.Context, key string, closing effect.Closing) error {
	_ = w.forge.Push(ctx, key, effect.Commit{})   // want `only the runtime calls Push`
	_ = w.forge.Attest(ctx, key, effect.Attest{}) // want `only the runtime calls Attest`
	return w.inner.Resolve(ctx, key, closing)
}

// Push is a forge's, which no declaration covers.
func (w wrapper) Push(ctx context.Context, key string, commit effect.Commit) error {
	_ = w.inner.File(ctx, key, effect.Issue{}) // want `only the runtime calls File`
	return w.forge.Push(ctx, key, commit)      // want `only the runtime calls Push`
}

func (w wrapper) gathers(ctx context.Context) error {
	return w.inner.File(ctx, "key", effect.Issue{}) // want `only the runtime calls File`
}

// File is not a tracker's method, whatever it is called.
func File(ctx context.Context, key string, issue effect.Issue) error {
	return wrapper{}.File(ctx, key, issue) // want `only the runtime calls File`
}

type cabinet struct{ tracker effect.Tracker }

// File takes nothing a run decided.
func (c cabinet) File(ctx context.Context, name string) error {
	return c.tracker.File(ctx, name, effect.Issue{}) // want `only the runtime calls File`
}

var file = wrapper{}.File // want `only the runtime calls File`
