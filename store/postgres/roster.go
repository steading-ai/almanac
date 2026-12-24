package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ivy/almanac/store"
	"github.com/ivy/almanac/store/postgres/internal/queries"
)

// roster is a store.Roster on a connection of its own. The pool may be busy, or
// hold several connections an outage broke, and a live process must be heard
// from soon after the store returns.
type roster struct {
	pool    *pgxpool.Pool
	almanac string
	conn    *pgx.Conn
}

// Roster implements store.Store. Nothing connects until it is used.
func (s *Store) Roster() store.Roster { return &roster{pool: s.pool, almanac: s.almanac} }

// ask runs f on the roster's connection, and drops the connection if f fails.
func (r *roster) ask(ctx context.Context, f func(q *queries.Queries) error) error {
	if r.conn == nil {
		conn, err := pgx.ConnectConfig(ctx, r.pool.Config().ConnConfig)
		if err != nil {
			return failed(err)
		}
		r.conn = conn
	}
	if err := f(queries.New(r.conn)); err != nil {
		r.Close()
		return failed(err)
	}
	return nil
}

// Join implements store.Roster.
func (r *roster) Join(ctx context.Context, worker string) error {
	return r.ask(ctx, func(q *queries.Queries) error {
		return q.Join(ctx, queries.JoinParams{Almanac: r.almanac, Worker: worker})
	})
}

// Beat implements store.Roster.
func (r *roster) Beat(ctx context.Context, worker string) (store.Roll, error) {
	roll := store.Roll{Beats: map[string]int64{}}
	err := r.ask(ctx, func(q *queries.Queries) error {
		rows, err := q.Beat(ctx, queries.BeatParams{Almanac: r.almanac, Worker: worker})
		for _, row := range rows {
			roll.Holder, roll.Term = row.Holder, row.Term
			switch {
			case row.ID != worker:
				roll.Beats[row.ID] = row.Beat
			case row.Listed:
				// The row is as it was before this beat.
				roll.Beats[row.ID] = row.Beat + 1
			}
		}
		return err
	})
	if err != nil {
		return store.Roll{}, err
	}
	return roll, nil
}

// Remove implements store.Roster.
func (r *roster) Remove(ctx context.Context, worker string, beat int64) (bool, error) {
	var removed int64
	err := r.ask(ctx, func(q *queries.Queries) (err error) {
		removed, err = q.Remove(ctx, queries.RemoveParams{Almanac: r.almanac, Worker: worker, Beat: beat})
		return err
	})
	return removed > 0, err
}

// Take implements store.Roster.
func (r *roster) Take(ctx context.Context, worker, last string) (int64, error) {
	var term int64
	err := r.ask(ctx, func(q *queries.Queries) (err error) {
		term, err = q.Take(ctx, queries.TakeParams{Almanac: r.almanac, Worker: worker, Last: last})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	return term, err
}

// Close implements store.Roster.
func (r *roster) Close() {
	if r.conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = r.conn.Close(ctx)
		r.conn = nil
	}
}
