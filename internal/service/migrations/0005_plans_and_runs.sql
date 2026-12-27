CREATE TABLE plans (
  id INTEGER PRIMARY KEY,
  label TEXT NOT NULL UNIQUE, -- on every snapshot of the plan, and never changes
  name TEXT NOT NULL,
  folders TEXT NOT NULL, -- JSON array of paths
  exclusions TEXT NOT NULL, -- JSON array of gitignore patterns
  storage_class TEXT NOT NULL CHECK (storage_class IN ('GLACIER_IR', 'GLACIER', 'DEEP_ARCHIVE'))
) STRICT;

CREATE TABLE runs (
  id INTEGER PRIMARY KEY,
  plan INTEGER NOT NULL REFERENCES plans (id),
  -- The plan's settings when the run started.
  name TEXT NOT NULL,
  folders TEXT NOT NULL,
  exclusions TEXT NOT NULL,
  storage_class TEXT NOT NULL CHECK (storage_class IN ('GLACIER_IR', 'GLACIER', 'DEEP_ARCHIVE')),
  started_at INTEGER NOT NULL, -- Unix seconds
  ended_at INTEGER, -- NULL while running, and if Rusticle stopped during the run
  result TEXT NOT NULL CHECK (result IN ('running', 'succeeded', 'succeededWithWarnings', 'failed', 'interrupted')),
  problem_title TEXT, -- both NULL if there is nothing to say
  problem_text TEXT,
  snapshot TEXT, -- the ID, once it was found in the repository
  files INTEGER NOT NULL DEFAULT 0, -- in the snapshot
  changed INTEGER NOT NULL DEFAULT 0, -- new files and changed ones
  added INTEGER NOT NULL DEFAULT 0, -- bytes added to the repository
  unread INTEGER NOT NULL DEFAULT 0, -- files and folders that could not be read, also those not listed
  output TEXT NOT NULL DEFAULT '', -- the end of what rustic said, if the run failed or left out files that it did not name
  CHECK ((problem_title IS NULL) = (problem_text IS NULL)),
  -- A run without a snapshot in the repository can't count as a success.
  CHECK ((snapshot IS NOT NULL) = (result IN ('succeeded', 'succeededWithWarnings')))
) STRICT;
-- rustic has no locks, so nothing else keeps two runs apart.
CREATE UNIQUE INDEX one_run_at_a_time ON runs (result) WHERE result = 'running';
CREATE INDEX runs_of_plan ON runs (plan, id);

CREATE TABLE unread_files (
  run INTEGER NOT NULL REFERENCES runs (id),
  position INTEGER NOT NULL,
  path TEXT NOT NULL,
  reason TEXT NOT NULL,
  PRIMARY KEY (run, position)
) STRICT;
