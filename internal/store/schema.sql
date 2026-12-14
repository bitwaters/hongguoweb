BEGIN IMMEDIATE;

-- 单行元数据，仅保存密钥摘要，原始密钥保存在独立文件
CREATE TABLE app_meta (
  singleton INTEGER PRIMARY KEY CHECK (singleton = 1),
  device_key_sha256 BLOB NOT NULL
    CHECK (typeof(device_key_sha256) = 'blob' AND length(device_key_sha256) = 32)
);
INSERT INTO app_meta(singleton, device_key_sha256) VALUES (1, :device_key_sha256);

-- 1. 本地沉淀剧库（供搜索补全、封面缓存与历史复用）
CREATE TABLE series_cache (
  id INTEGER PRIMARY KEY,
  series_id TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  cover_url TEXT,
  intro TEXT,
  tags TEXT,
  episode_count INTEGER,
  updated_at INTEGER
);

-- FTS5 中文三元组索引，使用稳定的剧库整数主键
CREATE VIRTUAL TABLE series_fts USING fts5(
  series_id UNINDEXED,
  title,
  intro,
  tags,
  tokenize='trigram'
);

CREATE TRIGGER series_cache_fts_insert AFTER INSERT ON series_cache BEGIN
  INSERT INTO series_fts(rowid, series_id, title, intro, tags)
    VALUES (new.id, new.series_id, new.title, new.intro, new.tags);
END;

CREATE TRIGGER series_cache_fts_update AFTER UPDATE ON series_cache BEGIN
  DELETE FROM series_fts WHERE rowid = old.id;
  INSERT INTO series_fts(rowid, series_id, title, intro, tags)
    VALUES (new.id, new.series_id, new.title, new.intro, new.tags);
END;

CREATE TRIGGER series_cache_fts_delete AFTER DELETE ON series_cache BEGIN
  DELETE FROM series_fts WHERE rowid = old.id;
END;

-- 2. 设备观看历史（每 5 秒节流上报，打开即续播）
CREATE TABLE watch_history (
  device_id TEXT NOT NULL,
  series_id TEXT NOT NULL,
  series_title TEXT,
  cover_url TEXT,
  episode_id TEXT,
  episode_no INTEGER,
  position_sec REAL,
  duration_sec REAL,
  updated_at INTEGER,
  active_session_id TEXT,
  active_episode_id TEXT,
  last_progress_seq INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (device_id, series_id)
);
CREATE INDEX idx_history_device_time ON watch_history(device_id, updated_at DESC);

-- 3. 设备收藏/追更
CREATE TABLE favorites (
  device_id TEXT NOT NULL,
  series_id TEXT NOT NULL,
  series_title TEXT,
  cover_url TEXT,
  latest_episode_no INTEGER,
  created_at INTEGER,
  PRIMARY KEY (device_id, series_id)
);
CREATE INDEX idx_fav_device_time ON favorites(device_id, created_at DESC);

PRAGMA user_version=1;
COMMIT;
