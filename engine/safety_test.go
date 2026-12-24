package engine_test

import (
	"context"
	"encoding/json"
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/hostile"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/vocab"
	"github.com/ivy/almanac/wire"
	"github.com/ivy/almanac/workflow"
)

// otherScan finds an event of another kind, shaped as that event is.
var otherScan = vocab.Scan(probes, "probe.other_scan", "pull requests, which this workflow does not handle", scanOther)

func scanOther(context.Context, *workflow.Scanner) ([]workflow.Found, error) {
	return []workflow.Found{{DeliveryID: "scan:other", Kind: "github.pull_request.opened", Payload: json.RawMessage(`{"number": 7}`)}}, nil
}

// mislabelledScan labels a pull request as the workflow's own event.
var mislabelledScan = vocab.Scan(probes, "probe.mislabelled_scan", "pull requests, called something that happened", scanMislabelled)

func scanMislabelled(context.Context, *workflow.Scanner) ([]workflow.Found, error) {
	return []workflow.Found{workflow.Scanned[probeEvent]("scan:mislabelled", json.RawMessage(`{"number": 7}`))}, nil
}

// reachingScan reads through a provider it never declared.
var reachingScan = vocab.Scan(probes, "probe.reaching_scan", "nothing, through a provider it never declared", scanReaching)

func scanReaching(_ context.Context, scanner *workflow.Scanner) ([]workflow.Found, error) {
	_, err := workflow.Get[Packages](scanner)
	return nil, err
}

type noPackages struct{}

func (noPackages) Package(context.Context, hostile.Slug) (hostile.Slug, error) {
	return hostile.Slug{}, nil
}

var _ = Describe("The engine, for the Rust compile-fail cases", func() {
	It("refuses a scan that found another event, before anything is ingested (scan_returns_the_wrong_event)", func() {
		w := linked.Clone()
		w.Scan = otherScan.Name()

		_, err := probing(w).Scan(context.Background(), workflow.NewScanner(providers.New()))
		Expect(err).To(MatchError(ContainSubstring("scan:other is a github.pull_request.opened event, and probe handles probe.happened")))
	})

	It("finds events of its own kind, and refuses one of another shape when it is identified (scan_returns_the_wrong_event)", func() {
		w := linked.Clone()
		w.Scan = mislabelledScan.Name()
		e := probing(w)

		found, err := e.Scan(context.Background(), workflow.NewScanner(providers.New()))
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(HaveLen(1))
		Expect(found[0].Kind).To(Equal("probe.happened"))

		_, err = e.Identify(found[0].Payload)
		var malformed *wire.Malformed
		Expect(errors.As(err, &malformed)).To(BeTrue())
	})

	It("limits a scan to the providers its registration names", func() {
		w := linked.Clone()
		w.Scan = reachingScan.Name()

		_, err := probing(w).Scan(context.Background(), workflow.NewScanner(providers.Provide[Packages](providers.New(), noPackages{})))
		Expect(err).To(MatchError(ContainSubstring("probe.reaching_scan reached for engine_test.Packages, which its registration does not say it needs")))
	})
})
