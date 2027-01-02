-- How many hours the plan's containers may stay stopped. Then they start again, although the backup goes on.
ALTER TABLE plans ADD COLUMN stop_hours INTEGER NOT NULL DEFAULT 2 CHECK (stop_hours > 0);

-- Whether containers had to start again before the backup had finished, so that its files may not fit together.
ALTER TABLE runs ADD COLUMN started_early INTEGER NOT NULL DEFAULT 0 CHECK (started_early IN (0, 1));

-- Until now, containers stayed down if Rusticle was killed during a backup, and the user had to start them. Whether they
-- did isn't known, so nothing starts these now. A run that still counts as running was cut off just before the upgrade.
UPDATE stopped_containers SET problem = 'An earlier version of Rusticle was killed before it started this one again. It may run by now.'
WHERE started_at IS NULL AND problem IS NULL AND run IN (SELECT id FROM runs WHERE result <> 'running');
