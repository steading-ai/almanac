package postgres

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ivy/almanac/store"
)

const (
	// DefaultHandover is how long a process that saw another hold the lease waits, once it has
	// taken it, before it acts. A holder that lost its connection may still be applying an
	// effect, or on its way back to say it has runs under way.
	DefaultHandover = 15 * time.Second
	// leaseCheck is how often an open lease checks its connection, and leaseTimeout how long
	// any question about it may take. Together they are well within DefaultHandover.
	leaseCheck   = 5 * time.Second
	leaseTimeout = 5 * time.Second
)

// Lease is a store.Lease held as advisory locks of one PostgreSQL session, on a connection of
// its own. PostgreSQL frees them when the session ends. A connection cut without a word is
// noticed by TCP keepalives, in about 25 seconds.
//
// Session locks need a session, so DATABASE_URL must reach PostgreSQL directly or through a
// pooler in session mode.
type Lease struct {
	pool  *pgxpool.Pool
	scope string
	// Handover is DefaultHandover unless it is set before the lease is first used.
	Handover time.Duration

	mu   sync.Mutex
	conn *pgx.Conn
	held bool
	term int64
	// contested is when another process was last seen holding the lease.
	contested time.Time

	watch sync.Once
	stop  chan struct{}
}

var _ store.Lease = (*Lease)(nil)

// NewLease is the lease on almanac's state in the database pool reaches. Nothing connects
// until it is first asked for. Close it when done.
func NewLease(pool *pgxpool.Pool, almanac string) *Lease {
	return &Lease{pool: pool, scope: almanac, Handover: DefaultHandover, stop: make(chan struct{})}
}

// Hold implements store.Lease.
func (l *Lease) Hold(ctx context.Context) (int64, error) {
	l.watch.Do(func() { go l.keep() })
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.refresh(ctx); err != nil {
		return 0, failed(err)
	}
	if !l.held || (!l.contested.IsZero() && time.Since(l.contested) < l.Handover) {
		return 0, nil
	}
	return l.term, nil
}

// Alone implements store.Lease. Every process with the lease open shares a second lock, so
// taking that one alone shows there is no other.
func (l *Lease) Alone(ctx context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, leaseTimeout)
	defer cancel()
	if err := l.connect(ctx); err != nil {
		return false, failed(err)
	}
	var alone bool
	err := l.conn.QueryRow(ctx, "SELECT pg_try_advisory_lock("+openKey+")", l.scope).Scan(&alone)
	if err == nil && alone {
		_, err = l.conn.Exec(ctx, "SELECT pg_advisory_unlock("+openKey+")", l.scope)
	}
	if err != nil {
		l.drop()
		return false, failed(err)
	}
	return alone, nil
}

// Close gives the lease up. It is free by the time Close returns, if the store can be reached.
func (l *Lease) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	select {
	case <-l.stop:
		return
	default:
		close(l.stop)
	}
	if l.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), leaseTimeout)
		defer cancel()
		_, _ = l.conn.Exec(ctx, "SELECT pg_advisory_unlock_all()")
		l.drop()
	}
}

// The locks' keys, from the scope.
const (
	leaseKey = "hashtextextended('almanac lease ' || $1::text, 0)"
	openKey  = "hashtextextended('almanac open ' || $1::text, 0)"
)

// refresh brings held up to date with the database, connecting again if it must.
func (l *Lease) refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, leaseTimeout)
	defer cancel()
	if l.held {
		// The locks last as long as their session, so a session that answers still has them.
		if l.conn.Ping(ctx) == nil {
			return nil
		}
		l.drop()
	}
	if err := l.connect(ctx); err != nil {
		return err
	}
	if err := l.conn.QueryRow(ctx, "SELECT pg_try_advisory_lock("+leaseKey+")", l.scope).Scan(&l.held); err != nil {
		l.drop()
		return err
	}
	if l.held {
		l.term++
	} else {
		l.contested = time.Now()
	}
	return nil
}

// connect opens the lease's session, if it has none.
func (l *Lease) connect(ctx context.Context) error {
	if l.conn != nil {
		return nil
	}
	config := l.pool.Config().ConnConfig
	config.RuntimeParams["tcp_keepalives_idle"] = "10"
	config.RuntimeParams["tcp_keepalives_interval"] = "5"
	config.RuntimeParams["tcp_keepalives_count"] = "3"
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return err
	}
	l.conn = conn
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock_shared("+openKey+")", l.scope); err != nil {
		l.drop()
		return err
	}
	return nil
}

func (l *Lease) drop() {
	if l.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = l.conn.Close(ctx)
	}
	l.conn, l.held = nil, false
}

// keep checks the lease while its process is busy with a long run and asks nothing of it, so a
// connection that breaks is replaced before another process concludes this one is gone.
func (l *Lease) keep() {
	ticker := time.NewTicker(leaseCheck)
	defer ticker.Stop()
	for {
		select {
		case <-l.stop:
			return
		case <-ticker.C:
		}
		l.mu.Lock()
		select {
		case <-l.stop:
		default:
			// A store that is lost is reported by whatever next needs it.
			_ = l.refresh(context.Background())
		}
		l.mu.Unlock()
	}
}
