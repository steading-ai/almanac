package postgres_test

import (
	"context"
	"io"
	"net"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ivy/almanac/internal/pgtest"
	"github.com/ivy/almanac/store/lease"
	"github.com/ivy/almanac/store/postgres"
)

// What a lease does on any store is in storetest. These are the ways a PostgreSQL connection
// fails.
var _ = Describe("The lease", Label("db"), func() {
	const handover = 2 * time.Second
	var (
		ctx  context.Context
		pool *pgxpool.Pool
	)
	BeforeEach(func(sc SpecContext) { ctx = context.WithoutCancel(sc) })
	process := func(pool *pgxpool.Pool) *lease.Lease {
		l := lease.New(postgres.New(pool, "a").Roster(), handover)
		DeferCleanup(l.Close)
		return l
	}
	held := func(l *lease.Lease) func() int64 {
		return func() int64 {
			term, err := l.Hold(ctx)
			if err != nil {
				return 0
			}
			return term.ID
		}
	}

	It("outlasts the connection it is shown on, and a restart of the database", func() {
		pool = migrated(ctx)
		first, second := process(pool), process(pool)
		Expect(held(first)()).To(BeEquivalentTo(1))
		Expect(held(second)()).To(BeZero())
		pgtest.Outage(pool)()
		Consistently(held(second)).WithTimeout(2 * handover).Should(BeZero())
		Expect(held(first)()).To(BeEquivalentTo(1), "the same term, because nobody else had it")
	})

	It("is kept when connections go silent, and are never closed, and the store then answers new ones", func() {
		direct := pgtest.Database()
		var err error
		pool, err = pgxpool.New(ctx, direct)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(pool.Close)
		Expect(postgres.Migrate(ctx, pool)).To(Succeed())
		p := newSilentProxy(direct)
		through, err := pgxpool.New(ctx, p.url)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(through.Close)

		first, second := process(through), process(pool)
		Expect(held(first)()).To(BeEquivalentTo(1))
		Expect(held(second)()).To(BeZero())
		p.silence()
		Consistently(held(second)).WithTimeout(2 * handover).Should(BeZero())
		Expect(held(first)()).To(BeEquivalentTo(1))
	})
})

// silentProxy passes connections on to PostgreSQL. After silence, those it has carry nothing
// more and stay open, as when a network path is lost, and new ones work.
type silentProxy struct {
	url   string
	epoch atomic.Int32
}

func (p *silentProxy) silence() { p.epoch.Add(1) }

func newSilentProxy(server string) *silentProxy {
	GinkgoHelper()
	to, err := url.Parse(server)
	Expect(err).NotTo(HaveOccurred())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	Expect(err).NotTo(HaveOccurred())
	DeferCleanup(listener.Close)
	p := &silentProxy{}
	target := to.Host
	to.Host = listener.Addr().String()
	p.url = to.String()
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			upstream, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			opened := p.epoch.Load()
			carry := func(to, from net.Conn) {
				buffer := make([]byte, 32<<10)
				for {
					n, err := from.Read(buffer)
					if p.epoch.Load() != opened {
						_, _ = io.Copy(io.Discard, from)
						return
					}
					if n > 0 {
						_, _ = to.Write(buffer[:n])
					}
					if err != nil {
						_ = to.Close()
						return
					}
				}
			}
			go carry(upstream, client)
			go carry(client, upstream)
		}
	}()
	return p
}
