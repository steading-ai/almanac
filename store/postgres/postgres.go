// Package postgres is a store.Store in PostgreSQL, shared by the almanacs of
// one deployment and separated by almanac.
package postgres

//go:generate sqlc generate

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/effect"
	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/store/postgres/internal/queries"
	"github.com/ivy/almanac/workflow"
)

// migrationLock serialises migrations from almanacs starting at once. It
// spells "almstore".
const migrationLock int64 = 0x616c_6d73_746f_7265

// versionTable records which migrations have run. It is the store's own, so
// the deliveries log can share the database.
const versionTable = "store_schema_version"

// overall is the tripped row for the budget across all workflows.
const overall = "*"

//go:embed migrations/*.sql
var migrations embed.FS

// Store is one almanac's state in PostgreSQL.
type Store struct {
	pool    *pgxpool.Pool
	q       *queries.Queries
	almanac string
}

var _ store.Store = (*Store)(nil)

// New is almanac's state in the database pool reaches. The schema must
// already be up to date: see Migrate. Several stores may share one pool.
func New(pool *pgxpool.Pool, almanac string) *Store {
	return &Store{pool: pool, q: queries.New(pool), almanac: almanac}
}

// Connect reaches the database at url, brings the schema up to date, and
// returns almanac's state in it. Close the store when done with it.
func Connect(ctx context.Context, url, almanac string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, failed(err)
	}
	s := New(pool, almanac)
	if err := s.Ready(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the store's pool.
func (s *Store) Close() {
	s.pool.Close()
}

// Ready is nil when the database answers.
func (s *Store) Ready(ctx context.Context) error {
	if err := s.pool.Ping(ctx); err != nil {
		return failed(err)
	}
	return nil
}

// Migrate brings the store's schema up to date. It is safe to call from
// several processes at once.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	var rust bool
	err := pool.QueryRow(ctx, `SELECT to_regclass('_sqlx_migrations') IS NOT NULL
		AND to_regclass('runs') IS NOT NULL AND to_regclass($1) IS NULL`, versionTable).Scan(&rust)
	if err != nil {
		return failed(fmt.Errorf("cannot read the store's schema: %w", err))
	}
	if rust {
		return diag.RustDatabase()
	}
	if err := migrate(ctx, pool); err != nil {
		return failed(fmt.Errorf("cannot migrate the store: %w", err))
	}
	return nil
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	db := stdlib.OpenDBFromPool(pool)
	defer func() { _ = db.Close() }()
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockID(migrationLock), lock.WithLockTimeout(1, 300))
	if err != nil {
		return err
	}
	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, dir,
		goose.WithTableName(versionTable),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return err
	}
	_, err = provider.Up(ctx)
	return err
}

// inTx runs f in a transaction, committed only if f returns nil.
func (s *Store) inTx(ctx context.Context, f func(q *queries.Queries) error) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return f(s.q.WithTx(tx))
	})
	if err != nil {
		return failed(err)
	}
	return nil
}

// Admit implements store.Store.
func (s *Store) Admit(ctx context.Context, source, deliveryID string, admission store.Admission) (store.Ingest, error) {
	var ingest store.Ingest
	err := s.inTx(ctx, func(q *queries.Queries) error {
		fresh, err := q.MarkSeen(ctx, queries.MarkSeenParams{Almanac: s.almanac, Source: source, DeliveryID: deliveryID})
		if err != nil {
			return err
		}
		if fresh == 0 {
			ingest = store.Duplicate
			return nil
		}
		event := admission.Queue
		if event == nil {
			ingest = admission.Drop
			return nil
		}
		ingest, err = s.enqueue(ctx, q, *event)
		return err
	})
	if err != nil {
		return "", err
	}
	return ingest, nil
}

func (s *Store) enqueue(ctx context.Context, q *queries.Queries, event store.Event) (store.Ingest, error) {
	payload, err := store.Storable(event.Payload)
	if err != nil {
		return "", err
	}
	subjects, err := texts(event.Subjects)
	if err != nil {
		return "", err
	}
	inserted, err := q.Enqueue(ctx, queries.EnqueueParams{
		Almanac:  s.almanac,
		Workflow: event.Workflow,
		Key:      event.Key,
		Payload:  payload,
		Subjects: subjects,
		Lane:     int16(event.Origin.Lane()),
		Origin:   event.Origin.String(),
		Depth:    int32(event.Depth),
	})
	if err != nil {
		return "", err
	}
	running, err := q.Running(ctx, queries.RunningParams{Almanac: s.almanac, Workflow: event.Workflow, Key: event.Key})
	switch {
	case err != nil:
		return "", err
	case running:
		return store.MarkedDirty, nil
	case inserted:
		return store.Queued, nil
	default:
		return store.Coalesced, nil
	}
}

