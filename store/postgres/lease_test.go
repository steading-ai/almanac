package postgres_test

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/store/postgres"
)

var _ = Describe("The lease", Label("db"), func() {
	var (
		ctx  context.Context
		pool *pgxpool.Pool
	)
	BeforeEach(func(sc SpecContext) {
		ctx = context.WithoutCancel(sc)
		pool = migrated(ctx)
	})
	// process is another process's lease on scope.
	process := func(scope string, handover time.Duration) *postgres.Lease {
		l := postgres.NewLease(pool, scope)
		l.Handover = handover
		DeferCleanup(l.Close)
		return l
	}
	// cut ends every connection but the pool's own, as a database restart does.
	cut := func() {
		GinkgoHelper()
		_, err := pool.Exec(ctx, `SELECT pg_terminate_backend(pid) FROM pg_locks
			WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
		Expect(err).NotTo(HaveOccurred())
	}

	It("is one process's at a time, for each scope, until it is given up", func() {
		first, second := process("a", 0), process("a", 0)
		Expect(first.Hold(ctx)).To(BeEquivalentTo(1))
		Expect(first.Hold(ctx)).To(BeEquivalentTo(1), "the same term while it is held")
		Expect(second.Hold(ctx)).To(BeZero())
		Expect(process("b", 0).Hold(ctx)).To(BeEquivalentTo(1), "another almanac has a lease of its own")

		first.Close()
		Expect(second.Hold(ctx)).To(BeEquivalentTo(1))
	})

	It("is lost with its connection, and starts a new term when it is taken again", func() {
		first, second := process("a", 0), process("a", 0)
		Expect(first.Hold(ctx)).To(BeEquivalentTo(1))
		cut()
		Expect(first.Hold(ctx)).To(BeEquivalentTo(2), "it was free to take again")
		cut()
		Eventually(func() (int64, error) { return second.Hold(ctx) }).Should(BeEquivalentTo(1))
		Expect(first.Hold(ctx)).To(BeZero(), "another process took it first")
	})

	It("is not acted on for a while by a process that saw another hold it", func() {
		first, second := process("a", 0), process("a", 300*time.Millisecond)
		Expect(first.Hold(ctx)).To(BeEquivalentTo(1))
		Expect(second.Hold(ctx)).To(BeZero())
		first.Close()
		Expect(second.Hold(ctx)).To(BeZero(), "the other may still be finishing an effect")
		Eventually(func() (int64, error) { return second.Hold(ctx) }).Should(BeEquivalentTo(1))
	})

	It("shows whether another process may still be working runs", func() {
		first, second := process("a", 0), process("a", 0)
		Expect(first.Alone(ctx)).To(BeTrue())
		Expect(second.Hold(ctx)).To(BeEquivalentTo(1))
		Expect(first.Alone(ctx)).To(BeFalse())
		Expect(second.Alone(ctx)).To(BeFalse())
		first.Close()
		Expect(second.Alone(ctx)).To(BeTrue())
	})
})
