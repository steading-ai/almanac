package store

import "context"

// Lease is the right to start runs, deliver effects and recover runs for one
// scope. At most one process holds it. A lease ends with the connection it is
// held on, so a process that died, or that the store cannot see, does not keep
// it.
type Lease interface {
	// Hold takes the lease if it is free, and asks the store whether this
	// process still holds it otherwise. It returns the term it is held in, and
	// 0 if another process has it. A lease lost and taken again starts a new
	// term, because another process may have worked in between.
	Hold(ctx context.Context) (term int64, err error)

	// Alone reports whether no other process has opened this lease. One that
	// has may still be finishing runs it claimed while it was the holder.
	Alone(ctx context.Context) (bool, error)
}
