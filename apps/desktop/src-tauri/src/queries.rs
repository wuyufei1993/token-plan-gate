use chrono::{DateTime, Datelike, Duration, Local, LocalResult, NaiveDate, NaiveTime, TimeZone, Timelike};
use rusqlite::{params, params_from_iter, types::Value as Sql, Connection, OptionalExtension};
use rust_decimal::Decimal;
use serde_json::{json, Value};
use std::{collections::BTreeMap, str::FromStr};

use crate::{
    config::{money, timezone, Budget, Settings},
    ledger::{as_error, decode, local_time, now, Result, Store},
};

fn local_wall(date: NaiveDate, time: NaiveTime) -> DateTime<Local> {
    let wall = date.and_time(time);
    match Local.from_local_datetime(&wall) {
        LocalResult::Single(time) => time,
        LocalResult::Ambiguous(earlier, _) => earlier,
        LocalResult::None => (1..=180)
            .find_map(|minute| {
                Local
                    .from_local_datetime(&(wall + Duration::minutes(minute)))
                    .earliest()
            })
            .unwrap_or_else(|| Local.from_utc_datetime(&wall)),
    }
}

fn date_boundary(date: &str, after: bool) -> Result<f64> {
    let mut date = NaiveDate::parse_from_str(date, "%Y-%m-%d").map_err(|_| "日期格式无效")?;
    if after {
        date = date.succ_opt().ok_or("日期结束值无效")?;
    }
    Ok(local_wall(date, NaiveTime::MIN).timestamp() as f64)
}

pub(crate) fn cycle(budget: &Budget, today: DateTime<Local>) -> (DateTime<Local>, DateTime<Local>) {
    let boundary = |shift: i32| {
        let month_index = today.year() * 12 + today.month0() as i32 + shift;
        let year = month_index.div_euclid(12);
        let month = month_index.rem_euclid(12) as u32 + 1;
        let date = (1..=budget.reset_day)
            .rev()
            .find_map(|day| NaiveDate::from_ymd_opt(year, month, day))
            .unwrap();
        local_wall(date, budget.reset_time)
    };
    let current = boundary(0);
    if today < current {
        (boundary(-1), current)
    } else {
        (current, boundary(1))
    }
}

#[derive(Default)]
struct Total {
    n: u64,
    input: u64,
    output: u64,
    cache: u64,
    yuan: Decimal,
}

impl Total {
    fn add(&mut self, yuan: Decimal, [input, output, cache]: [u64; 3]) {
        self.n += 1;
        self.yuan += yuan;
        self.input += input;
        self.output += output;
        self.cache += cache;
    }
}

fn decimal(value: &str) -> Result<Decimal> {
    Decimal::from_str(value).map_err(as_error)
}

fn credits(value: Decimal) -> Value {
    money(value * Decimal::from(100))
}

pub(crate) async fn summary(store: &Store) -> Result<Value> {
    let settings = store.settings();
    store
        .call(move |connection| read_summary(connection, &settings))
        .await
}

