ALTER TABLE runs ADD COLUMN alert_due INTEGER NOT NULL DEFAULT 0 CHECK (alert_due IN (0, 1)); -- whether an alert about it still has to be sent

-- What each path answered. An address for the webhook is in secrets, under "webhook".
-- Failures stay until the path accepts an alert again.
CREATE TABLE alert_deliveries (
  path TEXT NOT NULL CHECK (path IN ('email', 'webhook')),
  run INTEGER REFERENCES runs (id), -- NULL for a test alert
  at INTEGER NOT NULL, -- Unix seconds
  problem TEXT, -- NULL if it was accepted
  UNIQUE (path, run)
) STRICT;
