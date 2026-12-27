-- Plans made before this become nightly ones, the same as new plans.
ALTER TABLE plans ADD COLUMN schedule_day INTEGER CHECK (schedule_day BETWEEN 0 AND 6); -- 0 is Sunday, NULL is every day
ALTER TABLE plans ADD COLUMN schedule_time TEXT NOT NULL DEFAULT '02:00' CHECK (schedule_time GLOB '[0-2][0-9]:[0-5][0-9]'); -- in the container's time zone
ALTER TABLE plans ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1));

ALTER TABLE runs ADD COLUMN queued_at INTEGER; -- Unix seconds, NULL for runs from before the queue

CREATE TABLE queue (
  position INTEGER PRIMARY KEY, -- the lowest one runs next
  plan INTEGER NOT NULL UNIQUE REFERENCES plans (id), -- so a plan never waits twice
  queued_at INTEGER NOT NULL -- Unix seconds
) STRICT;

-- A later plan may get the same ID.
CREATE TRIGGER deleted_plans_leave_queue AFTER DELETE ON plans
BEGIN
  DELETE FROM queue WHERE plan = OLD.id;
END;

CREATE TRIGGER keep_running_plans BEFORE DELETE ON plans
WHEN EXISTS (SELECT * FROM runs WHERE plan = OLD.id AND result = 'running')
BEGIN
  SELECT RAISE(ABORT, 'a plan can''t be deleted while it is running');
END;
