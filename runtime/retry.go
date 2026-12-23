package runtime

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/store"
)

const (
	// MaxDeliveryAttempts is how many times an effect is tried before it is marked failed. With
	// the pauses between, that is about a day.
	MaxDeliveryAttempts = 100
	// MaxRefusedAttempts is how many times an effect is tried when its provider answers no,
	// which takes about eight minutes. Its key's next run waits behind it.
	MaxRefusedAttempts = 5
	// firstDeliveryPause doubles after each failure, up to longestDeliveryPause.
	firstDeliveryPause   = 30 * time.Second
	longestDeliveryPause = 15 * time.Minute

	// MaxScanRetries is how many more runs one scanned event may start when they come to
	// nothing. It bounds what a run that always fails can cost.
	MaxScanRetries = 5
	// firstScanPause triples after each run, so the retries span about thirty hours.
	firstScanPause = 15 * time.Minute
)

// errUnreadable is a stored effect that no attempt can apply.
var errUnreadable = errors.New("the stored effect cannot be read")

// retryAt is when to try an effect again after its attempts-th failure, and zero to give up.
func retryAt(now time.Time, attempts int, failure error) time.Time {
	limit := MaxDeliveryAttempts
	if refused(failure) {
		limit = MaxRefusedAttempts
	}
	if attempts >= limit {
		return time.Time{}
	}
	pause := firstDeliveryPause
	for i := 1; i < attempts && pause < longestDeliveryPause; i++ {
		pause *= 2
	}
	return now.Add(min(pause, longestDeliveryPause))
}

// refused reports whether a failure is an answer rather than an outage.
func refused(failure error) bool {
	if errors.Is(failure, errUnreadable) {
		return true
	}
	var d *diag.Error
	if !errors.As(failure, &d) {
		return false
	}
	switch d.Code {
	case diag.ForgeRefused, diag.ForgePushRefused, diag.ForgeReadOnly:
		return true
	}
	return false
}

// rescan admits a scanned event again when it was seen and its key's last run came to nothing,
// each time after a longer pause. Each retry is a delivery of its own, so the deliveries seen
// are the count, and it survives a restart.
func (r *Runtime) rescan(ctx context.Context, e Envelope, admission store.Admission) (store.Ingest, error) {
	if admission.Queue == nil {
		return store.Duplicate, nil
	}
	started, fruitless, err := r.store.Fruitless(ctx, admission.Queue.Workflow, admission.Queue.Key)
	if err != nil || !fruitless {
		return store.Duplicate, err
	}
	pause := firstScanPause
	for retry := 1; retry <= MaxScanRetries; retry++ {
		if r.clock.Now().Before(started.Add(pause)) {
			break
		}
		ingest, err := r.store.Admit(ctx, e.Source, fmt.Sprintf("%s~retry-%d", e.DeliveryID, retry), admission)
		if err != nil || ingest != store.Duplicate {
			return ingest, err
		}
		pause *= 3
	}
	return store.Duplicate, nil
}
