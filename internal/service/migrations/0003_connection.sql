-- How to reach AWS. The backup key is in secrets, under "backup-key".
CREATE TABLE connection (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  settings_block TEXT NOT NULL, -- as Terraform printed it, with its own version number
  tested_at INTEGER NOT NULL, -- the last test, in Unix seconds
  problem_title TEXT, -- both NULL if the last test passed
  problem_text TEXT,
  CHECK ((problem_title IS NULL) = (problem_text IS NULL))
) STRICT;

-- The limits AWS enforces, with their last known values.
CREATE TABLE limits (
  name TEXT PRIMARY KEY,
  read_at INTEGER, -- Unix seconds, NULL if never read
  failed INTEGER NOT NULL CHECK (failed IN (0, 1)) -- whether the latest read failed
) STRICT;

-- A limit can have several values, such as one for each repository.
CREATE TABLE limit_values (
  name TEXT NOT NULL REFERENCES limits (name),
  position INTEGER NOT NULL,
  value INTEGER NOT NULL,
  PRIMARY KEY (name, position)
) STRICT;
