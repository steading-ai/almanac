-- name: MarkSeen :execrows
INSERT INTO seen (almanac, source, delivery_id) VALUES (@almanac, @source, @delivery_id)
ON CONFLICT DO NOTHING;

-- name: Enqueue :one
-- Queues an event, or replaces the one waiting for its key. The replacement keeps the sooner
-- lane and the deeper chain depth. Returns whether a row was inserted rather than replaced.
INSERT INTO pending (almanac, workflow, key, payload, subjects, lane, origin, depth)
VALUES (@almanac, @workflow, @key, @payload, @subjects, @lane, @origin, @depth)
ON CONFLICT (almanac, workflow, key)
DO UPDATE SET payload = EXCLUDED.payload, subjects = EXCLUDED.subjects,
              lane = LEAST(pending.lane, EXCLUDED.lane),
              origin = EXCLUDED.origin,
              depth = GREATEST(pending.depth, EXCLUDED.depth)
RETURNING (xmax = 0)::boolean AS inserted;

-- name: Running :one
SELECT EXISTS (
    SELECT 1 FROM runs
    WHERE almanac = @almanac AND workflow = @workflow AND key = @key AND status = 'running'
)::boolean AS running;

-- name: LockClaims :exec
-- Claims are rare and short, so one at a time keeps budget counts exact.
SELECT pg_advisory_xact_lock(hashtext(@almanac));

-- name: Holding :one
-- Whether a worker holds the lease. Its row stays until the transaction ends, so it cannot be
-- removed, and the lease taken from it, in between. A beat does not wait for this lock.
SELECT w.id FROM workers w JOIN leases l ON l.almanac = w.almanac AND l.holder = w.id
WHERE w.almanac = @almanac AND w.id = @worker
FOR KEY SHARE OF w;

-- name: Join :exec
INSERT INTO workers (almanac, id) VALUES (@almanac, @worker);

-- name: Beat :many
-- Moves a worker's counter, and returns the roll as it was just before. Listed is whether the
-- worker was there to move it. The two are one statement, so that a database that
-- answers a reader and refuses writes shows nobody to be standing still.
WITH moved AS (
    UPDATE workers m SET beat = m.beat + 1 WHERE m.almanac = @almanac AND m.id = @worker
    RETURNING m.id
)
SELECT w.id, w.beat, EXISTS (SELECT 1 FROM moved)::boolean AS listed,
       coalesce(l.holder, '')::text AS holder, coalesce(l.term, 0)::bigint AS term
FROM workers w LEFT JOIN leases l ON l.almanac = w.almanac
WHERE w.almanac = @almanac;

-- name: Remove :execrows
-- A beat that lands first moves the counter, and this then removes nothing.
DELETE FROM workers WHERE almanac = @almanac AND id = @worker AND beat = @beat;

-- name: Take :one
-- Gives a worker the lease if it is listed, and the last holder still has it and is not. No row
-- means it did not. The worker's row stays until this is done.
INSERT INTO leases (almanac, holder, term)
SELECT t.almanac, t.id, 1 FROM workers t WHERE t.almanac = @almanac AND t.id = @worker
FOR KEY SHARE OF t
ON CONFLICT (almanac) DO UPDATE SET holder = EXCLUDED.holder, term = leases.term + 1
WHERE leases.holder = @last
  AND NOT EXISTS (SELECT 1 FROM workers w WHERE w.almanac = leases.almanac AND w.id = leases.holder)
RETURNING term;

-- name: StartedSince :many
SELECT workflow, count(*)::integer AS started FROM runs
WHERE almanac = @almanac AND started_at > @since
GROUP BY workflow;

-- name: Held :many
-- How many of each workflow's keys could start a run now: none is running, and the last run's
-- effects have all been delivered.
SELECT p.workflow, count(*)::integer AS held FROM pending p
WHERE p.almanac = @almanac AND p.workflow = ANY(@workflows::text[])
  AND NOT EXISTS (
    SELECT 1 FROM runs r
    WHERE r.almanac = p.almanac AND r.workflow = p.workflow
      AND r.key = p.key AND r.status = 'running'
  )
  AND NOT EXISTS (
    SELECT 1 FROM outbox o JOIN runs r ON r.id = o.run_id
    WHERE o.status = 'pending' AND r.almanac = p.almanac
      AND r.workflow = p.workflow AND r.key = p.key
  )
