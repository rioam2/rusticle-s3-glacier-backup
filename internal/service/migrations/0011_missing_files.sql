-- Whether the user let this one run go on although a folder is empty.
ALTER TABLE queue ADD COLUMN allow_empty INTEGER NOT NULL DEFAULT 0 CHECK (allow_empty IN (0, 1));
ALTER TABLE runs ADD COLUMN found_empty INTEGER NOT NULL DEFAULT 0 CHECK (found_empty IN (0, 1)); -- whether it failed because a folder was empty

-- A snapshot passes unless much less is in it than in the plan's last one that passed. Those from before this
-- pass, so that the first backup after the upgrade is compared too.
ALTER TABLE runs ADD COLUMN size INTEGER; -- bytes of the files in the snapshot, NULL if unknown
ALTER TABLE runs ADD COLUMN dropped INTEGER NOT NULL DEFAULT 0 CHECK (dropped IN (0, 1)); -- whether much less is in it
ALTER TABLE runs ADD COLUMN drop_confirmed_at INTEGER CHECK (drop_confirmed_at IS NULL OR dropped = 1); -- Unix seconds. It passes from then on
