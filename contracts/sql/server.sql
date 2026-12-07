PRAGMA auto_vacuum = INCREMENTAL;
PRAGMA journal_mode = WAL;
PRAGMA synchronous = NORMAL;
PRAGMA busy_timeout = 5000;
CREATE TABLE IF NOT EXISTS requests (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 request_id TEXT UNIQUE NOT NULL,
 ts INTEGER NOT NULL,
 model TEXT NOT NULL,
 status TEXT NOT NULL,
 client_ip TEXT NOT NULL,
 stream INTEGER NOT NULL,
 yuan TEXT NOT NULL,
 peak INTEGER NOT NULL,
 input_tokens INTEGER,
 output_tokens INTEGER,
 cached_tokens INTEGER,
 summary BLOB NOT NULL,
 detail BLOB,
 detail_state TEXT NOT NULL DEFAULT 'not_captured'
);
CREATE INDEX IF NOT EXISTS requests_time ON requests(ts, id);
CREATE INDEX IF NOT EXISTS requests_model ON requests(model, ts, id);
CREATE INDEX IF NOT EXISTS requests_status ON requests(status, ts, id);
CREATE INDEX IF NOT EXISTS requests_ip ON requests(client_ip, ts, id);
CREATE TABLE IF NOT EXISTS totals (id INTEGER PRIMARY KEY CHECK(id=1), n INTEGER NOT NULL, yuan TEXT NOT NULL);
INSERT OR IGNORE INTO totals VALUES(1,0,'0');
