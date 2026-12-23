package github_test

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/github"
	"github.com/ivy/almanac/simforge"
)

// answer is what a gateway says to a POST, after passing it on or not.
type answer func(w http.ResponseWriter, passOn func())

// inFrontOf is the URL of a gateway in front of sim. It gives answer to the first POST that
// makes an issue or a comment, and the next stale lists of issues or comments do not show what
// that POST made. It passes on everything else.
func inFrontOf(sim *simforge.Forge, first answer, stale int) string {
	target, err := url.Parse(sim.URL())
	Expect(err).NotTo(HaveOccurred())
	forward := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	answered := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/issues") && !strings.HasSuffix(r.URL.Path, "/comments") {
			forward.ServeHTTP(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && !answered:
			answered = true
			first(w, func() { forward.ServeHTTP(httptest.NewRecorder(), r) })
		case r.Method == http.MethodGet && answered && stale > 0:
			stale--
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("[]"))
		default:
			forward.ServeHTTP(w, r)
		}
	}))
	DeferCleanup(server.Close)
	return server.URL
}

func badGateway(w http.ResponseWriter, passOn func()) {
	passOn()
	w.WriteHeader(http.StatusBadGateway)
}

func hangUp(w http.ResponseWriter, passOn func()) {
	passOn()
	connection, _, err := w.(http.Hijacker).Hijack()
	Expect(err).NotTo(HaveOccurred())
	_ = connection.Close()
}

// limited refuses a request for GitHub's rate limit, so GitHub does not act on it.
func limited(w http.ResponseWriter, _ func()) {
	w.Header().Set("Retry-After", "0")
	w.WriteHeader(http.StatusTooManyRequests)
}

// creations counts the issues and comments GitHub was asked to make.
func creations(sim *simforge.Forge) int {
	count := 0
	for _, w := range sim.Writes() {
		if w.Method == http.MethodPost && (strings.HasSuffix(w.Path, "/issues") || strings.HasSuffix(w.Path, "/comments")) {
			count++
		}
	}
	return count
}

var _ = Describe("A GitHub write whose answer is lost", func() {
	through := func(url string) *github.Issues {
		return github.NewIssues(github.New(url, github.Token("token"), github.Retrying(quick())), "")
	}
	file := func(ctx SpecContext, t *github.Issues, _ uint64) error {
		return t.File(ctx, "run-1:0", work("details"))
	}
	ask := func(ctx SpecContext, t *github.Issues, pull uint64) error {
		return t.Ask(ctx, "run-1:0", question(pull, "details"))
	}

	DescribeTable("is made once",
		func(ctx SpecContext, write func(SpecContext, *github.Issues, uint64) error, lose answer, stale int) {
			sim, number := scripted()
			Expect(write(ctx, through(inFrontOf(sim, lose, stale)), number)).To(Succeed())
			Expect(creations(sim)).To(Equal(1))
		},
		Entry("filing an issue, behind a gateway that fails", file, badGateway, 0),
		Entry("filing an issue, over a connection that drops", file, hangUp, 0),
		Entry("filing an issue GitHub lists late", file, badGateway, 2),
		Entry("asking on a pull request, behind a gateway that fails", ask, badGateway, 0),
		Entry("asking on a pull request, over a connection that drops", ask, hangUp, 0),
		Entry("asking with a comment GitHub lists late", ask, badGateway, 2),
	)

	It("comments once on the issue it closes, and closes it", func(ctx SpecContext) {
		sim, _ := scripted()
		Expect(issues(sim, "").File(ctx, "run-1:0", work("details"))).To(Succeed())
		closing := effect.Closing{Target: slug, Keys: []string{"run-1:0"}, Evidence: "It passes now."}

		Expect(through(inFrontOf(sim, badGateway, 0)).Resolve(ctx, "run-2:0", closing)).To(Succeed())
		Expect(creations(sim)).To(Equal(2), "the issue, and one comment on it")
		writes := sim.Writes()
		Expect(writes[len(writes)-1].Body).To(HaveKeyWithValue("state", "closed"))
	})

	It("leaves one it cannot find to the next delivery, which finds it", func(ctx SpecContext) {
		sim, _ := scripted()
		tracker := through(inFrontOf(sim, badGateway, quick().Attempts-1))
		Expect(tracker.File(ctx, "run-1:0", work("details"))).To(MatchError(ContainSubstring("502")))
		Expect(creations(sim)).To(Equal(1))

		Expect(tracker.File(ctx, "run-1:0", work("details"))).To(Succeed())
		Expect(creations(sim)).To(Equal(1))
	})

	It("is sent again when GitHub refused it for its rate limit, and so did not act", func(ctx SpecContext) {
		sim, _ := scripted()
		tracker := through(inFrontOf(sim, limited, 0))
		Expect(tracker.File(ctx, "run-1:0", work("details"))).To(Succeed())
		Expect(creations(sim)).To(Equal(1))
	})
})
