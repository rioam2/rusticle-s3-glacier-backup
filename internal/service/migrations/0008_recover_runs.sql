-- When the plan was last saved, in Unix seconds. Its schedule names no missed backups before that. For older
-- plans, nobody knows, so the last run stands in for it.
ALTER TABLE plans ADD COLUMN saved_at INTEGER NOT NULL DEFAULT 0;
UPDATE plans SET saved_at = coalesce((SELECT coalesce(ended_at, started_at) FROM runs WHERE plan = plans.id ORDER BY id DESC LIMIT 1), unixepoch());

ALTER TABLE runs ADD COLUMN retry INTEGER NOT NULL DEFAULT 0 CHECK (retry >= 0); -- 0 is the first try
ALTER TABLE runs ADD COLUMN retry_at INTEGER CHECK (retry_at IS NULL OR result = 'failed'); -- Unix seconds, while the failed run waits to be tried again
-- The next run of a plan is the retry, whatever started it, so only one can wait.
CREATE UNIQUE INDEX one_retry_at_a_time ON runs (plan) WHERE retry_at IS NOT NULL;
CREATE INDEX due_alerts ON runs (id) WHERE alert_due = 1;

-- Without a retry, the failure is final and its alert is due. A later plan may get the same ID.
CREATE TRIGGER deleted_plans_are_not_retried AFTER DELETE ON plans
BEGIN
  UPDATE runs SET retry_at = NULL, alert_due = 1 WHERE plan = OLD.id AND retry_at IS NOT NULL;
END;
