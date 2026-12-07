use chrono::{DateTime, Local, NaiveTime, Timelike};
use rust_decimal::Decimal;
use serde_json::{json, Value};
use std::collections::BTreeSet;

use crate::config::{decimal, money};

const TEMPLATE: &str = include_str!("../../../../contracts/reference/pricing.json");

pub(crate) fn initial() -> Value {
    let mut initial: Value = serde_json::from_str(TEMPLATE).expect("valid price catalog");
    initial.as_object_mut().unwrap().remove("catalog");
    initial
}

pub(crate) fn add_saved_peak_defaults(pricing: &mut Value) -> bool {
    let defaults = initial();
    if decimal(&pricing["per"]) != decimal(&defaults["per"]) {
        return false;
    }
    let mut changed = false;
    for (id, rule) in pricing["models"].as_object_mut().unwrap() {
        let seed = &defaults["models"][id];
        if seed["peak_windows"].is_null()
            || !rule["peak_multiplier"].is_null()
            || !rule["offpeak_multiplier"].is_null()
            || rule["peak_windows"]
                .as_array()
                .is_some_and(|rows| !rows.is_empty())
            || rule["input_tiers"]
                .as_array()
                .is_some_and(|rows| !rows.is_empty())
            || ["input", "output", "cache_read"]
                .iter()
                .any(|field| decimal(&rule[*field]) != decimal(&seed[*field]))
        {
            continue;
        }
        for field in ["peak_windows", "peak_multiplier", "offpeak_multiplier"] {
            rule[field] = seed[field].clone();
        }
        changed = true;
    }
    changed
}

pub(crate) fn catalog(models: &[String], search: &str) -> Value {
    let source: Value = serde_json::from_str(TEMPLATE).expect("valid price catalog");
    let rates = source["models"].as_object().unwrap();
    let details = source["catalog"]["models"].as_object().unwrap();
    let sources = &source["catalog"]["sources"];
    let all: BTreeSet<&String> = rates.keys().chain(details.keys()).collect();
    let entry = |id: &str| {
        let detail = &source["catalog"]["models"][id];
        let site = &sources[detail["source"].as_str().unwrap_or("aliyun")];
        let rate = rates.get(id).map(|value| {
            let allowed = [
                "input",
                "output",
                "cache_read",
                "input_tiers",
                "peak_windows",
                "peak_multiplier",
                "offpeak_multiplier",
            ];
            let fields = value
                .as_object()
                .unwrap()
                .iter()
                .filter(|(key, _)| allowed.contains(&key.as_str()))
                .map(|(key, value)| (key.clone(), value.clone()))
                .collect();
            Value::Object(fields)
        });
        json!({"id": id, "label":site["label"], "url":site["url"], "note":detail["note"], "rates":rate})
    };
    let mut result = json!({
        "source": "official", "currency": "CNY", "per": source["per"],
        "checked_on": source["catalog"]["checked_on"]
    });
    if models.is_empty() {
        let search = search.trim().to_lowercase();
        let matching: Vec<_> = all
            .into_iter()
            .filter(|id| id.to_lowercase().contains(&search))
            .collect();
        result["items"] = Value::Array(matching.iter().take(80).map(|id| entry(id)).collect());
        result["total"] = json!(matching.len());
    } else {
        result["items"] = Value::Object(
            models
                .iter()
                .filter(|id| all.contains(id))
                .map(|id| (id.clone(), entry(id)))
                .collect(),
        );
    }
    result
}

fn positive(value: &Value, field: &str) -> Result<Decimal, String> {
    decimal(value)
        .filter(|n| !n.is_sign_negative() && *n <= Decimal::from(1_000_000_000))
        .ok_or_else(|| format!("{field} 必须为 0 至 1000000000 的数值"))
}

fn parse_time(value: &Value) -> Result<u32, String> {
    NaiveTime::parse_from_str(value.as_str().unwrap_or_default(), "%H:%M")
        .map(|time| time.num_seconds_from_midnight())
        .map_err(|_| "时段须使用 HH:MM".into())
}

fn windows(value: &Value) -> Result<Vec<(u32, u32)>, String> {
    if value.is_null() {
        return Ok(Vec::new());
    }
    value
        .as_array()
        .ok_or("峰时时段须为数组")?
        .iter()
        .map(|window| {
            let (start, end) = if window.is_array() {
                (&window[0], &window[1])
            } else {
                (&window["start"], &window["end"])
            };
            let start = parse_time(start)?;
            let end = parse_time(end)?;
            if start == end {
                return Err("峰时时段起止时间不能相同".into());
            }
            Ok((start, end))
        })
        .collect()
}

fn rate_convert(entry: &mut Value, credits: bool) -> Result<(), String> {
    let entry = entry.as_object_mut().ok_or("价格规则须为对象")?;
    for field in ["input", "output", "cache_read"] {
        if let Some(raw) = entry.get_mut(field).filter(|raw| !raw.is_null()) {
            let value = positive(raw, field)?;
            *raw = money(if credits {
                value / Decimal::from(100)
            } else {
                value
            });
        }
    }
    Ok(())
}

