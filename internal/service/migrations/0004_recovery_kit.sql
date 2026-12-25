-- The recovery kit the user has now. The repository password it holds is in secrets, under
-- "repository-password". No backup may run until confirmed_at is set.
CREATE TABLE recovery_kit (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  kit TEXT NOT NULL, -- random, names the kit of the current connection once it was downloaded
  confirmed_at INTEGER -- Unix seconds, when the user said that it is saved, NULL before that
) STRICT;
