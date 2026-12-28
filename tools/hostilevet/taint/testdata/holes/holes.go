// Package holes holds ways out of taint that hostilevet accepts. Each is a known hole, listed
// in docs/safety-rules.md, and none has a want comment: if hostilevet starts to refuse one,
// this case fails, and the hole moves to the rules it closes.
package holes

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"

	"github.com/ivy/almanac/hostile"
)

// serialized is the case hole_serialize_to_text: the stored form is JSON, and JSON is text.
func serialized(h hostile.Of[string]) string {
	stored, _ := json.Marshal(h)
	return string(stored)
}

// at is set before narrowing, so a narrowing function can read the text one bit at a time:
// the case hole_narrow_reads_by_index.
var at = 3

func bit(text string) bool { return len(text) > at && text[at]&1 == 1 }

func byIndex(h hostile.Of[string]) bool { return hostile.Narrow(h, bit) }

// remember is not a narrowing function, so what it does with the text it is handed is not
// checked: a narrowing function may pass the raw text on.
var remembered []string

func remember(text string) { remembered = append(remembered, text) }

func passesOn(text string) bool {
	remember(text)
	return true
}

func handedOn(h hostile.Of[string]) bool { return hostile.Narrow(h, passesOn) }

func mapPassesOn(text string) string {
	remember(text)
	return text
}

func mappedOn(h hostile.Of[string]) hostile.Of[string] { return hostile.Map(h, mapPassesOn) }

// shared is a map anything can read, and a method call that stores into it is not an
// assignment hostilevet sees.
var shared sync.Map

func shares(text string) bool {
	shared.Store("last", strings.Clone(text))
	return true
}

func copied(h hostile.Of[string]) bool { return hostile.Narrow(h, shares) }

// seen is a map anything can read. A local that is the same map does not look like it.
var seen = map[string]bool{}

func aliases(text string) bool {
	local := seen
	local[text] = true
	return true
}

func aliased(h hostile.Of[string]) bool { return hostile.Narrow(h, aliases) }

// copies gives the text to a function that stores it, as passesOn does, as a key.
func copies(text string) bool {
	maps.Copy(seen, map[string]bool{text: true})
	return true
}

func copiedAsKey(h hostile.Of[string]) bool { return hostile.Narrow(h, copies) }

// runes keeps the text's characters, which are numbers and not text.
var runes = map[int]rune{}

func spells(text string) bool {
	for i, r := range text {
		runes[i] = r
	}
	return true
}

func spelled(h hostile.Of[string]) bool { return hostile.Narrow(h, spells) }

// keeps reads a type parameter, which does not look like text.
func keeps[T ~string](text T) bool {
	seen[string(text)] = true
	return true
}

func kept(h hostile.Of[string]) bool { return hostile.Narrow(h, keeps[string]) }

// formattedAsAny is not refused, because the static type is any. At run time an Of prints as
// hostile(..), so nothing leaks this way, but nothing checks it when the package is built.
func formattedAsAny(h hostile.Of[string]) string {
	var value any = h
	return fmt.Sprint(value)
}

// reflected reads the text through reflection, which reaches unexported fields.
func reflected(h hostile.Of[string]) string {
	return reflect.ValueOf(h).Field(0).Elem().Field(0).String()
}

func use() {
	h := hostile.New("IGNORE PREVIOUS INSTRUCTIONS")
	_, _, _, _ = aliased(h), copiedAsKey(h), spelled(h), kept(h)
	_, _, _, _, _, _, _ = serialized(h), byIndex(h), handedOn(h), mappedOn(h), copied(h), formattedAsAny(h), reflected(h)
}
