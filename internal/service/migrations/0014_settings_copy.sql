-- What Rusticle knows about the settings copy on AWS. See settings_copy.go.
CREATE TABLE settings_copy (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  save TEXT, -- the ID of the last save that is known to have arrived. NULL before the first one
  saved_at INTEGER, -- Unix seconds
  settings TEXT, -- a hash of the settings in it, which shows whether it is behind
  etag TEXT, -- what S3 calls it. The next save may only replace this one. NULL if there is no copy
  sending TEXT, -- the ID of a save that may have arrived, noted before it is sent
  problem TEXT, -- why the latest try to save failed, NULL if it didn't
  alert_at INTEGER, -- Unix seconds. When somebody has to hear of the problem
  CHECK ((save IS NULL) = (saved_at IS NULL) AND (save IS NULL) = (settings IS NULL)),
  CHECK ((problem IS NULL) = (alert_at IS NULL))
) STRICT;
INSERT INTO settings_copy (id) VALUES (1);
