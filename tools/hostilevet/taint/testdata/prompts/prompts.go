// Package prompts holds agents' instructions that are fixed once the binary has started, and
// ones that something could choose while it runs: the case prompt_is_not_a_runtime_value.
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

// Files may be a part of the embedded ones.
var (
	part, _ = fs.Sub(files, ".")
	_       = agent.MustPrompt(agent.LoadPrompt(part, "label.md", "repo"))
)

func chosen(title string) {
	_, _ = agent.ParsePrompt("inline", text, "repo")
	_, _ = agent.ParsePrompt("inline", title)                // want `agent.ParsePrompt takes a constant text`
	_, _ = agent.ParsePrompt("inline", os.Getenv("PROMPT"))  // want `agent.ParsePrompt takes a constant text`
	_, _ = agent.LoadPrompt(os.DirFS("prompts"), "label.md") // want `agent.LoadPrompt is called where a package-level variable is declared`
	_, _ = agent.LoadPrompt(files, title)                    // want `agent.LoadPrompt is called where a package-level variable is declared`
	parse := agent.ParsePrompt                               // want `agent.ParsePrompt is called, not kept as a value`
	_, _ = parse("inline", title)
}

var deferred = func(name string) { _, _ = agent.LoadPrompt(files, name) } // want `agent.LoadPrompt is called where a package-level variable is declared`