// Claim implements store.Store.
func (s *Store) Claim(ctx context.Context, request store.ClaimRequest) (store.Claim, error) {
	var claim store.Claim
	err := s.inTx(ctx, func(q *queries.Queries) error {
		var err error
		if err = holding(ctx, q, s.almanac, request.Worker); err != nil {
			return err
		}
		claim, err = s.claim(ctx, q, request)
		return err
	})
	if err != nil {
		return store.Claim{}, err
	}
	return claim, nil
}

// holding refuses a worker that does not hold the lease. No worker means the caller knows it is
// the only process.
func holding(ctx context.Context, q *queries.Queries, almanac, worker string) error {
	if worker == "" {
		return nil
	}
	_, err := q.Holding(ctx, queries.HoldingParams{Almanac: almanac, Worker: worker})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.ErrHeldElsewhere
	}
	return err
}

// named is a worker as a column holds it: null for none.
func named(worker string) pgtype.Text { return pgtype.Text{String: worker, Valid: worker != ""} }

func (s *Store) claim(ctx context.Context, q *queries.Queries, request store.ClaimRequest) (store.Claim, error) {
	if err := q.LockClaims(ctx, s.almanac); err != nil {
		return store.Claim{}, err
	}
	since := request.Now.Add(-request.Window)
	workflows := make([]string, len(request.Budgets))
	for i, b := range request.Budgets {
		workflows[i] = b.Workflow
	}
	counts, err := q.StartedSince(ctx, queries.StartedSinceParams{Almanac: s.almanac, Since: since})
	if err != nil {
		return store.Claim{}, err
	}
	waiting, err := q.Held(ctx, queries.HeldParams{Almanac: s.almanac, Workflows: workflows})
	if err != nil {
		return store.Claim{}, err
	}
	started, total := map[string]int{}, 0
	for _, c := range counts {
		started[c.Workflow] = int(c.Started)
		total += int(c.Started)
	}
	held, waitingTotal := map[string]int{}, 0
	for _, w := range waiting {
		held[w.Workflow] = int(w.Held)
		waitingTotal += int(w.Held)
	}
	if limit, capped := request.Overall.Value(); capped && total >= limit {
		if waitingTotal == 0 {
			return store.Claim{}, nil
		}
		return s.trip(ctx, q, overall, request, store.Tripped{Held: waitingTotal})
	}
	var open []string
	for _, b := range request.Budgets {
		if started[b.Workflow] < b.Limit {
			open = append(open, b.Workflow)
			continue
		}
		if held[b.Workflow] == 0 {
			continue
		}
		claim, err := s.trip(ctx, q, b.Workflow, request, store.Tripped{Workflow: b.Workflow, Held: held[b.Workflow]})
		if err != nil || !claim.Idle() {
			return claim, err
		}
	}
	next, err := q.NextClaimable(ctx, queries.NextClaimableParams{Almanac: s.almanac, Workflows: open})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Claim{}, nil
	}
	if err != nil {
		return store.Claim{}, err
	}
	origin, err := store.ParseOrigin(next.Origin)
	if err != nil {
		return store.Claim{}, err
	}
	id, err := q.StartRun(ctx, queries.StartRunParams{
		Almanac:   s.almanac,
		Workflow:  next.Workflow,
		Key:       next.Key,
		Payload:   next.Payload,
		Origin:    next.Origin,
		Depth:     next.Depth,
		StartedAt: request.Now,
		Worker:    named(request.Worker),
	})
	if err != nil {
		return store.Claim{}, err
	}
	if err := q.Dequeue(ctx, queries.DequeueParams{Almanac: s.almanac, Workflow: next.Workflow, Key: next.Key}); err != nil {
		return store.Claim{}, err
	}
	if err := q.Link(ctx, queries.LinkParams{RunID: id, Subjects: next.Subjects}); err != nil {
		return store.Claim{}, err
	}
	return store.Claim{Run: &store.Run{
		ID:       id,
		Workflow: next.Workflow,
		Key:      next.Key,
		Payload:  next.Payload,
		Origin:   origin,
		Depth:    int(next.Depth),
	}}, nil
}

// trip records a trip of scope's budget and its alert, unless one was reported
// in this window, which leaves the claim idle.
func (s *Store) trip(ctx context.Context, q *queries.Queries, scope string, request store.ClaimRequest, tripped store.Tripped) (store.Claim, error) {
	reported, err := q.Trip(ctx, queries.TripParams{
		Almanac: s.almanac, Workflow: scope, Now: request.Now, Since: request.Now.Add(-request.Window),
	})
	if err != nil || reported == 0 {
		return store.Claim{}, err
	}
	alert, err := request.AlertFor(tripped)
	if err != nil {
		return store.Claim{}, err
	}
	if alert != nil {
		err := q.AddAlert(ctx, queries.AddAlertParams{
			Key:     alert.Key,
			Almanac: s.almanac,
			Effect:  alert.Effect,
			Status:  string(store.StatusIn(request.Mode)),
		})
		if err != nil {
			return store.Claim{}, err
		}
	}
	return store.Claim{Tripped: &tripped}, nil
}

