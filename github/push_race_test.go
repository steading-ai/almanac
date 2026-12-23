package github_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/simforge"
)

// startingLine is the URL of a gateway in front of sim that holds each branch update until two
// have arrived, so that both processes have made their commit before either moves the branch.
func startingLine(sim *simforge.Forge) string {
	target, err := url.Parse(sim.URL())
	Expect(err).NotTo(HaveOccurred())
	forward := httputil.NewSingleHostReverseProxy(target)
	var both sync.WaitGroup
	both.Add(2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			both.Done()
			both.Wait()
		}
		forward.ServeHTTP(w, r)
	}))
	DeferCleanup(server.Close)
	return server.URL
}

var _ = Describe("Two processes delivering one push", func() {
	It("land one commit, and the one refused finds it on a retry", func(ctx SpecContext) {
		sim, number := scripted()
		commit := commitOf(sim, number, branch)
		gateway := startingLine(sim)
		push := func() error {
			c := github.New(gateway, github.Token("token"), github.Retrying(quick()))
			return github.NewForge(c, github.DefaultAuthor()).Push(ctx, "run-1:0", commit)
		}

		outcomes := make([]error, 2)
		var processes sync.WaitGroup
		for i := range outcomes {
			processes.Go(func() { outcomes[i] = push() })
		}
		processes.Wait()

		Expect(outcomes).To(ConsistOf(Succeed(), MatchError(ContainSubstring("422"))))
		landed := []string{"Update", "fix: repair the build\n\nAlmanac-Key: run-1:0"}
		Expect(sim.Pull(repo, int(number)).Commits).To(Equal(landed))

		Expect(push()).To(Succeed())
		Expect(sim.Pull(repo, int(number)).Commits).To(Equal(landed))
	}, SpecTimeout(30*time.Second))
})
