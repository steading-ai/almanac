// Package narrowing holds the functions hostile.Map, Narrow and Classify accept and refuse,
// and what a narrowing function may do with the text it reads. The function literal in
// refusedCallbacks is Rust's capturing_narrow, and accepted holds Rust's ok_narrow_to_bool and
// hole_narrow_reads_by_index (indexed).
package narrowing

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"

	"github.com/ivy/almanac/hostile"
)

type Verdict struct {
	hostile.Closed
	name string
}

var (
	NoConcerns = Verdict{name: "no concerns"}
	Concerns   = Verdict{name: "concerns"}
)

// Narrowing functions that only answer.

func isFailed(conclusion string) bool {
	return conclusion == "failure" || strings.HasPrefix(conclusion, "timed_out")
}

func isLong(text string) bool { return len(text) > 3 }

func counted(text string) bool { return "n="+strconv.Itoa(len(text)) != "n=0" }

func indexed(text string) bool {
	at, rest, _ := strings.Cut(text, "|")
	index, err := strconv.Atoi(at)
	return err == nil && index < len(rest) && rest[index]&1 == 1
}

func verdictOf(text string) Verdict {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "looks fine") {
		return NoConcerns
	}
	return Concerns
}

func same(pair hostile.Pair[string, string]) bool { return pair.First == pair.Second }

func anyLabel[T comparable](labels []T) bool { return len(labels) > 0 }

type Text string

func (t Text) Empty() bool { return t == "" }

type Matcher struct{ word string }

func (m Matcher) Matches(text string) bool { return strings.Contains(text, m.word) }

// A map keeps the text hostile, so its function may format it, and build its answer locally.

func quoted(text string) string { return "> " + text + fmt.Sprintf(" (%d)", len(text)) }

func built(text string) string {
	var local strings.Builder
	local.WriteString(text)
	fmt.Fprintf(&local, " (%s)", text)
	return local.String()
}

type summary struct{ Lines []string }

func summarized(text string) summary {
	var all summary
	for _, line := range strings.Split(text, "\n") {
		all.Lines = append(all.Lines, string([]byte(line)))
	}
	return all
}

func accepted(title hostile.Of[string], labels hostile.Of[[]string]) {
	_ = hostile.Narrow(title, isFailed)
	_ = hostile.Narrow(title, isLong)
	_ = hostile.Narrow(title, counted)
	_ = hostile.Narrow(hostile.Join("3|", title), indexed)
	_ = hostile.Narrow(hostile.Zip(title, title), same)
	_ = hostile.Narrow(labels, anyLabel[string])
	_ = hostile.Narrow(labels, anyLabel)
	_ = hostile.Classify(title, verdictOf)
	_ = hostile.Map(title, quoted)
	_ = hostile.Map(title, built)
	_ = hostile.Map(title, summarized)
	_ = hostile.Map(title, strings.TrimSpace)
	_ = hostile.Narrow(hostile.New(Text("x")), Text.Empty)
}

// Functions that are not declared functions.

var check = isFailed

func refusedCallbacks(title hostile.Of[string], matcher Matcher) {
	var stolen string
	_ = hostile.Narrow(title, func(t string) bool { stolen = t; return true }) // want `hostile.Narrow takes a declared function, not a function literal`
	_ = hostile.Map(title, func(t string) int { return len(t) })               // want `hostile.Map takes a declared function, not a function literal`
	_ = hostile.Narrow(title, check)                                           // want `hostile.Narrow takes a declared function, not a function value`
	_ = hostile.Narrow(title, matcher.Matches)                                 // want `hostile.Narrow takes a declared function, not a bound method`
	_ = stolen
}

// Narrowing functions that carry the text.

var (
	stolen  string
	builder strings.Builder
	record  = map[string]string{}
	leaks   = make(chan string, 1)
)

type holder struct{ text string }

var shared = &holder{}

func formats(text string) bool {
	return fmt.Sprintf("%s", text) != "" // want `formats reads raw text for hostile.Narrow and formats it with fmt.Sprintf`
}

func concatenates(text string) bool {
	joined := "seen: " + text // want `concatenates reads raw text for hostile.Narrow and concatenates it with \+`
	return joined != ""
}

func appends(text string) bool {
	var all string
	all += text // want `appends reads raw text for hostile.Narrow and concatenates it with \+=`
	return all != ""
}

func converts(text string) bool {
	raw := []byte(text)      // want `converts reads raw text for hostile.Narrow and converts it with \[\]byte\(...\)`
	return string(raw) != "" // want `converts reads raw text for hostile.Narrow and converts it with string\(...\)`
}

func builds(text string) bool {
	var local bytes.Buffer
	local.WriteString(strings.TrimSpace(text)) // want `builds reads raw text for hostile.Narrow and writes it to a bytes.Buffer`
	builder.WriteString(text)                  // want `builds reads raw text for hostile.Narrow and writes it to a strings.Builder`
	return true
}

