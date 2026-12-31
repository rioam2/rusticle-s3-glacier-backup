-- SQLite can't change a CHECK, so the table is made again, with 'cancelled' as a result and two more columns.
-- Triggers of other tables that name it have to go first.
DROP TRIGGER keep_running_plans;
DROP TRIGGER deleted_plans_are_not_retried;

CREATE TABLE new_runs (
  id INTEGER PRIMARY KEY,
  plan INTEGER NOT NULL REFERENCES plans (id),
  -- The plan's settings when the run started.
  name TEXT NOT NULL,
  folders TEXT NOT NULL,
  exclusions TEXT NOT NULL,
  storage_class TEXT NOT NULL CHECK (storage_class IN ('GLACIER_IR', 'GLACIER', 'DEEP_ARCHIVE')),
  queued_at INTEGER, -- Unix seconds, NULL for runs from before the queue
  started_at INTEGER NOT NULL, -- Unix seconds. The same as cancelled_at if it was cancelled while it waited
  ended_at INTEGER, -- NULL while running, and if Rusticle stopped during the run
  cancelled_at INTEGER, -- when the user cancelled it. It may still have succeeded, or be about to stop
  result TEXT NOT NULL CHECK (result IN ('running', 'succeeded', 'succeededWithWarnings', 'failed', 'cancelled', 'interrupted')),
  step INTEGER CHECK (step BETWEEN 0 AND 3), -- how far a failed or cancelled run got: starting, scanning, uploading or writing its snapshot. NULL if unknown
  problem_title TEXT, -- both NULL if there is nothing to say
  problem_text TEXT,
  snapshot TEXT, -- the ID, once it was found in the repository
  files INTEGER NOT NULL DEFAULT 0, -- in the snapshot
  changed INTEGER NOT NULL DEFAULT 0, -- new files and changed ones
  added INTEGER NOT NULL DEFAULT 0, -- bytes added to the repository
  unread INTEGER NOT NULL DEFAULT 0, -- files and folders that could not be read, also those not listed
  output TEXT NOT NULL DEFAULT '', -- the end of what rustic said, if the run failed or left out files that it did not name
  retry INTEGER NOT NULL DEFAULT 0 CHECK (retry >= 0), -- 0 is the first try
  retry_at INTEGER CHECK (retry_at IS NULL OR result = 'failed'), -- Unix seconds, while the failed run waits to be tried again
  alert_due INTEGER NOT NULL DEFAULT 0 CHECK (alert_due IN (0, 1)), -- whether an alert about it still has to be sent
  CHECK ((problem_title IS NULL) = (problem_text IS NULL)),
  -- A run without a snapshot in the repository can't count as a success.
  CHECK ((snapshot IS NOT NULL) = (result IN ('succeeded', 'succeededWithWarnings')))
) STRICT;
INSERT INTO new_runs (id, plan, name, folders, exclusions, storage_class, queued_at, started_at, ended_at, result, problem_title, problem_text, snapshot, files, changed, added, unread, output, retry, retry_at, alert_due)
  SELECT id, plan, name, folders, exclusions, storage_class, queued_at, started_at, ended_at, result, problem_title, problem_text, snapshot, files, changed, added, unread, output, retry, retry_at, alert_due FROM runs;
DROP TABLE runs;
ALTER TABLE new_runs RENAME TO runs;

-- As they were.
CREATE UNIQUE INDEX one_run_at_a_time ON runs (result) WHERE result = 'running';
CREATE INDEX runs_of_plan ON runs (plan, id);
CREATE UNIQUE INDEX one_retry_at_a_time ON runs (plan) WHERE retry_at IS NOT NULL;
CREATE INDEX due_alerts ON runs (id) WHERE alert_due = 1;
CREATE TRIGGER keep_running_plans BEFORE DELETE ON plans
WHEN EXISTS (SELECT * FROM runs WHERE plan = OLD.id AND result = 'running')
BEGIN
  SELECT RAISE(ABORT, 'a plan can''t be deleted while it is running');
END;
CREATE TRIGGER deleted_plans_are_not_retried AFTER DELETE ON plans
BEGIN
  UPDATE runs SET retry_at = NULL, alert_due = 1 WHERE plan = OLD.id AND retry_at IS NOT NULL;
END;