fn normalize_entry(entry: &mut Value, credits: bool) -> Result<(), String> {
    rate_convert(entry, credits)?;
    windows(&entry["peak_windows"])?;
    if !entry["peak_multiplier"].is_null() {
        positive(&entry["peak_multiplier"], "峰时倍率")?;
    }
    if !entry["offpeak_multiplier"].is_null() {
        positive(&entry["offpeak_multiplier"], "谷时倍率")?;
    }
    if let Some(tiers) = entry
        .get_mut("input_tiers")
        .filter(|value| !value.is_null())
    {
        let tiers = tiers.as_array_mut().ok_or("输入阶梯须为数组")?;
        let mut thresholds = BTreeSet::new();
        for tier in tiers {
            rate_convert(tier, credits)?;
            let above = tier["above"]
                .as_u64()
                .filter(|threshold| *threshold > 0)
                .ok_or("阶梯阈值须为正整数")?;
            if tier["input"].is_null() || tier["output"].is_null() {
                return Err("输入阶梯须同时提供输入和输出单价".into());
            }
            if !thresholds.insert(above) {
                return Err("阶梯阈值不可重复".into());
            }
        }
    }
    Ok(())
}

pub(crate) fn normalize(mut pricing: Value) -> Result<Value, String> {
    if !pricing.is_object() {
        return Err("计价配置须为对象".into());
    }
    let credits = match pricing["currency"].as_str().unwrap_or("credits") {
        "credits" => true,
        "CNY" => false,
        _ => return Err("计价货币无效".into()),
    };
    if pricing["per"].is_null() {
        pricing["per"] = json!(1_000_000);
    }
    if positive(&pricing["per"], "计价单位")? == Decimal::ZERO {
        return Err("计价单位须大于零".into());
    }
    if pricing["models"].is_null() {
        pricing["models"] = json!({});
    }
    let models = pricing["models"]
        .as_object_mut()
        .ok_or("模型费率须为对象")?;
    models.retain(|id, _| !id.contains('*'));
    for (id, entry) in models {
        if id.trim().is_empty() {
            return Err("模型 ID 不能为空".into());
        }
        normalize_entry(entry, credits)?;
    }
    pricing["currency"] = json!("CNY");
    let fields = pricing.as_object_mut().unwrap();
    fields.remove("catalog");
    fields.remove("default");
    fields.remove("peak");
    Ok(pricing)
}

pub(crate) struct Charge {
    pub(crate) input: Decimal,
    pub(crate) output: Decimal,
    pub(crate) cache: Decimal,
    pub(crate) peak: bool,
    pub(crate) multiplier: Decimal,
    pub(crate) terms: Value,
}

impl Charge {
    pub(crate) fn total(&self) -> Decimal {
        self.input + self.output + self.cache
    }
}

