// Package pager is declared a boundary, so it may reveal hostile text. The other rules still hold.
package pager

import (
	"context"
	"fmt"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/hostile/reveal"
)

const key = "$untrusted" // want `only package hostile reads the \$untrusted tag`

func sends(text hostile.Of[string]) string { return reveal.Value(text) }

func formats(text hostile.Of[string]) string {
	return fmt.Sprint(text) // want `fmt.Sprint formats a hostile value`
}

func files(ctx context.Context, tracker effect.Tracker) error {
	return tracker.File(ctx, "key", effect.Issue{}) // want `only the runtime calls File`
}
