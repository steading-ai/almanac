package store_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/store"
)

var _ = Describe("Storable", func() {
	DescribeTable("replaces U+0000 in strings and keys, and nothing else",
		func(given, stored string) {
			Expect(store.Storable(json.RawMessage(given))).To(BeEquivalentTo(stored))
		},
		Entry("in a string", `"a\u0000b"`, `"a�b"`),
		Entry("in a key", `{"\u0000": 1}`, `{"�": 1}`),
		Entry("nested", `[{"t": ["\u0000\u0000"]}]`, `[{"t": ["��"]}]`),
		Entry("an escaped backslash before u0000", `"\\u0000"`, `"\\u0000"`),
		Entry("an escaped quote before it", `"\"\u0000"`, `"\"�"`),
		Entry("other escapes", `"\u0001\n�"`, `"\u0001\n�"`),
		Entry("no strings", `[1, true, null]`, `[1, true, null]`),
	)

	DescribeTable("replaces what is half of a character",
		func(given, stored string) {
			Expect(store.Storable(json.RawMessage(given))).To(BeEquivalentTo(stored))
		},
		Entry("a high surrogate at the end", `"a\ud800"`, `"a\ufffd"`),
		Entry("a high surrogate before text", `"\uDBFFa"`, `"\ufffda"`),
		Entry("a high surrogate before another escape", `"\ud800\n"`, `"\ufffd\n"`),
		Entry("a high surrogate before an escape that is not a surrogate", `"\ud800\u0041"`, `"\ufffd\u0041"`),
		Entry("a high surrogate before U+0000", `"\ud800\u0000"`, `"\ufffd\ufffd"`),
		Entry("a high surrogate before a pair", `"\ud800\ud83d\ude00"`, `"\ufffd\ud83d\ude00"`),
		Entry("a low surrogate alone", `"\udc00"`, `"\ufffd"`),
		Entry("a pair the wrong way round", `"\ude00\ud83d"`, `"\ufffd\ufffd"`),
		Entry("in a key", `{"\udfff": 1}`, `{"\ufffd": 1}`),
		Entry("a byte that is not UTF-8", "\"a\xffb\"", "\"a\ufffdb\""),
		Entry("a character cut short", "\"\xf0\x9f\x98\"", "\"\ufffd\ufffd\ufffd\""),
		Entry("a pair is kept", `"\uD83D\uDE00"`, `"\uD83D\uDE00"`),
		Entry("an escaped backslash before ud800", `"\\ud800"`, `"\\ud800"`),
	)

	DescribeTable("refuses a number PostgreSQL's numeric cannot hold",
		func(given string, holds bool) {
			_, err := store.Storable(json.RawMessage(given))
			if holds {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(MatchError(ContainSubstring("number")))
			}
		},
		Entry("too large", `{"x": 1e999999}`, false),
		Entry("too large, and negative", `[-1E+131072]`, false),
		Entry("too small", `1e-999999`, false),
		Entry("an exponent no integer holds", `1e99999999999999999999`, false),
		Entry("the largest power of ten", `1e131071`, true),
		Entry("the smallest", `1e-16383`, true),
		Entry("zero", `[0, -0.0, 0e5]`, true),
		Entry("in a string", `"1e999999"`, true),
	)

	It("refuses anything that is not JSON", func() {
		for _, given := range []string{"", "{", "nope", `"\x"`} {
			_, err := store.Storable(json.RawMessage(given))
			Expect(err).To(HaveOccurred(), given)
		}
	})

	It("returns a copy", func() {
		given := json.RawMessage(`"x"`)
		stored, err := store.Storable(given)
		Expect(err).NotTo(HaveOccurred())
		stored[1] = 'y'
		Expect(string(given)).To(Equal(`"x"`))
	})
})

var _ = Describe("Stored names", func() {
	It("reads back every origin, and refuses others", func() {
		for _, o := range []store.Origin{store.Webhook, store.Scan, store.Simulated} {
			Expect(store.ParseOrigin(o.String())).To(Equal(o))
		}
		_, err := store.ParseOrigin("Webhook")
		Expect(err).To(HaveOccurred())
	})

	It("claims a scanned event after any live one", func() {
		Expect(store.Webhook.Lane()).To(Equal(store.Simulated.Lane()))
		Expect(store.Scan.Lane()).To(BeNumerically(">", store.Webhook.Lane()))
	})

	It("reads back every outbox status, and refuses others", func() {
		for _, s := range []store.Status{store.Pending, store.Applied, store.WouldApply, store.Failed} {
			Expect(store.ParseStatus(string(s))).To(Equal(s))
		}
		_, err := store.ParseStatus("delivered")
		Expect(err).To(HaveOccurred())
	})

	It("stores a dry run's effects as would-apply, never pending", func() {
		Expect(store.StatusIn(effect.DryRun)).To(Equal(store.WouldApply))
		Expect(store.StatusIn(effect.Mode(0))).To(Equal(store.WouldApply))
		Expect(store.StatusIn(effect.Live)).To(Equal(store.Pending))
	})
})
