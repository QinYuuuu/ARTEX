CREATE TABLE IF NOT EXISTS exchanges (
  id           TEXT PRIMARY KEY,
  ts           INTEGER,
  host         TEXT,
  method       TEXT,
  url_template TEXT,
  url          TEXT,
  status       INTEGER,
  content_type TEXT,
  req_len      INTEGER,
  resp_len     INTEGER,
  path         TEXT
);
--bun:split
CREATE INDEX IF NOT EXISTS idx_ex_host ON exchanges(host);
--bun:split
CREATE INDEX IF NOT EXISTS idx_ex_tmpl ON exchanges(host, url_template);
--bun:split
CREATE INDEX IF NOT EXISTS idx_ex_ts   ON exchanges(ts);
--bun:split
CREATE INDEX IF NOT EXISTS idx_ex_status ON exchanges(status);
--bun:split
CREATE INDEX IF NOT EXISTS idx_ex_resp   ON exchanges(resp_len);
--bun:split
CREATE TABLE IF NOT EXISTS exchange_bodies (
  id        TEXT PRIMARY KEY,
  req_head  TEXT NOT NULL DEFAULT '',
  req_body  BLOB,
  req_blob  TEXT,
  resp_head TEXT NOT NULL DEFAULT '',
  resp_body BLOB,
  resp_blob TEXT
);
--bun:split
CREATE TABLE IF NOT EXISTS blob_refs (
  hash        TEXT NOT NULL,
  exchange_id TEXT NOT NULL,
  PRIMARY KEY (hash, exchange_id)
);
--bun:split
CREATE INDEX IF NOT EXISTS idx_blob_refs_ex ON blob_refs(exchange_id);
