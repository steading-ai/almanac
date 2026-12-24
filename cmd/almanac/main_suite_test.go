package main_test

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/gexec"
)

func TestAlmanac(t *testing.T) {
	RegisterFailHandler(Fail)
	// macOS scans a new binary the first time it runs, which can take longer than Gomega's second.
	SetDefaultEventuallyTimeout(10 * time.Second)
	RunSpecs(t, "almanac Suite")
}

// binary is almanac, built once per process. vettool is hostilevet, which a new almanac must pass.
var binary, vettool string

var _ = BeforeSuite(func() {
	var err error
	binary, err = gexec.Build("github.com/ivy/almanac/cmd/almanac")
	Expect(err).NotTo(HaveOccurred())
	vettool, err = gexec.Build("github.com/ivy/almanac/tools/hostilevet")
	Expect(err).NotTo(HaveOccurred())
})

var _ = AfterSuite(gexec.CleanupBuildArtifacts)
