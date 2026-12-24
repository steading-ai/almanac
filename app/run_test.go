package app_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/almanactest"
	"github.com/ivy/almanac/app"
	"github.com/ivy/almanac/config"
	"github.com/ivy/almanac/deliveries"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/internal/pgtest"
	"github.com/ivy/almanac/providers"
	"github.com/ivy/almanac/runtime"
	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/store/postgres"
	"github.com/ivy/almanac/store/storetest"
)

// syncBuffer is output written from more than one goroutine.
type syncBuffer struct {
	mu   sync.Mutex
	text []byte
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.text = append(b.text, p...)
	_, _ = GinkgoWriter.Write(p)
	return len(p), nil
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.text)
}

// daemon is one process running the run verb in this one.
type daemon struct {
	stderr *syncBuffer
	code   chan int
	cancel context.CancelFunc
}

// start runs the run verb of a, with args after it, until stop.
func start(a app.Almanac, args ...string) *daemon {
	ctx, cancel := context.WithCancel(context.Background())
	d := &daemon{stderr: &syncBuffer{}, code: make(chan int, 1), cancel: cancel}
	go func() {
		defer GinkgoRecover()
		d.code <- a.Execute(ctx, append([]string{"run"}, args...), GinkgoWriter, d.stderr)
	}()
	return d
}

// stop asks the daemon to stop, as SIGTERM does, and returns its exit status.
func (d *daemon) stop() int {
	d.cancel()
	var code int
	Eventually(d.code).WithTimeout(30 * time.Second).Should(Receive(&code))
	return code
}

// healthy waits until the daemon at address answers its health check.
func healthy(address string) {
	GinkgoHelper()
	Eventually(func() (int, error) {
		response, err := http.Get("http://" + address + "/healthz")
		if err != nil {
			return 0, err
		}
		return response.StatusCode, response.Body.Close()
	}).WithTimeout(30 * time.Second).Should(Equal(http.StatusOK))
}

