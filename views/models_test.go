package views_test

import (
	. "github.com/ivy/almanac/dsl"
	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/internal/fixture/sample"
	"github.com/ivy/almanac/model"
)

var (
	reported     = EventOf(sample.ErrorReported)
	reportedID   = Field[uint64](reported, "issue_id")
	reportedRepo = Field[hostile.Slug](reported, "repo")
)

// closes is a workflow whose only ending resolves item.
func closes(item Item) model.Workflow {
	return Define("closes", Intent("Close work that is done."), On(sample.ErrorReported), Key(reportedID), May(Resolves), Limits(PerHour(1)),
		Decide("done", "Is it done?", Otherwise("close", "Close it", Resolve(reportedRepo, item, Title("Error %d is gone"), reportedID))))
}

var (
	closesFiled = closes(Filed(reportedID))
	closesNamed = closes(Named(reportedRepo))
)
