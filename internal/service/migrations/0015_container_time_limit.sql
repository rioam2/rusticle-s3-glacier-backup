-- How many hours the plan's containers may stay stopped. Then they start again, although the backup goes on.
ALTER TABLE plans ADD COLUMN stop_hours INTEGER NOT NULL DEFAULT 2 CHECK (stop_hours > 0);

-- Whether containers had to start again before the backup had finished, so that its files may not fit together.
ALTER TABLE runs ADD COLUMN started_early INTEGER NOT NULL DEFAULT 0 CHECK (started_early IN (0, 1));
