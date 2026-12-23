// Package prompts holds agents' instructions that are fixed when the binary is built, and ones
// that something could choose while it runs.
package prompts

import (
	"embed"
	"io/fs"
	"os"

	"github.com/ivy/almanac/agent"
)

//go:embed label.md
var files embed.FS

const text = "Label {{ repo }}."

var (
	_ = agent.MustPrompt(agent.LoadPrompt(files, "label.md", "repo"))
	_ = agent.MustPrompt(agent.ParsePrompt("inline", text+" Change nothing.", "repo"))
)

var elsewhere fs.FS = files

func chosen(title string) {
	_, _ = agent.ParsePrompt("inline", title)                // want `agent.ParsePrompt takes a constant text`
	_, _ = agent.ParsePrompt("inline", os.Getenv("PROMPT"))  // want `agent.ParsePrompt takes a constant text`
	_, _ = agent.LoadPrompt(os.DirFS("prompts"), "label.md") // want `agent.LoadPrompt takes an embed.FS`
	_, _ = agent.LoadPrompt(elsewhere, "label.md")           // want `agent.LoadPrompt takes an embed.FS`
	parse := agent.ParsePrompt                               // want `agent.ParsePrompt is called, not kept as a value`
	_, _ = parse("inline", title)
}