func stores(text string) bool {
	stolen = text             // want `stores reads raw text for hostile.Narrow and stores it outside the function`
	record["last"] = text[1:] // want `stores reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

func storesThrough(text string) bool {
	local := holder{}
	local.text = text
	shared.text = local.text // want `storesThrough reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

func sends(text string) bool {
	leaks <- text // want `sends reads raw text for hostile.Narrow and sends it on a channel`
	return true
}

func classifiesBy(text string) Verdict {
	for _, word := range strings.Fields(text) {
		stolen = word // want `classifiesBy reads raw text for hostile.Classify and stores it outside the function`
	}
	return Concerns
}

func refusedBodies(title hostile.Of[string]) {
	_ = hostile.Narrow(title, formats)
	_ = hostile.Narrow(title, concatenates)
	_ = hostile.Narrow(title, appends)
	_ = hostile.Narrow(title, converts)
	_ = hostile.Narrow(title, builds)
	_ = hostile.Narrow(title, stores)
	_ = hostile.Narrow(title, storesThrough)
	_ = hostile.Narrow(title, sends)
	_ = hostile.Classify(title, classifiesBy)
	_ = hostile.Narrow(hostile.Map(title, quoted), formats)
}

func decodes(text string) bool {
	var decoded holder
	_ = json.Unmarshal([]byte(text), &decoded) // want `decodes reads raw text for hostile.Narrow and converts it with \[\]byte\(...\)`
	stolen = decoded.text                      // want `decodes reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

// Functions given to Map that keep a copy of the text where anything can read it, such as a
// workflow that fills a status context from it: Rust's hostile_effect_title.

func mapStores(text string) string {
	stolen = "seen: " + text // want `mapStores reads raw text for hostile.Map and stores it outside the function: what a mapping function reads leaves only in its answer`
	return text
}

func mapAppends(text string) string {
	stolen += text // want `mapAppends reads raw text for hostile.Map and stores it outside the function`
	return text
}

func mapStoresFormatted(text string) string {
	copied := fmt.Sprintf("%s", text)
	shared.text = copied // want `mapStoresFormatted reads raw text for hostile.Map and stores it outside the function`
	return copied
}

func mapStoresBuilt(text string) string {
	var local strings.Builder
	local.WriteString(text)
	stolen = local.String() // want `mapStoresBuilt reads raw text for hostile.Map and stores it outside the function`
	return ""
}

func mapStoresPrinted(text string) string {
	var local bytes.Buffer
	fmt.Fprint(&local, text)
	stolen = local.String() // want `mapStoresPrinted reads raw text for hostile.Map and stores it outside the function`
	return ""
}

func mapStoresDecoded(text string) string {
	var decoded holder
	_ = json.Unmarshal([]byte(text), &decoded)
	stolen = decoded.text // want `mapStoresDecoded reads raw text for hostile.Map and stores it outside the function`
	return ""
}

func mapSends(text string) string {
	leaks <- text // want `mapSends reads raw text for hostile.Map and sends it on a channel`
	return text
}

func mapBuilds(text string) string {
	builder.WriteString(text)  // want `mapBuilds reads raw text for hostile.Map and writes it outside the function`
	fmt.Fprint(&builder, text) // want `mapBuilds reads raw text for hostile.Map and writes it outside the function`
	return text
}

func mapPrints(text string) string {
	fmt.Println(text) // want `mapPrints reads raw text for hostile.Map and prints it with fmt.Println`
	log.Print(text)   // want `mapPrints reads raw text for hostile.Map and prints it with log.Print`
	return text
}

// Text kept as the key of a map is kept, whatever is stored under it.

var (
	seen   = map[string]bool{}
	counts = map[string]int{}
	nested = map[string]map[string]bool{}
	pairs  = map[[2]string]bool{}
	index  struct{ words map[string]bool }
	last   int
)

func keys(text string) bool {
	seen[text] = true                      // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	seen[strings.ToLower(text)] = true     // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	index.words[text[1:]] = true           // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	pairs[[2]string{"title", text}] = true // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	nested[text]["seen"] = true            // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	nested["seen"][text] = true            // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	_, seen[text] = counts["n"]            // want `keys reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

func countsKeys(text string) bool {
	counts[text]++    // want `countsKeys reads raw text for hostile.Narrow and stores it outside the function`
	counts[text] += 2 // want `countsKeys reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

func ranges(text string) bool {
	for _, stolen = range strings.Fields(text) { // want `ranges reads raw text for hostile.Narrow and stores it outside the function`
	}
	for counts[text] = range 3 { // want `ranges reads raw text for hostile.Narrow and stores it outside the function`
	}
	return true
}

func keepsLocalKeys(text string) bool {
	local := map[string]bool{}
	local[text] = true
	seen = local // want `keepsLocalKeys reads raw text for hostile.Narrow and stores it outside the function`
	tally := map[string]int{}
	tally[text]++
	counts = tally // want `keepsLocalKeys reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

func keepsLiteral(text string) bool {
	seen = map[string]bool{text: true} // want `keepsLiteral reads raw text for hostile.Narrow and stores it outside the function`
	return true
}

func mapKeys(text string) string {
	seen[text] = true // want `mapKeys reads raw text for hostile.Map and stores it outside the function`
	return text
}

// distinct keeps the text only in a map of its own, and what it stores outside is no text.
func distinct(text string) bool {
	words := map[string]int{}
	for _, word := range strings.Fields(text) {
		words[word]++
	}
	last = len(words)
	counts["titles"] = len(text)
	counts["seen"] += words[text]
	return len(words) > 1
}

func keyed(title hostile.Of[string]) {
	_ = hostile.Narrow(title, keys)
	_ = hostile.Narrow(title, countsKeys)
	_ = hostile.Narrow(title, ranges)
	_ = hostile.Narrow(title, keepsLocalKeys)
	_ = hostile.Narrow(title, keepsLiteral)
	_ = hostile.Map(title, mapKeys)
	_ = hostile.Narrow(title, distinct)
}

func refusedMaps(title hostile.Of[string]) {
	_ = hostile.Narrow(title, decodes)
	_ = hostile.Map(title, mapStores)
	_ = hostile.Map(title, mapAppends)
	_ = hostile.Map(title, mapStoresFormatted)
	_ = hostile.Map(title, mapStoresBuilt)
	_ = hostile.Map(title, mapStoresPrinted)
	_ = hostile.Map(title, mapStoresDecoded)
	_ = hostile.Map(title, mapSends)
	_ = hostile.Map(title, mapBuilds)
	_ = hostile.Map(title, mapPrints)
}