GROUP BY p.workflow;

-- name: Trip :execrows
-- Records a trip unless one was reported since the window opened.
INSERT INTO tripped (almanac, workflow, tripped_at) VALUES (@almanac, @workflow, @now)
ON CONFLICT (almanac, workflow) DO UPDATE SET tripped_at = EXCLUDED.tripped_at
WHERE tripped.tripped_at <= @since;

-- name: NextClaimable :one
-- The next event to start: live before scanned, then oldest first. The row stays locked until
-- the claim commits, so an event arriving meanwhile waits, then queues as a new row. Without
-- the lock it would replace this row and be dequeued unread.
SELECT p.workflow, p.key, p.payload, p.subjects, p.origin, p.depth
FROM pending p
WHERE p.almanac = @almanac
  AND p.workflow = ANY(@workflows::text[])
  AND NOT EXISTS (
    SELECT 1 FROM runs r
    WHERE r.almanac = p.almanac AND r.workflow = p.workflow
      AND r.key = p.key AND r.status = 'running'
  )
  AND NOT EXISTS (
    SELECT 1 FROM outbox o JOIN runs r ON r.id = o.run_id
    WHERE o.status = 'pending' AND r.almanac = p.almanac
      AND r.workflow = p.workflow AND r.key = p.key
  )
ORDER BY p.lane, p.seq
LIMIT 1
FOR UPDATE OF p;

-- name: StartRun :one
INSERT INTO runs (almanac, workflow, key, payload, origin, depth, status, started_at, worker)
VALUES (@almanac, @workflow, @key, @payload, @origin, @depth, 'running', @started_at, @worker)
RETURNING id;

-- name: Dequeue :exec
DELETE FROM pending WHERE almanac = @almanac AND workflow = @workflow AND key = @key;

-- name: Link :exec
INSERT INTO run_subjects (run_id, subject)
SELECT @run_id, subject FROM unnest(@subjects::text[]) AS subject
ON CONFLICT DO NOTHING;

-- name: FinishRun :one
-- Ends a run if it is running, and says what it was before and whether this ended it. No row
-- means this almanac has no such run.
WITH finished AS (
    UPDATE runs SET status = 'finished', finished_at = now(), failed = @failed
    WHERE id = @run_id AND almanac = @almanac AND status = 'running'
    RETURNING id
)
SELECT r.workflow, r.key, r.status, EXISTS (SELECT 1 FROM finished)::boolean AS ended
FROM runs r WHERE r.id = @run_id AND r.almanac = @almanac;

-- name: AddEffect :exec
INSERT INTO outbox (key, almanac, run_id, seq, effect, status)
VALUES (@key, @almanac, @run_id::text, @seq, @effect, @status);

-- name: AddAlert :exec
INSERT INTO outbox (key, almanac, seq, effect, status)
VALUES (@key, @almanac, 0, @effect, @status)
ON CONFLICT (key) DO NOTHING;

-- name: Undelivered :many
SELECT key, run_id, effect, status, attempts, retry_at FROM outbox
WHERE almanac = @almanac AND status = 'pending'
ORDER BY created_at, run_id, seq;

-- name: Outbox :many
SELECT key, run_id, effect, status, attempts, retry_at FROM outbox
WHERE almanac = @almanac AND run_id = @run_id::text
ORDER BY seq;

-- name: Filed :many
-- The keys of the File effects applied for a workflow's key, oldest first.
SELECT o.key FROM outbox o JOIN runs r ON r.id = o.run_id
WHERE o.almanac = @almanac AND r.workflow = @workflow AND r.key = @key
  AND o.status = 'applied' AND o.effect -> 'File' IS NOT NULL
ORDER BY o.created_at, o.run_id, o.seq;

-- name: Delivered :exec
UPDATE outbox SET status = 'applied', applied_at = now()
WHERE key = @key AND almanac = @almanac;

