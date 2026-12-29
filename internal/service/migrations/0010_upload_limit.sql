-- One limit for the whole install. Without a row, uploads are not limited.
CREATE TABLE upload_limit (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  mbit INTEGER NOT NULL CHECK (mbit BETWEEN 1 AND 10000) -- megabits per second
) STRICT;
