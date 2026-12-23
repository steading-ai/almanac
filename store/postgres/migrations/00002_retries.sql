-- +goose Up

-- Whether a run failed, so a later scan can tell its work was never done.
ALTER TABLE runs ADD COLUMN failed boolean NOT NULL DEFAULT false;
-- A key's last run.
CREATE INDEX runs_by_key ON runs (almanac, workflow, key, seq);

-- When a failed effect may be tried again. Null is at once.
ALTER TABLE outbox ADD COLUMN retry_at timestamptz;

-- The processes working each almanac. Each moves its own counter to show that it lives, and its
-- row is deleted when it stops, or when another process has seen the counter stand still for too
-- long. A deleted worker never comes back: a process that was wrong about it joins as a new one.
CREATE TABLE workers (
    almanac text NOT NULL,
    id      text NOT NULL,
    beat    bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (almanac, id)
);
-- The worker that last took the right to act for each almanac. Once it has no row in workers,
-- another may take it.
CREATE TABLE leases (
    almanac text PRIMARY KEY,
    holder  text NOT NULL,
    term    bigint NOT NULL
);
-- The worker that claimed a run. A running run whose worker has no row, or that names none, is
-- nobody's.
ALTER TABLE runs ADD COLUMN worker text;

-- +goose Down

ALTER TABLE runs DROP COLUMN worker;
DROP TABLE leases;
DROP TABLE workers;
ALTER TABLE outbox DROP COLUMN retry_at;
DROP INDEX runs_by_key;
ALTER TABLE runs DROP COLUMN failed;
