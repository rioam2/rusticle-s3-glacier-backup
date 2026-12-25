-- The recovery kit the user has now. The repository password it holds is in secrets, under
-- "repository-password". No backup may run until confirmed_at is set.
CREATE TABLE recovery_kit (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  downloaded_at INTEGER NOT NULL, -- Unix seconds, like the other
  confirmed_at INTEGER -- when the user said that it is saved, NULL before that
) STRICT;
