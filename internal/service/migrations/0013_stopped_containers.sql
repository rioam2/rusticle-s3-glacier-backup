-- How Rusticle reaches Docker. Without a row, it has no access, and no plan can stop containers.
CREATE TABLE docker (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  endpoint TEXT NOT NULL -- such as tcp://socket-proxy:2375
) STRICT;

-- The containers that a plan stops during its backups. An updated container gets a new ID, but keeps its name.
CREATE TABLE plan_containers (
  plan INTEGER NOT NULL REFERENCES plans (id),
  name TEXT NOT NULL,
  PRIMARY KEY (plan, name)
) STRICT;

-- Whether such a plan runs late if another backup runs at its time, instead of skipping to its next one.
ALTER TABLE plans ADD COLUMN run_late INTEGER NOT NULL DEFAULT 0 CHECK (run_late IN (0, 1));

-- Unix seconds, when Rusticle wanted the backup to start. NULL if the user started it, so it is never too late.
ALTER TABLE queue ADD COLUMN due_at INTEGER;

-- A later plan may get the same ID.
CREATE TRIGGER deleted_plans_stop_no_containers AFTER DELETE ON plans
BEGIN
  DELETE FROM plan_containers WHERE plan = OLD.id;
END;

-- What a run stops, saved before it stops the first one. They stop in the order of their positions and start in
-- reverse. Until started_at or problem is set, a container may still be stopped.
CREATE TABLE stopped_containers (
  run INTEGER NOT NULL REFERENCES runs (id),
  position INTEGER NOT NULL,
  container TEXT NOT NULL, -- Docker's ID
  name TEXT NOT NULL,
  network_of INTEGER, -- the position of the one whose network it shares, without which it can't start. NULL if it is not in this list
  stopped_at INTEGER NOT NULL, -- Unix seconds, just before the first one was stopped
  started_at INTEGER, -- Unix seconds, when Docker said that it runs again
  problem TEXT, -- why it did not start again
  PRIMARY KEY (run, position)
) STRICT;