fn read_summary(connection: &Connection, settings: &Settings) -> Result<Value> {
    let now = Local::now();
    let (start, end) = cycle(&settings.budget, now);
    let mut statement = connection
        .prepare(
            "SELECT ts,model,status,yuan,peak,input_tokens,output_tokens,cached_tokens
         FROM requests WHERE ts >= ? AND ts < ?",
        )
        .map_err(as_error)?;
    let mut rows = statement
        .query(params![start.timestamp(), end.timestamp()])
        .map_err(as_error)?;
    let mut models: BTreeMap<String, Total> = BTreeMap::new();
    let mut days: BTreeMap<String, Total> = BTreeMap::new();
    let mut total = Total::default();
    let mut peak = Decimal::ZERO;
    let balance = settings
        .budget
        .balance_adjustment
        .as_ref()
        .filter(|balance| {
            (start.timestamp_micros()..=now.timestamp_micros()).contains(&balance.at_us)
        });
    let mut balance_spend = Decimal::ZERO;
    while let Some(row) = rows.next().map_err(as_error)? {
        let timestamp: f64 = row.get(0).map_err(as_error)?;
        let model: String = row.get(1).map_err(as_error)?;
        let status: String = row.get(2).map_err(as_error)?;
        let yuan = decimal(&row.get::<_, String>(3).map_err(as_error)?)?;
        let tokens =
            [5, 6, 7].map(|index| row.get::<_, Option<u64>>(index).ok().flatten().unwrap_or(0));
        total.add(yuan, tokens);
        if balance.is_some_and(|balance| timestamp >= balance.at_us as f64 / 1_000_000.0) {
            balance_spend += yuan;
        }
        days.entry(local_time(timestamp).format("%Y-%m-%d").to_string())
            .or_default()
            .add(yuan, tokens);
        if status == "completed" {
            models.entry(model).or_default().add(yuan, tokens);
        }
        if row
            .get::<_, Option<bool>>(4)
            .map_err(as_error)?
            .unwrap_or(false)
        {
            peak += yuan;
        }
    }
    let mut models: Vec<_> = models.into_iter().collect();
    models.sort_by(|(left_model, left), (right_model, right)| {
        right.yuan.cmp(&left.yuan).then(left_model.cmp(right_model))
    });
    let by_model: Vec<_> = models.into_iter().map(|(model, item)| json!({
        "model":model, "requests":item.n, "yuan":money(item.yuan), "credits":credits(item.yuan),
        "input_tokens":item.input, "output_tokens":item.output, "cached_tokens":item.cache
    })).collect();
    let by_day: Vec<_> = days
        .into_iter()
        .map(|(day, item)| {
            json!({
                "day":day, "requests":item.n, "yuan":money(item.yuan), "credits":credits(item.yuan)
            })
        })
        .collect();
    let (count, all): (i64, String) = connection
        .query_row("SELECT count,yuan FROM cumulative WHERE id=1", [], |row| {
            Ok((row.get(0)?, row.get(1)?))
        })
        .map_err(as_error)?;
    let all = decimal(&all)?;
    let budget = settings.budget.monthly_yuan;
    let remaining = balance.map_or(budget - total.yuan, |balance| balance.yuan - balance_spend);
    let remaining_percent = if budget.is_zero() {
        Decimal::ZERO
    } else {
        remaining / budget * Decimal::from(100)
    };
    let earliest: Option<f64> = connection
        .query_row("SELECT MIN(ts) FROM requests", [], |row| row.get(0))
        .map_err(as_error)?;
    Ok(json!({
        "now": now.to_rfc3339(),
        "cycle": {
            "start":start.to_rfc3339(), "end":end.to_rfc3339(),
            "start_ts":start.timestamp(), "end_ts":end.timestamp(),
            "reset_day":settings.budget.reset_day, "reset_time":settings.budget.reset_time.format("%H:%M:%S").to_string(),
            "timezone":timezone()
        },
        "budget_yuan":money(budget), "budget_credits":credits(budget),
        "consumed_yuan":money(total.yuan), "consumed_credits":credits(total.yuan),
        "remaining_yuan":money(remaining), "remaining_credits":credits(remaining),
        "remaining_percent":money(remaining_percent), "request_count":total.n,
        "peak_yuan":money(peak), "peak_credits":credits(peak),
        "offpeak_yuan":money(total.yuan - peak), "offpeak_credits":credits(total.yuan - peak),
        "by_model":by_model, "by_day":by_day,
        "oldest_request_time":earliest.map(|ts| local_time(ts).format("%Y-%m-%d %H:%M:%S").to_string()),
        "all_time":{"request_count":count, "consumed_yuan":money(all), "consumed_credits":credits(all)},
        "gateway":{
            "upstream_base_url":settings.gateway.base_url, "upstream_api_key_set":!settings.gateway.upstream_key.is_empty(),
            "pricing_models":settings.pricing["models"].as_object().map(|models| models.len()).unwrap_or(0),
            "server_time":now.timestamp()
        }
    }))
}

pub(crate) async fn trends(store: &Store) -> Result<Value> {
    store.call(|connection| read_trends(connection, now())).await
}