var _ = Describe("run", func() {
	It("needs a database", func() {
		out := execute(newWorld().almanac(holding), "--format", "json", "run")
		Expect(out.code).To(Equal(1))
		Expect(decoded(out.stderr)).To(HaveKeyWithValue("code", "almanac::config::env_missing"))
		Expect(out.stderr).To(ContainSubstring("DATABASE_URL"))
	})

	It("fails at start-up with a diagnostic when a provider is missing", func() {
		setenv("DATABASE_URL", "postgres://unreachable.invalid/none")
		w := newWorld()
		w.fleet = nil
		out := execute(w.almanac(watching), "--format", "json", "run")
		Expect(out.code).To(Equal(1))
		Expect(decoded(out.stderr)).To(HaveKeyWithValue("code", "almanac::provider::missing"))
	})

	DescribeTable("answers health checks on loopback only",
		func(listen string) {
			setenv("DATABASE_URL", "postgres://unreachable.invalid/none")
			setenv("ALMANAC_LISTEN", listen)
			out := execute(newWorld().almanac(holding), "--format", "json", "run")
			Expect(out.code).To(Equal(1))
			Expect(decoded(out.stderr)).To(And(HaveKeyWithValue("code", "almanac::config::listen"),
				HaveKeyWithValue("message", "ALMANAC_LISTEN="+listen+" is not a loopback address and port")))
		},
		Entry("not every interface", "0.0.0.0:8790"),
		Entry("not a host's own address", "192.0.2.1:8790"),
		Entry("not a name", "localhost:8790"),
		Entry("not without a port", "127.0.0.1"),
	)

	It("answers on 127.0.0.1:8790 unless listen or ALMANAC_LISTEN says otherwise", func() {
		Expect(app.HealthAddress(config.Config{})).To(Equal("127.0.0.1:8790"))
		Expect(app.HealthAddress(config.Config{Listen: "[::1]:9000"})).To(Equal("[::1]:9000"))
	})

	Context("with a database", Label("db"), func() {
		var (
			ctx     context.Context
			w       *world
			log     *deliveries.Log
			address string
		)
		BeforeEach(func(sc SpecContext) {
			ctx = context.WithoutCancel(sc)
			w = newWorld()
			url := pgtest.Database()
			address = freeAddress()
			setenv("DATABASE_URL", url)
			setenv("ALMANAC_LISTEN", address)
			var err error
			log, err = deliveries.Connect(ctx, url)
			Expect(err).NotTo(HaveOccurred())
			DeferCleanup(log.Close)
		})

		It("stopped mid-run, abandons the run after its grace, and the next start resumes it", func() {
			setenv("ALMANAC_MODE", "live")
			gated := almanactest.Replying(okReply).Gated()
			w.answering(gated)
			a := app.WithGrace(w.almanac(holding), 200*time.Millisecond)

			first := start(a)
			healthy(address)
			logged(ctx, log, "d1", opened, pull(1))
			Eventually(gated.Calls).Should(Equal(1), "the run reaches its agent")
			Expect(w.forge.Statuses()).To(Equal([]almanactest.Status{{On: held, State: effect.Pending}}))
			Expect(first.stop()).To(Equal(0), "a stop is not an error")
			Expect(first.stderr.String()).To(ContainSubstring("abandoning in-flight runs"))
			Expect(w.forge.Statuses()).To(Equal([]almanactest.Status{{On: held, State: effect.Pending}}), "nothing was decided")

			answering := almanactest.Replying(okReply)
			w.answering(answering)
			second := start(a)
			Eventually(w.forge.Statuses).Should(Equal([]almanactest.Status{{On: held, State: effect.Success}}), "the run resumed and finished")
			Expect(answering.Calls()).To(Equal(1))
			Expect(second.stop()).To(Equal(0))
			Expect(second.stderr.String()).To(MatchRegexp(`"msg":"running".*"requeued":1`))
			Expect(second.stderr.String()).To(ContainSubstring("stopped cleanly"))
		})

		// crates/almanac/src/daemon.rs logs "scheduled scan finished" with these fields, and
		// docs/operating.md tells the operator to watch for it.
		It("logs each scheduled scan with what it found and how long it took", func() {
			d := start(w.almanac(watching))
			healthy(address)
			Eventually(d.stderr.String).Should(MatchRegexp(
				`"level":"INFO","msg":"scheduled scan finished","found":1,"queued":1,"unchanged":0,"rejected":0,"skipped":false,"seconds":\d`))
			Expect(d.stop()).To(Equal(0))
		})

		It("follows the log, and stops cleanly once its run is done", func() {
			setenv("ALMANAC_MODE", "live")
			d := start(w.almanac(holding))
			healthy(address)
			logged(ctx, log, "d1", opened, pull(1))
			logged(ctx, log, "d2", "github.issues.opened", []byte(`{}`))
			Eventually(w.forge.Statuses).Should(Equal([]almanactest.Status{{On: held, State: effect.Success}}))
			Expect(d.stop()).To(Equal(0))
			Expect(d.stderr.String()).To(MatchRegexp(`"msg":"running","almanac":"almanac-spec","scope":"almanac-spec","mode":"live","read_only":false,"requeued":0,"listen":"` + address + `"`))
			Expect(d.stderr.String()).To(ContainSubstring("stopped cleanly"))
		})

		DescribeTable("applies effects only when ALMANAC_MODE is live, and --dry-run wins",
			func(mode string, args []string, scope string, applies bool) {
				if mode != "" {
					setenv("ALMANAC_MODE", mode)
				}
				d := start(w.almanac(holding), args...)
				healthy(address)
				logged(ctx, log, "d1", opened, pull(1))
				Eventually(d.stderr.String).Should(ContainSubstring(`"msg":"run finished"`))
				Expect(d.stop()).To(Equal(0))
				Expect(d.stderr.String()).To(ContainSubstring(`"scope":"` + scope + `"`))
				if applies {
					Expect(w.forge.Statuses()).To(Equal([]almanactest.Status{{On: held, State: effect.Success}}))
				} else {
					Expect(w.forge.Calls()).To(BeEmpty())
				}
			},
			Entry("live", "live", nil, "almanac-spec", true),
			Entry("live, with --dry-run", "live", []string{"--dry-run"}, "almanac-spec.dry-run", false),
			Entry("unset", "", nil, "almanac-spec.dry-run", false),
			Entry("anything but live", "Live", nil, "almanac-spec.dry-run", false),
		)

		It("calls no model and writes nothing when read-only, whatever the mode", func() {
			setenv("ALMANAC_MODE", "live")
			setenv("ALMANAC_READ_ONLY", "1")
			d := start(w.almanac(holding))
			healthy(address)
			logged(ctx, log, "d1", opened, pull(1))
			Eventually(d.stderr.String).Should(ContainSubstring(`"msg":"run failed"`))
			Expect(d.stop()).To(Equal(0))
			Expect(d.stderr.String()).To(ContainSubstring(`"mode":"dry-run","read_only":true`))
			Expect(w.forge.Calls()).To(BeEmpty())
			Expect(w.harness.Calls()).To(BeZero())
		})

		It("is the only one delivering while backfill runs beside it", func() {
			setenv("ALMANAC_MODE", "live")
			a := w.almanac(asking)
			a.Setup = func(ctx context.Context, s app.Setting) (*providers.Set, error) {
				set, err := w.setup(ctx, s)
				return providers.Provide[effect.Tracker](set, slowTracker{w.tracker}), err
			}
			d := start(a)
			healthy(address)
			const pulls = 20
			for i := range pulls {
				logged(ctx, log, fmt.Sprintf("d%d", i), opened, pull(i+1))
			}
			Eventually(w.tracker.Calls).WithTimeout(10*time.Second).ShouldNot(BeEmpty(), "the daemon is asking")
			beside := execute(a, "--format", "json", "backfill")
			Expect(beside.code).To(Equal(0))
			Expect(decoded(beside.stdout)).To(And(HaveKeyWithValue("elsewhere", true), HaveKeyWithValue("outcomes", BeEmpty())))

			Eventually(w.tracker.Filed).WithTimeout(10 * time.Second).Should(HaveLen(pulls))
			Expect(d.stop()).To(Equal(0))
			Expect(w.tracker.Calls()).To(HaveLen(pulls), "each question was asked once")
		})

		It("runs what backfill and simulate queue beside it, without disturbing the run under way", func() {
			setenv("ALMANAC_MODE", "live")
			gated := almanactest.Replying(okReply).Gated()
			w.answering(gated)
			a := w.almanac(holding)
			d := start(a)
			healthy(address)
			logged(ctx, log, "d1", opened, pull(1))
			Eventually(gated.Calls).WithTimeout(10*time.Second).Should(Equal(1), "a run is under way")

			simulated := execute(a, "simulate", opened, fixture(pull(2)))
			Expect(simulated.code).To(Equal(0))
			Expect(simulated.stdout).To(Equal("simulate: queued\n" + runtime.ErrHeldElsewhere.Error() + "\n"))
			gated.Release()
			Eventually(gated.Calls).WithTimeout(10*time.Second).Should(Equal(2), "the daemon runs what simulate queued")
			gated.Release()
			Eventually(func() int { return strings.Count(d.stderr.String(), `"msg":"run finished"`) }).WithTimeout(10 * time.Second).Should(Equal(2))
			Expect(d.stop()).To(Equal(0))
			Expect(gated.Calls()).To(Equal(2), "neither run was repeated")
		})

		Describe("after the process that ran it crashed", func() {
			const handover = 2 * time.Second
			// crashed leaves a run under way whose process will never be heard from again.
			crashed := func() {
				GinkgoHelper()
				st, err := postgres.Connect(ctx, os.Getenv("DATABASE_URL"), "almanac-spec")
				Expect(err).NotTo(HaveOccurred())
				DeferCleanup(st.Close)
				_, err = st.Admit(ctx, "github", "d1", store.Queue(store.Event{Workflow: holding.Name(), Key: "k", Payload: pull(1)}))
				Expect(err).NotTo(HaveOccurred())
				p := storetest.NewProcess(st, handover)
				term, err := p.Hold(ctx)
				Expect(err).NotTo(HaveOccurred())
				claim, err := st.Claim(ctx, store.ClaimRequest{
					Budgets: []store.Budget{{Workflow: holding.Name(), Limit: 9}}, Window: time.Hour, Now: time.Now(), Worker: term.Worker,
				})
				Expect(err).NotTo(HaveOccurred())
				Expect(claim.Run).NotTo(BeNil())
				p.Cut()
			}

			It("run finishes what it left, once it is known to be gone", func() {
				setenv("ALMANAC_MODE", "live")
				crashed()
				d := start(app.WithHandover(w.almanac(holding), handover))
				Eventually(w.forge.Statuses).WithTimeout(5 * handover).Should(Equal([]almanactest.Status{{On: held, State: effect.Success}}))
				Expect(d.stop()).To(Equal(0))
				Expect(d.stderr.String()).To(MatchRegexp(`"msg":"running".*"requeued":1`))
			})

			It("simulate runs what it queues, and does not leave it to the dead", func() {
				setenv("ALMANAC_MODE", "live")
				crashed()
				out := execute(app.WithHandover(w.almanac(holding), handover), "simulate", opened, fixture(pull(2)))
				Expect(out.code).To(Equal(0))
				Expect(out.stdout).To(ContainSubstring("simulate: queued\nran "))
			})
		})

		It("refuses a port another process holds", func() {
			busy := start(w.almanac(holding))
			healthy(address)
			out := execute(w.almanac(holding), "--format", "json", "run")
			Expect(out.code).To(Equal(1))
			Expect(decoded(out.stderr)).To(And(HaveKeyWithValue("code", "almanac::config::listen"),
				HaveKeyWithValue("message", "cannot listen on "+address)))
			Expect(busy.stop()).To(Equal(0))
		})
	})
})
