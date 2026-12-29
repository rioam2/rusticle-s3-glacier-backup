ALTER TABLE runs ADD COLUMN alert_due INTEGER NOT NULL DEFAULT 0 CHECK (alert_due IN (0, 1)); -- whether an alert about it still has to be sent

-- What each channel answered. The webhook's address is in secrets, under "webhook".
-- Failures stay until the channel accepts an alert again.
CREATE TABLE alert_deliveries (
  channel TEXT NOT NULL CHECK (channel IN ('email', 'webhook')),
  run INTEGER REFERENCES runs (id), -- NULL for a test alert
  at INTEGER NOT NULL, -- Unix seconds
  problem TEXT, -- NULL if it was accepted
  UNIQUE (channel, run)
) STRICT;
