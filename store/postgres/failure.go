package postgres

import (
	"errors"
	"io"
	"net"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/store"
)

// failed is err as the store reports it, matching store.ErrUnavailable if
// trying again may work.
func failed(err error) error {
	if passing(err) {
		return diag.Store(store.Unavailable(err))
	}
	return diag.Store(err)
}

// passing is whether err comes from a database that is away, starting, stopping
// or overloaded, and not from what was asked of it. Classes of code are listed
// at https://www.postgresql.org/docs/current/errcodes-appendix.html.
func passing(err error) bool {
	var refused *pgconn.PgError
	if errors.As(err, &refused) {
		if refused.Code == "25006" || refused.Code == "55P03" {
			// A standby being promoted, or a lock not granted in time.
			return true
		}
		switch refused.Code[:min(2, len(refused.Code))] {
		case "08", "40", "53", "57", "58":
			return true
		}
		return false
	}
	var unconnected *pgconn.ConnectError
	var network net.Error
	return errors.As(err, &unconnected) || errors.As(err, &network) || pgconn.SafeToRetry(err) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}
