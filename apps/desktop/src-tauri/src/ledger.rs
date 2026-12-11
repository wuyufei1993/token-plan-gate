use chrono::{DateTime, Local, TimeZone};
use flate2::{read::ZlibDecoder, write::ZlibEncoder, Compression};
use rusqlite::{params, Connection, OptionalExtension, Transaction};
use rust_decimal::Decimal;
use serde_json::{json, Value};
use std::{
    io::{Read, Write},
    path::Path,
    sync::{mpsc, Arc, RwLock},
};
use tokio::sync::oneshot;

use crate::{
    config::{money, Settings},
    pricing, secrets,
};

pub(crate) type Result<T> = std::result::Result<T, String>;
type Job = Box<dyn FnOnce(&mut Connection) + Send>;

#[derive(Clone)]
pub(crate) struct Store {
    jobs: mpsc::Sender<Job>,
    settings: Arc<RwLock<Settings>>,
}

const SCHEMA: &str = "
CREATE TABLE IF NOT EXISTS settings (id INTEGER PRIMARY KEY CHECK(id = 1), document TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS requests (
    id INTEGER PRIMARY KEY, request_id TEXT NOT NULL UNIQUE,
    ts REAL NOT NULL, model TEXT NOT NULL, status TEXT NOT NULL, stream INTEGER NOT NULL,
    client_ip TEXT NOT NULL, summary TEXT NOT NULL,
    yuan TEXT NOT NULL, peak INTEGER,
    input_tokens INTEGER, output_tokens INTEGER, cached_tokens INTEGER
);
CREATE INDEX IF NOT EXISTS req_time ON requests (ts DESC, id DESC);
CREATE INDEX IF NOT EXISTS req_status ON requests (status, ts DESC, id DESC);
CREATE INDEX IF NOT EXISTS req_model ON requests (model, ts DESC, id DESC);
CREATE INDEX IF NOT EXISTS req_ip ON requests (client_ip, ts DESC, id DESC);
CREATE TABLE IF NOT EXISTS details (
    id INTEGER PRIMARY KEY REFERENCES requests(id) ON DELETE CASCADE,
    payload BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS cumulative (
    id INTEGER PRIMARY KEY CHECK(id = 1), count INTEGER NOT NULL, yuan TEXT NOT NULL
);
INSERT OR IGNORE INTO cumulative VALUES(1, 0, '0');";

impl Store {
    pub(crate) fn open(path: &Path) -> Result<Self> {
        let mut connection = Connection::open(path).map_err(as_error)?;
        connection.execute_batch("PRAGMA auto_vacuum=INCREMENTAL; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA busy_timeout=5000;")
            .map_err(as_error)?;
        connection.execute_batch(SCHEMA).map_err(as_error)?;
        let document: Option<String> = connection
            .query_row("SELECT document FROM settings WHERE id = 1", [], |row| {
                row.get(0)
            })
            .optional()
            .map_err(as_error)?;
        let settings = if let Some(document) = document {
            let mut settings: Settings = serde_json::from_str(&document).map_err(as_error)?;
            settings.pricing = pricing::normalize(settings.pricing)?;
            settings.gateway.gateway_key = secrets::unprotect(&settings.gateway.gateway_key)?;
            settings.gateway.upstream_key = secrets::unprotect(&settings.gateway.upstream_key)?;
            let mut changed = false;
            if !settings.peak_defaults_initialized {
                if pricing::add_saved_peak_defaults(&mut settings.pricing) {
                    settings.bump(&["models", "pricing"]);
                }
                settings.peak_defaults_initialized = true;
                changed = true;
            }
            // 旧默认 256 KiB 卡在多数 agent 请求的正文边界上，会把详情压成无效内容。
            // 只迁移「仍是旧默认值」的配置：用户主动改成别的数字说明有自己的取舍，不能覆盖。
            if raise_capture_default(&mut settings) {
                changed = true;
            }
            if !crate::config::valid_key(&settings.gateway.gateway_key) {
                settings.gateway.gateway_key = crate::config::new_key();
                settings.bump(&["gateway"]);
                changed = true;
            }
            if changed {
                save_settings(&connection, &settings)?;
            }
            settings
        } else {
            let settings = Settings::default();
            save_settings(&connection, &settings)?;
            settings
        };
        let (jobs, receiver) = mpsc::channel::<Job>();
        std::thread::Builder::new()
            .name("token-plan-ledger".into())
            .spawn(move || {
                for job in receiver {
                    job(&mut connection);
                }
                let _ = connection.execute_batch("PRAGMA wal_checkpoint(TRUNCATE);");
            })
            .map_err(as_error)?;
        Ok(Self {
            jobs,
            settings: Arc::new(RwLock::new(settings)),
        })
    }

    pub(crate) fn settings(&self) -> Settings {
        self.settings.read().unwrap().clone()
    }

    pub(crate) async fn call<T: Send + 'static>(
        &self,
        work: impl FnOnce(&mut Connection) -> Result<T> + Send + 'static,
    ) -> Result<T> {
        let (done, response) = oneshot::channel();
        self.jobs
            .send(Box::new(move |connection| {
                let _ = done.send(work(connection));
            }))
            .map_err(|_| "账本已关闭")?;
        response.await.map_err(|_| "账本任务已结束")?
    }

    pub(crate) async fn update(&self, next: Settings) -> Result<()> {
        let shared = self.settings.clone();
        self.call(move |connection| {
            save_settings(connection, &next)?;
            *shared.write().unwrap() = next;
            Ok(())
        })
        .await
    }

    pub(crate) async fn record(&self, mut summary: Value, mut detail: Value) -> Result<()> {
        let settings = self.settings.clone();
        self.call(move |connection| {
            let settings = settings.read().unwrap();
            let ts = summary["ts"].as_f64().unwrap_or_else(now);
            summary["ts"] = json!(ts);
            let model = summary["model"].as_str().unwrap_or_default();
            let tokens = ["input_tokens", "output_tokens", "cached_tokens"]
                .map(|field| summary[field].as_i64().unwrap_or(0).max(0));
            let charge = pricing::charge(&settings.pricing, model, local_time(ts), tokens);
            let total = charge.total();
            let has_usage = summary["usage_reported"]
                .as_bool()
                .unwrap_or(!summary["input_tokens"].is_null());
            for (field, amount) in [
                ("input", charge.input),
                ("output", charge.output),
                ("cache", charge.cache),
                ("", total),
            ] {
                let prefix = if field.is_empty() {
                    String::new()
                } else {
                    format!("{field}_")
                };
                summary[format!("{prefix}yuan")] = if has_usage {
                    money(amount)
                } else {
                    Value::Null
                };
                summary[format!("{prefix}credits")] = if has_usage {
                    money(amount * Decimal::from(100))
                } else {
                    Value::Null
                };
            }
            summary["peak"] = json!(charge.peak);
            summary["multiplier"] = money(charge.multiplier);
            summary["pricing"] = charge.terms;
            summary["time"] = json!(local_time(ts).format("%Y-%m-%d %H:%M:%S").to_string());
            sanitize(&mut detail);
            let retention = &settings.retention;
            let payload = if retention.body_days == 0
                || retention.body_max_bytes == 0
                || retention.capture_max_bytes == 0
            {
                None
            } else {
                Some(encode(&detail)?)
            };
            let transaction = connection.transaction().map_err(as_error)?;
            if insert(&transaction, &summary, total, payload)? {
                increase(&transaction, 1, total)?;
            }
            transaction.commit().map_err(as_error)
        })
        .await
    }

    pub(crate) async fn prune(&self) -> Result<()> {
        let policy = self.settings().retention;
        self.call(move |connection| {
            let ts = now();
            let transaction = connection.transaction().map_err(as_error)?;
            if policy.body_days == 0 || policy.body_max_bytes == 0 || policy.capture_max_bytes == 0 {
                transaction.execute("DELETE FROM details WHERE id IN (SELECT id FROM details LIMIT 1000)", []).map_err(as_error)?;
            } else {
                transaction.execute(
                    "DELETE FROM details WHERE id IN (SELECT details.id FROM details JOIN requests USING(id)
                        WHERE ts < ? ORDER BY ts, id LIMIT 1000)", [ts - policy.body_days as f64 * 86400.0],
                ).map_err(as_error)?;
                transaction.execute(
                    "DELETE FROM details WHERE id IN (
                       SELECT id FROM (
                         SELECT id, SUM(LENGTH(payload)) OVER (ORDER BY ts DESC, id DESC) AS kept
                         FROM details JOIN requests USING(id)
                       ) WHERE kept > ? ORDER BY kept DESC LIMIT 1000)",
                    [policy.body_max_bytes],
                ).map_err(as_error)?;
            }
            if policy.metadata_days != 0 {
                transaction.execute(
                    "DELETE FROM requests WHERE id IN (SELECT id FROM requests WHERE ts < ? ORDER BY ts, id LIMIT 1000)",
                    [ts - policy.metadata_days as f64 * 86400.0],
                ).map_err(as_error)?;
            }
            transaction.commit().map_err(as_error)?;
            connection.execute_batch("PRAGMA incremental_vacuum(64);").map_err(as_error)
        }).await
    }
}