fn read_trends(connection: &Connection, now: f64) -> Result<Value> {
    const BIN_SECONDS: f64 = 300.0;
    const BINS_PER_HOUR: usize = 12;

    let local_now = local_time(now);
    let today = local_now.date_naive();
    let midnight = local_wall(today, NaiveTime::MIN).timestamp() as f64;
    let hour_start = local_now.timestamp() - i64::from(local_now.minute() * 60 + local_now.second());
    let oldest = (hour_start - 24 * 3600) as f64;
    let elapsed_bins = ((now - oldest) / BIN_SECONDS).ceil() as usize;

    let mut statement = connection.prepare(
        "SELECT ts,yuan,status,input_tokens,output_tokens,cached_tokens FROM requests WHERE ts >= ? AND ts < ?",
    ).map_err(as_error)?;
    let mut rows = statement.query(params![oldest.min(midnight), now]).map_err(as_error)?;
    let mut bins = [[0_u64; 3]; 25 * BINS_PER_HOUR];
    let mut total = Total::default();
    let mut succeeded = 0_u64;
    while let Some(row) = rows.next().map_err(as_error)? {
        let timestamp: f64 = row.get(0).map_err(as_error)?;
        let [input, output, cache] = [3, 4, 5].map(|index| row.get::<_, Option<u64>>(index).ok().flatten().unwrap_or(0));
        if timestamp >= midnight {
            total.add(decimal(&row.get::<_, String>(1).map_err(as_error)?)?, [input, output, cache]);
            succeeded += u64::from(row.get::<_, String>(2).map_err(as_error)? == "completed");
        }
        if timestamp >= oldest {
            let index = ((timestamp - oldest) / BIN_SECONDS) as usize;
            let bucket = &mut bins[index];
            bucket[0] += input;
            bucket[1] += output;
            bucket[2] += cache.min(input);
        }
    }

    let points = |hours: usize, bin_width: usize| -> Vec<Value> {
        let end = elapsed_bins.div_ceil(bin_width) * bin_width;
        let first = end - hours * BINS_PER_HOUR;
        bins[first..end].chunks_exact(bin_width).enumerate().map(|(index, bucket)| {
            let [input, output, cached] = bucket.iter().fold([0_u64; 3], |sum, current| {
                [sum[0] + current[0], sum[1] + current[1], sum[2] + current[2]]
            });
            let start = oldest + (first + index * bin_width) as f64 * BIN_SECONDS;
            let end = start + bin_width as f64 * BIN_SECONDS;
            json!({
                "ts":start, "end_ts":end, "input":input, "output":output, "cached":cached,
                "start_time":local_time(start).format("%m-%d %H:%M").to_string(),
                "end_time":local_time(end).format("%m-%d %H:%M").to_string(),
                "cache_hit_rate":if input == 0 {0.0} else {100.0 * cached as f64 / input as f64}
            })
        }).collect()
    };
    Ok(json!({
        "timezone":timezone(),
        "today":{"date":today.to_string(), "yuan":money(total.yuan), "requests":total.n, "succeeded":succeeded},
        "hours":points(24, BINS_PER_HOUR),
        "windows":{"6":points(6, BINS_PER_HOUR / 2), "1":points(1, 1)}
    }))
}

#[cfg(test)]
mod trend_tests {
    use super::*;

    #[test]
    fn trends_align_buckets_to_local_time_and_include_current_usage() {
        let db = Connection::open_in_memory().unwrap();
        db.execute_batch(
            "CREATE TABLE requests (ts REAL, yuan TEXT, status TEXT, input_tokens INTEGER,
                                    output_tokens INTEGER, cached_tokens INTEGER);",
        ).unwrap();
        let today = NaiveDate::from_ymd_opt(2026, 12, 7).unwrap();
        let seconds = |hour, minute, second| {
            local_wall(today, NaiveTime::from_hms_opt(hour, minute, second).unwrap()).timestamp() as f64
        };
        for (minute, second, input) in [(0, 0, 1), (29, 59, 2), (30, 0, 4), (55, 0, 8), (59, 16, 16)] {
            db.execute(
                "INSERT INTO requests VALUES (?, '0', 'completed', ?, 0, 0)",
                params![seconds(13, minute, second), input],
            ).unwrap();
        }

        let response = read_trends(&db, seconds(13, 59, 15)).unwrap();
        for (series, count, step, start, input) in [
            (&response["hours"], 24, 3600, "12-07 13:00", 15),
            (&response["windows"]["6"], 12, 1800, "12-07 13:30", 12),
            (&response["windows"]["1"], 12, 300, "12-07 13:55", 8),
        ] {
            let points = series.as_array().unwrap();
            assert_eq!(points.len(), count);
            for point in points {
                assert_eq!(point["end_ts"].as_f64().unwrap() - point["ts"].as_f64().unwrap(), f64::from(step));
            }
            let last = points.last().unwrap();
            assert_eq!(last["start_time"], start);
            assert_eq!(last["end_time"], "12-07 14:00");
            assert_eq!(last["input"], input);
        }
        assert_eq!(response["windows"]["6"][10]["input"], 3);
        assert_eq!(response["today"]["requests"], 4);
    }
}

