-- 0001_init.sql · LookSaver 初始结构
-- 说明：时间为 Unix 秒（INTEGER），与 SQLite / PostgreSQL 双兼容。

CREATE TABLE IF NOT EXISTS users (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  username      TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role          TEXT NOT NULL DEFAULT 'user',
  status        TEXT NOT NULL DEFAULT 'active',
  quota_json    TEXT NOT NULL DEFAULT '{}',
  created_at    INTEGER NOT NULL,
  last_login_at INTEGER
);

CREATE TABLE IF NOT EXISTS invites (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  code       TEXT NOT NULL UNIQUE,
  created_by INTEGER NOT NULL,
  used_by    INTEGER,
  expires_at INTEGER,
  created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS refresh_tokens (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER NOT NULL,
  token_hash TEXT NOT NULL UNIQUE,
  ua         TEXT,
  expires_at INTEGER NOT NULL,
  revoked    INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_rt_user ON refresh_tokens(user_id, revoked);

CREATE TABLE IF NOT EXISTS books (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  title        TEXT NOT NULL,
  title_norm   TEXT NOT NULL,
  author       TEXT NOT NULL DEFAULT '',
  author_norm  TEXT NOT NULL DEFAULT '',
  fingerprint  TEXT NOT NULL,
  cover        TEXT,
  intro        TEXT,
  status       TEXT,
  word_count   INTEGER,
  isbn         TEXT,
  rating       REAL,
  created_at   INTEGER NOT NULL,
  updated_at   INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_book_fp ON books(fingerprint);
CREATE INDEX IF NOT EXISTS idx_book_title ON books(title_norm);
CREATE INDEX IF NOT EXISTS idx_book_author ON books(author_norm);

CREATE TABLE IF NOT EXISTS sources (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  type          TEXT NOT NULL,
  name          TEXT NOT NULL,
  config        TEXT NOT NULL,
  group_name    TEXT NOT NULL DEFAULT 'direct',
  enabled       INTEGER NOT NULL DEFAULT 1,
  weight        REAL NOT NULL DEFAULT 1.0,
  health_score  REAL NOT NULL DEFAULT 1.0,
  last_probe_at INTEGER,
  created_at    INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_source_name ON sources(type, name);

CREATE TABLE IF NOT EXISTS book_sources (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  book_id        INTEGER NOT NULL,
  source_id      INTEGER NOT NULL,
  source_book_id TEXT,
  url            TEXT NOT NULL,
  latest_chapter TEXT,
  chapter_count  INTEGER DEFAULT 0,
  readable       INTEGER NOT NULL DEFAULT 1,
  updated_at     INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_bs_uniq ON book_sources(source_id, url);
CREATE INDEX IF NOT EXISTS idx_bs_book ON book_sources(book_id);

CREATE TABLE IF NOT EXISTS chapters (
  id             INTEGER PRIMARY KEY AUTOINCREMENT,
  book_source_id INTEGER NOT NULL,
  idx            INTEGER NOT NULL,
  title          TEXT NOT NULL,
  url            TEXT NOT NULL,
  volume         TEXT,
  word_count     INTEGER,
  fetched        INTEGER NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_ch_uniq ON chapters(book_source_id, idx);

CREATE TABLE IF NOT EXISTS chapter_contents (
  book_source_id INTEGER NOT NULL,
  idx            INTEGER NOT NULL,
  content        TEXT NOT NULL,
  checksum       TEXT,
  fetched_at     INTEGER NOT NULL,
  PRIMARY KEY (book_source_id, idx)
);

CREATE TABLE IF NOT EXISTS resources (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  book_id      INTEGER NOT NULL,
  source_id    INTEGER,
  kind         TEXT NOT NULL,
  format       TEXT,
  size         INTEGER,
  drive_type   TEXT,
  share_url    TEXT,
  passcode     TEXT,
  file_name    TEXT,
  valid        INTEGER NOT NULL DEFAULT 1,
  checked_at   INTEGER,
  published_at INTEGER
);
CREATE INDEX IF NOT EXISTS idx_res_book ON resources(book_id, kind);
CREATE INDEX IF NOT EXISTS idx_res_valid ON resources(valid, checked_at);

CREATE TABLE IF NOT EXISTS files (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  book_id       INTEGER,
  owner_user_id INTEGER,
  path          TEXT NOT NULL,
  format        TEXT NOT NULL,
  size          INTEGER,
  hash          TEXT,
  origin        TEXT,
  created_at    INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_files_owner ON files(owner_user_id, created_at);

CREATE TABLE IF NOT EXISTS drive_accounts (
  id            INTEGER PRIMARY KEY AUTOINCREMENT,
  owner_user_id INTEGER NOT NULL,
  drive_type    TEXT NOT NULL,
  nickname      TEXT,
  cookie_enc    BLOB NOT NULL,
  quota_used    INTEGER,
  quota_total   INTEGER,
  expires_at    INTEGER,
  is_shared     INTEGER NOT NULL DEFAULT 0,
  status        TEXT NOT NULL DEFAULT 'ok'
);
CREATE INDEX IF NOT EXISTS idx_da_owner ON drive_accounts(owner_user_id, drive_type);

CREATE TABLE IF NOT EXISTS jobs (
  id           INTEGER PRIMARY KEY AUTOINCREMENT,
  type         TEXT NOT NULL,
  user_id      INTEGER,
  payload      TEXT NOT NULL,
  status       TEXT NOT NULL DEFAULT 'queued',
  progress     INTEGER NOT NULL DEFAULT 0,
  attempts     INTEGER NOT NULL DEFAULT 0,
  max_attempts INTEGER NOT NULL DEFAULT 3,
  next_run_at  INTEGER NOT NULL,
  locked_by    TEXT,
  locked_at    INTEGER,
  error_code   TEXT,
  error_msg    TEXT,
  created_at   INTEGER NOT NULL,
  finished_at  INTEGER
);
CREATE INDEX IF NOT EXISTS idx_jobs_pick ON jobs(status, next_run_at);
CREATE INDEX IF NOT EXISTS idx_jobs_user ON jobs(user_id, created_at);

CREATE TABLE IF NOT EXISTS shelves (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id    INTEGER NOT NULL,
  book_id    INTEGER NOT NULL,
  group_name TEXT DEFAULT 'default',
  status     TEXT DEFAULT 'reading',
  added_at   INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_shelf_uniq ON shelves(user_id, book_id);

CREATE TABLE IF NOT EXISTS read_progress (
  user_id        INTEGER NOT NULL,
  book_id        INTEGER NOT NULL,
  book_source_id INTEGER,
  chapter_idx    INTEGER NOT NULL DEFAULT 0,
  scroll_pct     REAL NOT NULL DEFAULT 0,
  updated_at     INTEGER NOT NULL,
  PRIMARY KEY (user_id, book_id)
);

CREATE TABLE IF NOT EXISTS bookmarks (
  id          INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id     INTEGER NOT NULL,
  book_id     INTEGER NOT NULL,
  chapter_idx INTEGER NOT NULL,
  offset_pct  REAL,
  note        TEXT,
  created_at  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS probe_logs (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  source_id  INTEGER NOT NULL,
  stage      TEXT NOT NULL,
  ok         INTEGER NOT NULL,
  latency_ms INTEGER,
  error_code TEXT,
  created_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_probe ON probe_logs(source_id, created_at);

CREATE TABLE IF NOT EXISTS settings (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
