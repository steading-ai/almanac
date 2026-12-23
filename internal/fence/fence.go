// Package fence shows text as inert Markdown code, for trackers that write text an attacker may
// have written.
package fence

import "strings"

// Text is text in a code fence longer than any run of backticks in it, so the text cannot close
// the fence, and mentions, markup and instructions inside it do nothing. No text needs no fence.
func Text(text string) string {
	if text == "" {
		return ""
	}
	longest := 0
	for run := range strings.FieldsFuncSeq(text, func(r rune) bool { return r != '`' }) {
		longest = max(longest, len(run))
	}
	fence := strings.Repeat("`", max(longest, 2)+1)
	return fence + "text\n" + text + "\n" + fence
}