pub(crate) fn insert(
    transaction: &Transaction<'_>,
    summary: &Value,
    total: Decimal,
    payload: Option<Vec<u8>>,
) -> Result<bool> {
    let request_id = summary["request_id"]
        .as_str()
        .filter(|id| !id.is_empty())
        .ok_or("请求 ID 为空")?;
    let inserted = transaction.execute(
        "INSERT INTO requests(request_id,ts,model,status,stream,client_ip,summary,yuan,peak,input_tokens,output_tokens,cached_tokens)
         VALUES(?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(request_id) DO NOTHING",
        params![request_id, summary["ts"].as_f64(), summary["model"].as_str().unwrap_or_default(),
            summary["status"].as_str().unwrap_or_default(), summary["stream"].as_bool().unwrap_or(false),
            summary["client_ip"].as_str().unwrap_or_default(), summary.to_string(),
            total.normalize().to_string(), summary["peak"].as_bool(), summary["input_tokens"].as_i64(),
            summary["output_tokens"].as_i64(), summary["cached_tokens"].as_i64()],
    ).map_err(as_error)?;
    if inserted != 0 {
        if let Some(payload) = payload {
            transaction
                .execute(
                    "INSERT INTO details VALUES(?,?)",
                    params![transaction.last_insert_rowid(), payload],
                )
                .map_err(as_error)?;
        }
    }
    Ok(inserted != 0)
}

pub(crate) fn increase(transaction: &Transaction<'_>, count: i64, add: Decimal) -> Result<()> {
    let amount: String = transaction
        .query_row("SELECT yuan FROM cumulative WHERE id = 1", [], |row| {
            row.get(0)
        })
        .map_err(as_error)?;
    let amount = amount.parse::<Decimal>().map_err(as_error)? + add;
    transaction
        .execute(
            "UPDATE cumulative SET count = count + ?, yuan = ? WHERE id = 1",
            params![count, amount.normalize().to_string()],
        )
        .map_err(as_error)?;
    Ok(())
}

/// 把仍是旧默认值的单次采集上限提升到新默认值，返回配置是否发生变化。
///
/// 用户主动调整过该值（包括设为 0 关闭采集）时保持不动。迁移只执行一次，
/// 之后 `capture_default_applied` 会阻止再次改写，即便用户之后又设回了旧默认值。
fn raise_capture_default(settings: &mut Settings) -> bool {
    if settings.capture_default_applied {
        return false;
    }
    if settings.retention.capture_max_bytes == crate::config::LEGACY_CAPTURE_BYTES {
        settings.retention.capture_max_bytes = crate::config::DEFAULT_CAPTURE_BYTES;
        settings.bump(&["retention"]);
    }
    settings.capture_default_applied = true;
    true
}

pub(crate) fn save_settings(connection: &Connection, settings: &Settings) -> Result<()> {
    let mut stored = settings.clone();
    stored.gateway.gateway_key = secrets::protect(&stored.gateway.gateway_key)?;
    stored.gateway.upstream_key = secrets::protect(&stored.gateway.upstream_key)?;
    let document = serde_json::to_string(&stored).map_err(as_error)?;
    connection.execute("INSERT INTO settings VALUES(1,?) ON CONFLICT(id) DO UPDATE SET document=excluded.document", [document])
        .map_err(as_error)?;
    Ok(())
}

pub(crate) fn encode(detail: &Value) -> Result<Vec<u8>> {
    let mut encoder = ZlibEncoder::new(Vec::new(), Compression::fast());
    encoder
        .write_all(detail.to_string().as_bytes())
        .map_err(as_error)?;
    encoder.finish().map_err(as_error)
}

pub(crate) fn decode(payload: &[u8]) -> Result<Value> {
    let mut decoder = ZlibDecoder::new(payload);
    let mut data = Vec::new();
    decoder.read_to_end(&mut data).map_err(as_error)?;
    let mut detail = serde_json::from_slice(&data).map_err(as_error)?;
    sanitize(&mut detail);
    Ok(detail)
}

pub(crate) fn sanitize(detail: &mut Value) {
    const HEADERS: &[&str] = &[
        "authorization",
        "proxy-authorization",
        "x-api-key",
        "api-key",
        "x-goog-api-key",
        "cookie",
        "set-cookie",
        "x-auth-token",
        "x-access-token",
        "x-authorization",
    ];
    for name in ["request", "response"] {
        let Some(headers) = detail
            .get_mut(name)
            .and_then(|part| part.get_mut("headers"))
        else {
            continue;
        };
        if let Some(pairs) = headers.as_array_mut() {
            for pair in pairs {
                if pair[0]
                    .as_str()
                    .is_some_and(|name| HEADERS.contains(&name.to_ascii_lowercase().as_str()))
                {
                    if let Some(values) = pair.as_array_mut().filter(|values| values.len() >= 2) {
                        values[1] = json!("[redacted]");
                    }
                }
            }
        } else if let Some(fields) = headers.as_object_mut() {
            for (name, value) in fields {
                if HEADERS.contains(&name.to_ascii_lowercase().as_str()) {
                    *value = json!("[redacted]");
                }
            }
        }
    }
}

pub(crate) fn now() -> f64 {
    chrono::Utc::now().timestamp_millis() as f64 / 1000.0
}

pub(crate) fn local_time(ts: f64) -> DateTime<Local> {
    Local
        .timestamp_millis_opt((ts * 1000.0).round() as i64)
        .single()
        .unwrap_or_else(|| Local.timestamp_opt(0, 0).single().unwrap())
}

pub(crate) fn as_error(value: impl std::fmt::Display) -> String {
    value.to_string()
}

#[cfg(test)]
mod tests {
    use super::raise_capture_default;
    use crate::config::{Settings, DEFAULT_CAPTURE_BYTES, LEGACY_CAPTURE_BYTES};

    fn settings_with(capture: usize, applied: bool) -> Settings {
        let mut settings = Settings::default();
        settings.retention.capture_max_bytes = capture;
        settings.capture_default_applied = applied;
        settings
    }

    #[test]
    fn legacy_capture_default_is_raised_once() {
        let mut settings = settings_with(LEGACY_CAPTURE_BYTES, false);
        assert!(raise_capture_default(&mut settings));
        assert_eq!(settings.retention.capture_max_bytes, DEFAULT_CAPTURE_BYTES);
        assert!(settings.capture_default_applied);

        // 再次启动不应重复迁移，哪怕用户把值改回旧默认。
        settings.retention.capture_max_bytes = LEGACY_CAPTURE_BYTES;
        assert!(!raise_capture_default(&mut settings));
        assert_eq!(settings.retention.capture_max_bytes, LEGACY_CAPTURE_BYTES);
    }

    #[test]
    fn custom_capture_setting_is_preserved() {
        for capture in [0, 384 * 1024, 2 * 1024 * 1024] {
            let mut settings = settings_with(capture, false);
            assert!(raise_capture_default(&mut settings));
            assert_eq!(settings.retention.capture_max_bytes, capture);
            assert!(settings.capture_default_applied);
        }
    }
}
