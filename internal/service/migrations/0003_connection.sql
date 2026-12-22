-- How to reach AWS. The backup key is in secrets, under "backup-key".
CREATE TABLE connection (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  settings_block TEXT NOT NULL,
  last_test TEXT NOT NULL -- JSON, see lastTest in connection.go
) STRICT;
