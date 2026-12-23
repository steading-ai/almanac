package store

import "errors"

var (
	// ErrUnavailable is matched by the error of a store that could not be
	// reached, or could not answer for now. Trying again may work. A store's
	// other errors are the same however often it is asked.
	ErrUnavailable = errors.New("the store is unavailable")

	// ErrInterrupted is matched by the error of releasing a run that Recover
	// has taken away. Its event runs again, so nothing was recorded for it.
	ErrInterrupted = errors.New("the run was interrupted, and its event was queued again")
)

// Unavailable is cause, matching ErrUnavailable.
func Unavailable(cause error) error { return unavailable{cause} }

type unavailable struct{ error }

func (u unavailable) Is(target error) bool { return target == ErrUnavailable }
func (u unavailable) Unwrap() error        { return u.error }
