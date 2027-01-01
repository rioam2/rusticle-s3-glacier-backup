-- Since when the plan's schedule applies, in Unix seconds: when it was created or enabled, or when its schedule
-- changed. For older plans, nobody knows, so the last time they were saved stands in for it.
ALTER TABLE plans ADD COLUMN scheduled_at INTEGER NOT NULL DEFAULT 0;
UPDATE plans SET scheduled_at = saved_at;

-- Which channels know of a problem that goes on, so that they are told only once, also after a restart. The rows
-- go when the problem is over.
CREATE TABLE told (
  event TEXT NOT NULL, -- as in the webhook's JSON
  plan INTEGER NOT NULL, -- 0 if it is about the whole install
  channel TEXT NOT NULL CHECK (channel IN ('email', 'webhook')),
  PRIMARY KEY (event, plan, channel)
) STRICT;