// Traces implements store.Store.
func (s *Store) Traces(ctx context.Context, workflow, key string, since time.Time) ([]store.Trace, error) {
	rows, err := s.q.Traces(ctx, queries.TracesParams{Almanac: s.almanac, Workflow: workflow, Key: key, Since: since})
	if err != nil {
		return nil, failed(err)
	}
	traces := make([]store.Trace, len(rows))
	for i, r := range rows {
		if err := traces[i].Kind.UnmarshalText([]byte(r.Kind)); err != nil {
			return nil, failed(err)
		}
		traces[i].Depth = int(r.Depth)
		traces[i].At = r.At
	}
	return traces, nil
}

// Release implements store.Store.
func (s *Store) Release(ctx context.Context, runID string, ending store.Ending, mode effect.Mode) error {
	subjects, err := texts(ending.Links)
	if err != nil {
		return failed(err)
	}
	return s.inTx(ctx, func(q *queries.Queries) error {
		run, err := q.FinishRun(ctx, queries.FinishRunParams{RunID: runID, Almanac: s.almanac, Failed: ending.Failed})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("no run %q to release", runID)
		case err != nil:
			return err
		case run.Status == "finished":
			return nil
		case !run.Ended:
			return store.ErrInterrupted
		}
		if err := q.Link(ctx, queries.LinkParams{RunID: runID, Subjects: subjects}); err != nil {
			return err
		}
		for i, e := range ending.Effects {
			value, err := store.Storable(e)
			if err != nil {
				return err
			}
			err = q.AddEffect(ctx, queries.AddEffectParams{
				Key:     fmt.Sprintf("%s:%d", runID, i),
				Almanac: s.almanac,
				RunID:   runID,
				Seq:     int32(i),
				Effect:  value,
				Status:  string(store.StatusIn(mode)),
			})
			if err != nil {
				return err
			}
		}
		for _, t := range ending.Traces {
			err := q.AddTrace(ctx, queries.AddTraceParams{
				Almanac:  s.almanac,
				Workflow: run.Workflow,
				Key:      run.Key,
				Kind:     t.Kind.String(),
				Depth:    int32(t.Depth),
				At:       t.At,
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// Undelivered implements store.Store.
func (s *Store) Undelivered(ctx context.Context) ([]store.Entry, error) {
	rows, err := s.q.Undelivered(ctx, s.almanac)
	if err != nil {
		return nil, failed(err)
	}
	entries := make([]store.Entry, len(rows))
	for i, r := range rows {
		if entries[i], err = entry(queries.OutboxRow(r)); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

// Outbox implements store.Store.
func (s *Store) Outbox(ctx context.Context, runID string) ([]store.Entry, error) {
	rows, err := s.q.Outbox(ctx, queries.OutboxParams{Almanac: s.almanac, RunID: runID})
	if err != nil {
		return nil, failed(err)
	}
	entries := make([]store.Entry, len(rows))
	for i, r := range rows {
		if entries[i], err = entry(r); err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func (s *Store) Filed(ctx context.Context, workflow, key string) ([]string, error) {
	keys, err := s.q.Filed(ctx, queries.FiledParams{Almanac: s.almanac, Workflow: workflow, Key: key})
	if err != nil {
		return nil, failed(err)
	}
	return keys, nil
}

func entry(r queries.OutboxRow) (store.Entry, error) {
	status, err := store.ParseStatus(r.Status)
	if err != nil {
		return store.Entry{}, failed(err)
	}
	return store.Entry{
		Key:      r.Key,
		RunID:    r.RunID.String,
		Effect:   r.Effect,
		Status:   status,
		Attempts: int(r.Attempts),
		RetryAt:  r.RetryAt.Time,
	}, nil
}

// Delivered implements store.Store.
func (s *Store) Delivered(ctx context.Context, key string) error {
	if err := s.q.Delivered(ctx, queries.DeliveredParams{Key: key, Almanac: s.almanac}); err != nil {
		return failed(err)
	}
	return nil
}

// DeliveryFailed implements store.Store. The reason is kept with the entry;
// U+0000 and bytes that are not UTF-8, which PostgreSQL's text refuses, become
// U+FFFD.
func (s *Store) DeliveryFailed(ctx context.Context, key, reason string, retryAt time.Time) error {
	err := s.q.DeliveryFailed(ctx, queries.DeliveryFailedParams{
		Reason:  strings.ToValidUTF8(strings.ReplaceAll(reason, "\x00", "\uFFFD"), "\uFFFD"),
		RetryAt: pgtype.Timestamptz{Time: retryAt, Valid: !retryAt.IsZero()},
		Key:     key,
		Almanac: s.almanac,
	})
	if err != nil {
		return failed(err)
	}
	return nil
}

// Fruitless implements store.Store.
func (s *Store) Fruitless(ctx context.Context, workflow, key string) (time.Time, bool, error) {
	started, err := s.q.Fruitless(ctx, queries.FruitlessParams{Almanac: s.almanac, Workflow: workflow, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, failed(err)
	}
	return started, true, nil
}

// Recover implements store.Store.
func (s *Store) Recover(ctx context.Context, worker string, working ...string) (int, error) {
	var interrupted int
	err := s.inTx(ctx, func(q *queries.Queries) error {
		if err := holding(ctx, q, s.almanac, worker); err != nil {
			return err
		}
		// A claim commits a run before anybody can say it is being worked, so wait for one
		// under way.
		if err := q.LockClaims(ctx, s.almanac); err != nil {
			return err
		}
		runs, err := q.Interrupt(ctx, queries.InterruptParams{Almanac: s.almanac, Worker: named(worker), Working: append([]string{}, working...)})
		if err != nil {
			return err
		}
		interrupted = len(runs)
		for _, run := range runs {
			origin, err := store.ParseOrigin(run.Origin)
			if err != nil {
				return err
			}
			err = q.Requeue(ctx, queries.RequeueParams{
				Almanac:  s.almanac,
				Workflow: run.Workflow,
				Key:      run.Key,
				Payload:  run.Payload,
				Lane:     int16(origin.Lane()),
				Origin:   run.Origin,
				Depth:    run.Depth,
				RunID:    run.ID,
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return interrupted, nil
}

// Run implements store.Store.
func (s *Store) Run(ctx context.Context, runID string) (store.Run, bool, error) {
	r, err := s.q.Run(ctx, queries.RunParams{RunID: runID, Almanac: s.almanac})
	if errors.Is(err, pgx.ErrNoRows) {
		return store.Run{}, false, nil
	}
	if err != nil {
		return store.Run{}, false, failed(err)
	}
	origin, err := store.ParseOrigin(r.Origin)
	if err != nil {
		return store.Run{}, false, failed(err)
	}
	return store.Run{
		ID:       r.ID,
		Workflow: r.Workflow,
		Key:      r.Key,
		Payload:  r.Payload,
		Origin:   origin,
		Depth:    int(r.Depth),
	}, true, nil
}

// RunsSince implements store.Store.
func (s *Store) RunsSince(ctx context.Context, since time.Time) ([]store.Run, error) {
	rows, err := s.q.RunsSince(ctx, queries.RunsSinceParams{Almanac: s.almanac, Since: since})
	if err != nil {
		return nil, failed(err)
	}
	runs := make([]store.Run, len(rows))
	for i, r := range rows {
		origin, err := store.ParseOrigin(r.Origin)
		if err != nil {
			return nil, failed(err)
		}
		runs[i] = store.Run{ID: r.ID, Workflow: r.Workflow, Key: r.Key, Payload: r.Payload, Origin: origin, Depth: int(r.Depth)}
	}
	return runs, nil
}

// Recorded implements store.Store.
func (s *Store) Recorded(ctx context.Context, runID, name string, occurrence int) (json.RawMessage, bool, error) {
	value, err := s.q.Recorded(ctx, queries.RecordedParams{RunID: runID, Name: name, Occurrence: int32(occurrence)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, failed(err)
	}
	return value, true, nil
}

// Record implements store.Store.
func (s *Store) Record(ctx context.Context, runID, name string, occurrence int, value json.RawMessage) error {
	value, err := store.Storable(value)
	if err == nil {
		err = s.q.Record(ctx, queries.RecordParams{RunID: runID, Name: name, Occurrence: int32(occurrence), Value: value})
	}
	if err != nil {
		return failed(err)
	}
	return nil
}

// RunsFor implements store.Store.
func (s *Store) RunsFor(ctx context.Context, subject workflow.Subject) ([]string, error) {
	ids, err := s.q.RunsFor(ctx, queries.RunsForParams{Subject: subject.String(), Almanac: s.almanac})
	if err != nil {
		return nil, failed(err)
	}
	return ids, nil
}

// texts is subjects as the store keys them.
func texts(subjects []workflow.Subject) ([]string, error) {
	out := make([]string, len(subjects))
	for i, s := range subjects {
		text, err := s.MarshalText()
		if err != nil {
			return nil, err
		}
		out[i] = string(text)
	}
	return out, nil
}
