package runtime

import "github.com/ivy/almanac/effect"

// RefusedTracker is the tracker a read-only runtime puts in place of the real one.
var RefusedTracker effect.Tracker = refusedTracker{}