pub(crate) async fn requests(store: &Store, query: BTreeMap<String, String>) -> Result<Value> {
    store.call(move |connection| {
        let get = |field: &str| query.get(field).map(String::as_str).unwrap_or_default();
        let integer = |field: &str, default: i64| -> Result<i64> {
            if get(field).is_empty() {Ok(default)} else {get(field).parse().map_err(|_| format!("{field} 参数无效"))}
        };
        let limit = integer("limit", 50)?.clamp(1, 200) as usize;
        let offset = integer("offset", 0)?.max(0);
        let mut where_sql = vec![];
        let mut values = Vec::new();
        match get("outcome") {
            "" => {}
            "success" => where_sql.push("status = 'completed'"),
            "failure" => where_sql.push("status != 'completed'"),
            _ => return Err("结果筛选参数无效".into()),
        }
        let start = query.get("start_date").filter(|value| !value.is_empty()).map(|date| date_boundary(date, false)).transpose()?;
        let end = query.get("end_date").filter(|value| !value.is_empty()).map(|date| date_boundary(date, true)).transpose()?;
        if let (Some(start), Some(end)) = (start, end) {
            if start >= end {
                return Err("开始日期不能晚于结束日期".into());
            }
        }
        if let Some(start) = start {
            where_sql.push("ts >= ?");
            values.push(Sql::Real(start));
        }
        if let Some(end) = end {
            where_sql.push("ts < ?");
            values.push(Sql::Real(end));
        }
        for (field, fragment) in [("model", "model = ?"), ("client_ip", "client_ip = ?")] {
            if !get(field).is_empty() {
                where_sql.push(fragment);
                values.push(Sql::Text(get(field).to_owned()));
            }
        }
        match get("type") {
            "" => {}
            "normal" => where_sql.push("stream = 0"),
            "stream" => where_sql.push("stream = 1"),
            _ => return Err("请求类型参数无效".into()),
        }
        if !get("cursor").is_empty() {
            let (timestamp, id) = get("cursor").split_once(':').ok_or("分页游标无效")?;
            let ts = timestamp.parse::<f64>().ok().filter(|value| value.is_finite()).ok_or("分页游标无效")?;
            let id = id.parse::<i64>().ok().filter(|value| *value > 0).ok_or("分页游标无效")?;
            where_sql.push("(ts,id) < (?,?)");
            values.extend([Sql::Real(ts), Sql::Integer(id)]);
        }
        let filtered = !where_sql.is_empty();
        let condition = if filtered {format!("WHERE {}",where_sql.join(" AND "))} else {String::new()};
        let mut statement = connection.prepare(&format!(
            "SELECT summary,ts,id FROM requests {condition} ORDER BY ts DESC,id DESC LIMIT ? OFFSET ?",
        )).map_err(as_error)?;
        values.push(Sql::Integer((limit + usize::from(filtered)) as i64));
        values.push(Sql::Integer(if filtered {0} else {offset}));
        let mut rows = statement.query(params_from_iter(values)).map_err(as_error)?;
        let mut cursor = None;
        let mut has_more = false;
        let mut items = Vec::with_capacity(limit);
        while let Some(row) = rows.next().map_err(as_error)? {
            if items.len() == limit {
                has_more = true;
                break;
            }
            let raw: String = row.get(0).map_err(as_error)?;
            let ts: f64 = row.get(1).map_err(as_error)?;
            let id: i64 = row.get(2).map_err(as_error)?;
            cursor = Some(format!("{ts}:{id}"));
            items.push(request_item(&raw)?);
        }
        let mut result = json!({"items":items,"timezone":timezone()});
        if filtered {
            result["next_cursor"] = if has_more { json!(cursor) } else { Value::Null };
        } else {
            result["total"] = json!(connection.query_row("SELECT COUNT(*) FROM requests",[],|row| row.get::<_, i64>(0)).map_err(as_error)?);
        }
        if get("include_filters") == "1" {
            let filter = |sql| -> Result<Vec<String>> {
                connection.prepare(sql).map_err(as_error)?.query_map([], |row| row.get::<_, String>(0))
                    .map_err(as_error)?.collect::<rusqlite::Result<Vec<_>>>().map_err(as_error)
            };
            result["filters"] = json!({
                "models":filter("SELECT DISTINCT model FROM requests WHERE model<>'' ORDER BY model")?,
                "client_ips":filter("SELECT DISTINCT client_ip FROM requests WHERE client_ip<>'' ORDER BY client_ip")?
            });
        }
        Ok(result)
    }).await
}

fn request_item(raw: &str) -> Result<Value> {
    let mut item: Value = serde_json::from_str(raw).map_err(as_error)?;
    if let Some(timestamp) = item["ts"].as_f64() {
        item["time"] = json!(local_time(timestamp)
            .format("%Y-%m-%d %H:%M:%S")
            .to_string());
    }
    Ok(item)
}

pub(crate) async fn request(store: &Store, id: String) -> Result<Option<Value>> {
    store
        .call(move |connection| {
            let row: Option<(String, Option<Vec<u8>>)> = connection.query_row(
            "SELECT summary,payload FROM requests LEFT JOIN details USING(id) WHERE request_id=?",
            [id], |row| Ok((row.get(0)?, row.get(1)?)),
        ).optional().map_err(as_error)?;
            let Some((summary, payload)) = row else {
                return Ok(None);
            };
            let mut item = request_item(&summary)?;
            let detail = payload
                .as_deref()
                .map(decode)
                .transpose()?
                .unwrap_or(Value::Null);
            item["request"] = detail["request"].clone();
            item["response"] = detail["response"].clone();
            Ok(Some(item))
        })
        .await
}
