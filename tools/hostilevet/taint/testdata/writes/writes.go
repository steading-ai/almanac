// Package writes holds the ways a part of a workflow could write to the outside for itself,
// past the runtime, which delivers only what a run decided: for a push, only a patch
// effect.Plan accepted. Without it, checked_cannot_be_deserialized would protect nothing.
package writes

import (
	"context"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/workflow"
)

func observes(ctx context.Context, from workflow.Lookup) error {
	forge, err := workflow.Get[effect.Forge](from)
	if err != nil {
		return err
	}
	return forge.Attest(ctx, "key", effect.Attest{}) // want `only the runtime calls Attest`
}

func pushes(ctx context.Context, client *github.Client) error {
	return github.NewForge(client, github.CommitAuthor{}).Push(ctx, "key", effect.Commit{}) // want `only the runtime calls Push, so that what is written is what a run decided`
}

func asks(ctx context.Context, tracker effect.Tracker) {
	_ = tracker.File(ctx, "key", effect.Issue{})      // want `only the runtime calls File`
	_ = tracker.Ask(ctx, "key", effect.Question{})    // want `only the runtime calls Ask`
	_ = tracker.Resolve(ctx, "key", effect.Closing{}) // want `only the runtime calls Resolve`
}

// pusher is a Forge under another name.
type pusher interface {
	Push(ctx context.Context, key string, commit effect.Commit) error
}

func renamed(ctx context.Context, forge pusher) error {
	return forge.Push(ctx, "key", effect.Commit{}) // want `only the runtime calls Push`
}

func values(forge effect.Forge) {
	_ = forge.Push        // want `only the runtime calls Push`
	_ = effect.Forge.Push // want `only the runtime calls Push`
}

// A type parameter may stand for what a writer takes, so its method may be a Forge's or a
// Tracker's.

func pushesAny[T any, W interface {
	Push(ctx context.Context, key string, commit T) error
}](ctx context.Context, w W, commit T) error {
	return w.Push(ctx, "key", commit) // want `only the runtime calls Push`
}

func filesAny[T any, W interface {
	File(ctx context.Context, key string, issue T) error
}](ctx context.Context, w W, issue T) error {
	file := w.File // want `only the runtime calls File`
	return file(ctx, "key", issue)
}

// asker is a Tracker's Ask, for any question.
type asker[T any] interface {
	Ask(ctx context.Context, key string, question T) error
}

func asksAny[T any](ctx context.Context, tracker asker[T], question T) error {
	return tracker.Ask(ctx, "key", question) // want `only the runtime calls Ask`
}

func attestsAny[C context.Context, K ~string, T any, W interface {
	Attest(ctx C, key K, status T) error
}](ctx C, w W, key K, status T) error {
	return w.Attest(ctx, key, status) // want `only the runtime calls Attest`
}

func resolvesFor[W effect.Tracker](ctx context.Context, w W) error {
	return w.Resolve(ctx, "key", effect.Closing{}) // want `only the runtime calls Resolve`
}

func throughParameters(ctx context.Context, forge effect.Forge, tracker effect.Tracker) {
	_ = pushesAny(ctx, forge, effect.Commit{})
	_ = filesAny(ctx, tracker, effect.Issue{})
	_ = asksAny(ctx, tracker, effect.Question{})
	_ = resolvesFor(ctx, tracker)
}

// queue holds anything, and its Push cannot be a Forge's.
type queue[T any] struct{ items []T }

func (q *queue[T]) Push(item T) { q.items = append(q.items, item) }

func fills[T any](q *queue[T], item T) { q.Push(item) }

// stack has a Push of its own, which writes nothing to the outside.
type stack struct{ items []string }

func (s *stack) Push(item string) { s.items = append(s.items, item) }

func accepted() {
	var s stack
	s.Push("one")
	fills(&queue[string]{}, "one")
}