pub(crate) fn charge(
    pricing: &Value,
    model: &str,
    timestamp: DateTime<Local>,
    tokens: [i64; 3],
) -> Charge {
    let rule = &pricing["models"][model];
    let [input, output, cache] = tokens;
    let tier = rule["input_tiers"]
        .as_array()
        .into_iter()
        .flatten()
        .filter(|tier| tier["above"].as_u64().unwrap_or(u64::MAX) < input as u64)
        .max_by_key(|tier| tier["above"].as_u64());
    let rate = |field: &str| {
        tier.and_then(|tier| decimal(&tier[field]))
            .or_else(|| decimal(&rule[field]))
    };
    let input_rate = rate("input").unwrap_or_default();
    let output_rate = rate("output").unwrap_or_default();
    let cache_rate = match tier {
        Some(tier) => decimal(&tier["cache_read"]).unwrap_or(input_rate),
        None => rate("cache_read").unwrap_or(input_rate),
    };
    let windows = windows(&rule["peak_windows"]).unwrap_or_default();
    let now = timestamp.time().num_seconds_from_midnight();
    let peak = windows.is_empty()
        || windows.iter().any(|(start, end)| {
            if start < end {
                *start <= now && now < *end
            } else {
                *start <= now || now < *end
            }
        });
    let multiplier = if peak {
        decimal(&rule["peak_multiplier"]).unwrap_or(Decimal::ONE)
    } else {
        decimal(&rule["offpeak_multiplier"]).unwrap_or(Decimal::ONE)
    };
    let unit = decimal(&pricing["per"]).expect("validated pricing unit");
    let cost = |tokens: i64, rate: Decimal| Decimal::from(tokens) * rate * multiplier / unit;
    Charge {
        input: cost(input.saturating_sub(cache).max(0), input_rate),
        output: cost(output, output_rate),
        cache: cost(cache, cache_rate),
        peak,
        multiplier,
        terms: json!({"per":money(unit), "input":money(input_rate), "output":money(output_rate), "cache_read":money(cache_rate)}),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::{NaiveDate, TimeZone};

    #[test]
    fn saved_token_plan_rates_receive_missing_peak_defaults() {
        let mut pricing = normalize(json!({
            "currency": "CNY",
            "models": {
                "deepseek-v4-pro-0813": {"input":9, "output":27, "cache_read":0.9, "peak_windows":[]},
                "deepseek-v4.1-flash": {"input":2, "output":8, "cache_read":0.04,
                    "peak_windows":[["09:00","17:00"]], "offpeak_multiplier":0.7},
                "qwen3.8-flash": {"input":1, "output":2.7, "cache_read":0.1}
            }
        }))
        .unwrap();
        assert!(add_saved_peak_defaults(&mut pricing));
        let models = &pricing["models"];
        let upgraded = &models["deepseek-v4-pro-0813"];
        assert_eq!(upgraded["peak_windows"], json!([["08:00", "22:00"]]));
        assert_eq!(upgraded["peak_multiplier"], json!(1));
        assert_eq!(upgraded["offpeak_multiplier"], json!(0.5));
        assert_eq!(
            models["deepseek-v4.1-flash"]["offpeak_multiplier"],
            json!(0.7)
        );
        assert!(models["qwen3.8-flash"]["peak_windows"].is_null());
        assert!(!add_saved_peak_defaults(&mut pricing));
    }

    #[test]
    fn token_plan_pricing_uses_local_boundaries() {
        let pricing = normalize(initial()).unwrap();
        for (model, offpeak) in [
            ("qwen3.8-max", Decimal::new(4, 1)),
            ("qwen3.8-flash", Decimal::new(4, 1)),
            ("deepseek-v4-pro-0813", Decimal::new(5, 1)),
            ("deepseek-v4-flash-0731", Decimal::new(5, 1)),
            ("deepseek-v4.1-flash", Decimal::new(5, 1)),
            ("deepseek-v4.1-flash-1017", Decimal::new(5, 1)),
        ] {
            for (hour, minute, second, peak) in [
                (7, 59, 59, false),
                (8, 0, 0, true),
                (21, 59, 59, true),
                (22, 0, 0, false),
            ] {
                let at = Local
                    .with_ymd_and_hms(2026, 12, 1, hour, minute, second)
                    .unwrap();
                let bill = charge(&pricing, model, at, [1000, 200, 400]);
                assert_eq!(bill.peak, peak, "{model} at {at}");
                assert_eq!(
                    bill.multiplier,
                    if peak { Decimal::ONE } else { offpeak },
                    "{model} at {at}"
                );
                assert!(bill.total() > Decimal::ZERO, "{model} at {at}");
            }
        }
    }

    #[test]
    fn charges_cache_tiers_and_cross_midnight_windows() {
        let schedule = normalize(json!({
            "currency": "CNY",
            "per": 1000000,
            "default": {"input":10,"cache_read":2,"output":20},
            "models": {
                "test*": {"input":1,"output":1},
                "test-a": {"input":10,"cache_read":2,"output":20,
                    "input_tiers":[{"above":1000,"input":20,"cache_read":4,"output":40}],
                    "peak_windows":[["21:00","05:00"]],"offpeak_multiplier":0.5},
                "test-fixed": {"input":10,"cache_read":2,"output":20}
            },
            "peak":{"windows":[["21:00","05:00"]],"offpeak_multiplier":0.5}
        }))
        .unwrap();
        let date = NaiveDate::from_ymd_opt(2026, 2, 15).unwrap();
        let time = |hour| {
            Local
                .from_local_datetime(&date.and_hms_opt(hour, 0, 0).unwrap())
                .single()
                .unwrap()
        };
        let equality = charge(&schedule, "test-a", time(21), [1000, 200, 400]);
        assert!(equality.peak);
        assert_eq!(equality.total(), Decimal::new(108, 4));
        let offpeak = charge(&schedule, "test-a", time(5), [1000, 200, 400]);
        assert!(!offpeak.peak);
        assert_eq!(offpeak.total(), Decimal::new(54, 4));
        let tier = charge(&schedule, "test-a", time(1), [1001, 200, 400]);
        assert_eq!(tier.total(), Decimal::new(2162, 5));
        let cached = charge(&schedule, "test-a", time(1), [1000, 200, 1200]);
        assert_eq!(cached.total(), Decimal::new(64, 4));
        let fixed = charge(&schedule, "test-fixed", time(5), [1000, 200, 400]);
        assert!(fixed.peak);
        assert_eq!(fixed.total(), Decimal::new(108, 4));
        for model in ["test-other", "unknown"] {
            assert_eq!(
                charge(&schedule, model, time(5), [1000, 200, 400]).total(),
                Decimal::ZERO
            );
        }
        assert!(schedule.get("default").is_none());
        assert!(schedule.get("peak").is_none());
        assert!(schedule["models"].get("test*").is_none());
    }
}
