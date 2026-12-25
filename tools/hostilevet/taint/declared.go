package taint

import (
	"fmt"
	"slices"
	"strings"
)

const modulePath = "github.com/ivy/almanac"

// declared are packages another module names on the command line, for what this module lists in
// code. They are flags and not a file, because go vet caches a pass by its flags, and would keep
// one after a file changed.
type declared []string

var (
	declaredBoundaries declared
	declaredWrappers   declared
)

func init() {
	Analyzer.Flags.Var(&declaredBoundaries, "boundaries",
		"comma-separated import paths of your packages that may import hostile/reveal")
	Analyzer.Flags.Var(&declaredWrappers, "wrappers",
		"comma-separated import paths of your packages with an effect.Tracker that passes work on to another")
}

func (d *declared) String() string { return strings.Join(*d, ",") }

// Set replaces the packages. Almanac's own are refused: what they may do is listed here, where
// adding one is a reviewed change.
func (d *declared) Set(value string) error {
	*d = nil
	if value == "" {
		return nil
	}
	for path := range strings.SplitSeq(value, ",") {
		if path == "" {
			return fmt.Errorf("an empty import path: separate paths with one comma and no spaces")
		}
		if path == modulePath || strings.HasPrefix(path, modulePath+"/") {
			return fmt.Errorf("%s is one of almanac's own packages: only the lists in tools/hostilevet/taint cover those", path)
		}
		*d = append(*d, path)
	}
	return nil
}

// has reports whether path was declared, exactly. A test package needs no declaration of its own:
// what these cover is already allowed in test files.
func (d declared) has(path string) bool {
	return slices.Contains(d, path)
}
