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

// stack has a Push of its own, which writes nothing to the outside.
type stack struct{ items []string }

func (s *stack) Push(item string) { s.items = append(s.items, item) }

func accepted() {
	var s stack
	s.Push("one")
}
