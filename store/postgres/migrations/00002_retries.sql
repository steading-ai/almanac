-- +goose Up

-- Whether a run failed, so a later scan can tell its work was never done.
ALTER TABLE runs ADD COLUMN failed boolean NOT NULL DEFAULT false;
-- A key's last run.
CREATE INDEX runs_by_key ON runs (almanac, workflow, key, seq);

-- When a failed effect may be tried again. Null is at once.
ALTER TABLE outbox ADD COLUMN retry_at timestamptz;

-- +goose Down

ALTER TABLE outbox DROP COLUMN retry_at;
DROP INDEX runs_by_key;
ALTER TABLE runs DROP COLUMN failed;