-- name: DeliveryFailed :exec
-- Counts a failure. Without a time to retry, it gives up, and forgets the trace of a question
-- nobody was asked. The key's next run waits for this one's effects, so that trace is the last.
WITH entry AS (
    UPDATE outbox
    SET attempts = attempts + 1,
        last_error = @reason::text,
        retry_at = sqlc.narg(retry_at),
        status = CASE WHEN sqlc.narg(retry_at)::timestamptz IS NULL THEN 'failed' ELSE status END
    WHERE outbox.key = @key AND outbox.almanac = @almanac AND outbox.status = 'pending'
    RETURNING run_id, status, effect
)
DELETE FROM ledger WHERE ctid = (
    SELECT l.ctid FROM entry e
    JOIN runs r ON r.id = e.run_id
    JOIN ledger l ON l.almanac = r.almanac AND l.workflow = r.workflow AND l.key = r.key AND l.kind = 'Ask'
    WHERE e.status = 'failed' AND e.effect -> 'Ask' IS NOT NULL
    ORDER BY l.at DESC LIMIT 1
);

-- name: Fruitless :one
-- When a key's last run started, if it came to nothing and nothing is under way or waiting.
SELECT r.started_at FROM runs r
WHERE r.seq = (
    SELECT max(l.seq) FROM runs l
    WHERE l.almanac = @almanac AND l.workflow = @workflow AND l.key = @key
  )
  AND r.status = 'finished'
  AND (r.failed OR EXISTS (SELECT 1 FROM outbox o WHERE o.run_id = r.id AND o.status = 'failed'))
  AND NOT EXISTS (
    SELECT 1 FROM outbox o
    WHERE o.run_id = r.id AND (o.status = 'pending' OR (o.status = 'applied' AND (
      o.effect -> 'Push' IS NOT NULL OR o.effect -> 'File' IS NOT NULL OR o.effect -> 'Ask' IS NOT NULL
    )))
  )
  AND NOT EXISTS (
    SELECT 1 FROM pending p
    WHERE p.almanac = r.almanac AND p.workflow = r.workflow AND p.key = r.key
  );

-- name: Interrupt :many
-- Ends the runs left running that nobody is working, in the order they started. Of the runs of
-- the worker asking, those are the ones not in working; of the others, those whose worker is not
-- listed, or that name none. A null worker is the only process there is.
WITH interrupted AS (
    UPDATE runs SET status = 'interrupted', finished_at = now()
    WHERE runs.almanac = @almanac AND runs.status = 'running' AND NOT runs.id = ANY(@working::text[])
      AND (sqlc.narg(worker)::text IS NULL OR runs.worker = sqlc.narg(worker)::text OR NOT EXISTS (
        SELECT 1 FROM workers w WHERE w.almanac = runs.almanac AND w.id = runs.worker
      ))
    RETURNING runs.seq, runs.id, runs.workflow, runs.key, runs.payload, runs.origin, runs.depth
)
SELECT id, workflow, key, payload, origin, depth FROM interrupted ORDER BY seq;

-- name: Requeue :exec
-- Queues an interrupted run's event again, with the subjects it was linked to, unless a newer
-- event already waits for its key.
INSERT INTO pending (almanac, workflow, key, payload, subjects, lane, origin, depth)
SELECT @almanac, @workflow, @key, @payload,
       coalesce(array_agg(s.subject ORDER BY s.subject), '{}')::text[], @lane, @origin, @depth
FROM run_subjects s WHERE s.run_id = @run_id
ON CONFLICT (almanac, workflow, key) DO NOTHING;

-- name: Run :one
SELECT id, workflow, key, payload, origin, depth FROM runs
WHERE id = @run_id AND almanac = @almanac;

-- name: RunsSince :many
SELECT id, workflow, key, payload, origin, depth FROM runs
WHERE almanac = @almanac AND started_at >= @since
ORDER BY seq;

-- name: Recorded :one
SELECT value FROM run_log WHERE run_id = @run_id AND name = @name AND occurrence = @occurrence;

-- name: Record :exec
INSERT INTO run_log (run_id, name, occurrence, value) VALUES (@run_id, @name, @occurrence, @value)
ON CONFLICT (run_id, name, occurrence) DO UPDATE SET value = EXCLUDED.value;

-- name: AddTrace :exec
INSERT INTO ledger (almanac, workflow, key, kind, depth, at)
VALUES (@almanac, @workflow, @key, @kind, @depth, @at);

-- name: Traces :many
SELECT kind, depth, at FROM ledger
WHERE almanac = @almanac AND workflow = @workflow AND key = @key AND at > @since
ORDER BY at;

-- name: RunsFor :many
SELECT r.id FROM run_subjects s JOIN runs r ON r.id = s.run_id
WHERE s.subject = @subject AND r.almanac = @almanac
ORDER BY r.seq;
