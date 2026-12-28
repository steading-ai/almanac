package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/deliveries"
	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/internal/pgtest"
	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/store/postgres"
	"github.com/ivy/almanac/store/storetest"
)

// migrated is a pool on a database of the spec's own, with the store's schema.
func migrated(ctx context.Context) *pgxpool.Pool {
	GinkgoHelper()
	pool, err := pgxpool.New(ctx, pgtest.Database())
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(pool.Close)
	Expect(postgres.Migrate(ctx, pool)).To(Succeed())
	return pool
}

func queue(key, payload string) store.Admission {
	return store.Queue(store.Event{Workflow: "w", Key: key, Payload: json.RawMessage(payload)})
}

var _ = Describe("The PostgreSQL store", Label("db"), func() {
	storetest.Conformance(func(ctx context.Context) storetest.Open {
		pool := migrated(ctx)
		return func(scope string) store.Store { return postgres.New(pool, scope) }
	})

	It("refuses a Rust almanac's database and leaves it as it was", func(ctx SpecContext) {
		pool, err := pgxpool.New(ctx, pgtest.Database())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(pool.Close)
		_, err = pool.Exec(ctx, "CREATE TABLE _sqlx_migrations (version bigint); CREATE TABLE runs (id bigint)")
		Expect(err).NotTo(HaveOccurred())

		err = postgres.Migrate(ctx, pool)

		var reported *diag.Error
		Expect(errors.As(err, &reported)).To(BeTrue())
		Expect(reported.Code).To(Equal(diag.StoreRust))
		var added bool
		Expect(pool.QueryRow(ctx, "SELECT to_regclass('store_schema_version') IS NOT NULL").Scan(&added)).To(Succeed())
		Expect(added).To(BeFalse())
	})

	It("migrates a database another program also keeps with sqlx", func(ctx SpecContext) {
		pool, err := pgxpool.New(ctx, pgtest.Database())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(pool.Close)
		_, err = pool.Exec(ctx, "CREATE TABLE _sqlx_migrations (version bigint)")
		Expect(err).NotTo(HaveOccurred())

		Expect(postgres.Migrate(ctx, pool)).To(Succeed())
		Expect(postgres.Migrate(ctx, pool)).To(Succeed())
	})

	It("accepts a redelivery of a delivery that failed to persist", func(ctx SpecContext) {
		s := postgres.New(migrated(ctx), "redelivery")
		_, err := s.Admit(ctx, "t", "d1", queue("a key PostgreSQL refuses \x00", "1"))
		Expect(err).To(HaveOccurred())

		Expect(s.Admit(ctx, "t", "d1", queue("k", "1"))).To(Equal(store.Queued))
	})

	// Whatever Storable lets through, jsonb must take, or one crafted delivery stops the cursor.
	It("takes everything Storable does, and holds the same value", func(ctx SpecContext) {
		pool := migrated(ctx)
		pieces := []string{
			`\ud800`, `\uDBFF`, `\udc00`, `\uDFFF`, `\ud83d\ude00`, `\u0000`, `\u0041`, `\\`, `\"`, `\n`,
			"u0000", "ud800", "a", "\xff", "\xf0\x9f\x98\x80", "\xf0\x9f", "\xed\xa0\x80", "\u007f",
		}
		numbers := []string{
			"0", "-0", "0e999999", "0e-999999", "1", "1.5e3", "1e131071", "1e131072", "9.9e131071", "10e131071",
			"0.001e131074", "0.001e131075", "1e-16383", "1e-16384", "0.1e-16382", "0.1e-16383", "1e999999",
			"1e2147483648", "1e-2147483649", "-1e131072", "100e131069", "100e131070",
		}
		random := rand.New(rand.NewPCG(uint64(GinkgoRandomSeed()), 0))
		text := func() string {
			var b strings.Builder
			for range random.IntN(6) {
				b.WriteString(pieces[random.IntN(len(pieces))])
			}
			return `"` + b.String() + `"`
		}
		documents := append([]string{strings.Repeat("[", 10_000) + strings.Repeat("]", 10_000)}, numbers...)
		for range 3000 {
			documents = append(documents, fmt.Sprintf(`{%s: [%s, %s]}`, text(), text(), numbers[random.IntN(6)]))
		}
		for _, document := range documents {
			stored, err := store.Storable(json.RawMessage(document))
			if err != nil {
				continue
			}
			var held string
			Expect(pool.QueryRow(ctx, "SELECT $1::text::jsonb::text", string(stored)).Scan(&held)).To(Succeed(), "%q became %q", document, stored)
			if len(document) < 1000 && !strings.Contains(document, "e13107") {
				Expect(held).To(MatchJSON(stored), "%q", document)
			}
		}
	})

	It("is itself refused a second active run for a key", func(ctx SpecContext) {
		pool := migrated(ctx)
		insert := `INSERT INTO runs (almanac, workflow, key, payload, origin, depth, status, started_at)
		           VALUES ('a', 'w', 'k', 'null', 'webhook', 0, 'running', now())`
		_, err := pool.Exec(ctx, insert)
		Expect(err).NotTo(HaveOccurred())

		_, err = pool.Exec(ctx, insert)
		Expect(err).To(MatchError(ContainSubstring("one_active_run_per_key")))
	})

	It("shares a database with the deliveries log", func(ctx SpecContext) {
		url := pgtest.Database()
		log, err := deliveries.Connect(ctx, url)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(log.Close)
		s, err := postgres.Connect(ctx, url, "shared")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(s.Close)

		Expect(s.Admit(ctx, "t", "d1", queue("k", "1"))).To(Equal(store.Queued))
		Expect(log.Append(ctx, deliveries.Delivery{Source: "t", DeliveryID: "d1", Kind: "k", Body: []byte("{}")})).To(BeTrue())
	})

	// The lock on runs stops the claim after it has read the waiting event and before it takes the
	// event off the queue, so the admission always lands between the two.
	It("keeps an event that arrives while its key is being claimed", func(ctx SpecContext) {
		pool := migrated(ctx)
		s := postgres.New(pool, "claiming")
		Expect(s.Admit(ctx, "t", "d1", queue("k", `"old"`))).To(Equal(store.Queued))
		waiting := func() int {
			GinkgoHelper()
			var n int
			Expect(pool.QueryRow(ctx, "SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted").Scan(&n)).To(Succeed())
			return n
		}
		gate, err := pool.Begin(ctx)
		Expect(err).NotTo(HaveOccurred())
		_, err = gate.Exec(ctx, "LOCK TABLE runs IN SHARE MODE")
		Expect(err).NotTo(HaveOccurred())

		request := store.ClaimRequest{Budgets: []store.Budget{{Workflow: "w", Limit: 10}}, Window: time.Hour, Now: time.Now()}
		claimed := make(chan store.Claim, 1)
		go func() {
			defer GinkgoRecover()
			claim, err := s.Claim(ctx, request)
			Expect(err).NotTo(HaveOccurred())
			claimed <- claim
		}()
		Eventually(waiting).Should(Equal(1), "the claim has read the old event")
		admitted := make(chan store.Ingest, 1)
		go func() {
			defer GinkgoRecover()
			ingest, err := s.Admit(ctx, "t", "d2", queue("k", `"new"`))
			Expect(err).NotTo(HaveOccurred())
			admitted <- ingest
		}()
		Eventually(func() bool { return len(admitted) == 1 || waiting() == 2 }).Should(BeTrue())
		Expect(gate.Commit(ctx)).To(Succeed())

		first := <-claimed
		Expect(first.Run.Payload).To(MatchJSON(`"old"`))
		Expect(<-admitted).To(Equal(store.MarkedDirty))
		Expect(s.Release(ctx, first.Run.ID, store.Ending{}, effect.Live)).To(Succeed())
		second, err := s.Claim(ctx, request)
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Run).NotTo(BeNil(), "the new event runs once the old one's run ends")
		Expect(second.Run.Payload).To(MatchJSON(`"new"`))
	})

	It("says when trying again may work, and when it would not", func(ctx SpecContext) {
		s := postgres.New(migrated(ctx), "lost")
		_, err := s.Admit(ctx, "t", "d1", queue("a key PostgreSQL refuses \x00", "1"))
		Expect(err).NotTo(MatchError(store.ErrUnavailable))

		away, err := pgxpool.New(ctx, "postgres://nobody@127.0.0.1:1/none")
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(away.Close)
		_, err = postgres.New(away, "lost").Undelivered(ctx)
		Expect(err).To(MatchError(store.ErrUnavailable))
	})

	It("migrates once when almanacs start at once", func(ctx SpecContext) {
		url := pgtest.Database()
		errs := make(chan error, 4)
		for range cap(errs) {
			go func() {
				s, err := postgres.Connect(ctx, url, "racing")
				if err == nil {
					s.Close()
				}
				errs <- err
			}()
		}
		for range cap(errs) {
			Expect(<-errs).To(Succeed())
		}
	})
})
