// Package pagertest is not the package somebody declared, though its path is that one's and
// _test. Only its test files would be exempt.
package pagertest

import "github.com/ivy/almanac/hostile/reveal" // want `only a boundary package may import hostile/reveal`

var _ = reveal.Value[string]
