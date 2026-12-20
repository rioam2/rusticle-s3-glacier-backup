-- Setup is finished once the one row exists.
CREATE TABLE admin (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  password TEXT NOT NULL -- argon2id hash with its parameters
) STRICT;

-- Values are sealed with the encryption key. See vault.go.
CREATE TABLE secrets (
  name TEXT PRIMARY KEY,
  value BLOB NOT NULL
) STRICT;
