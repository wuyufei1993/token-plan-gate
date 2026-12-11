use chrono::{NaiveTime, Utc};
use rust_decimal::Decimal;
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use std::{collections::BTreeMap, net::IpAddr, str::FromStr};
use url::Url;

use crate::pricing;

#[derive(Clone, Serialize, Deserialize)]
pub(crate) struct Gateway {
    pub(crate) base_url: String,
    pub(crate) upstream_key: String,
    pub(crate) gateway_key: String,
    pub(crate) host: String,
    pub(crate) port: u16,
    pub(crate) timeout: f64,
    pub(crate) extra_body: Value,
}

#[derive(Clone, Default, Serialize, Deserialize)]
pub(crate) struct Models {
    pub(crate) allowed_models: Vec<String>,
    pub(crate) model_aliases: BTreeMap<String, String>,
}

#[derive(Clone, Serialize, Deserialize)]
pub(crate) struct Retention {
    pub(crate) capture_max_bytes: usize,
    pub(crate) body_days: i64,
    pub(crate) body_max_bytes: u64,
    pub(crate) metadata_days: i64,
}

#[derive(Clone, Serialize, Deserialize)]
pub(crate) struct Budget {
    pub(crate) monthly_yuan: Decimal,
    pub(crate) reset_day: u32,
    pub(crate) reset_time: NaiveTime,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub(crate) balance_adjustment: Option<BalanceAdjustment>,
}

#[derive(Clone, Serialize, Deserialize)]
pub(crate) struct BalanceAdjustment {
    pub(crate) yuan: Decimal,
    pub(crate) at_us: i64,
}

#[derive(Clone, Serialize, Deserialize)]
pub(crate) struct Settings {
    pub(crate) gateway: Gateway,
    pub(crate) models: Models,
    pub(crate) retention: Retention,
    pub(crate) budget: Budget,
    pub(crate) pricing: Value,
    #[serde(default)]
    pub(crate) peak_defaults_initialized: bool,
    #[serde(default)]
    pub(crate) capture_default_applied: bool,
    #[serde(default)]
    pub(crate) onboarding_pending: bool,
    pub(crate) run_on_open: bool,
    pub(crate) revisions: BTreeMap<String, String>,
}

/// 单次采集默认额度。带工具定义的 agent 请求正文常在 100 KiB 以上，
/// 旧的 256 KiB 总量（正文与响应各 128 KiB）经常刚好卡在边界上，导致详情几乎不可用。
pub(crate) const DEFAULT_CAPTURE_BYTES: usize = 1024 * 1024;

/// 上一版默认值，仅用于识别尚未调整过该设置的存量配置。
pub(crate) const LEGACY_CAPTURE_BYTES: usize = 256 * 1024;

impl Default for Settings {
    fn default() -> Self {
        let mut settings = Self {
            gateway: Gateway {
                base_url: "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
                    .into(),
                upstream_key: String::new(),
                gateway_key: new_key(),
                host: "127.0.0.1".into(),
                port: 8300,
                timeout: 300.0,
                extra_body: json!({}),
            },
            models: Models::default(),
            retention: Retention {
                capture_max_bytes: DEFAULT_CAPTURE_BYTES,
                body_days: 14,
                body_max_bytes: 256 * 1024 * 1024,
                metadata_days: 90,
            },
            budget: Budget {
                monthly_yuan: Decimal::from(1000),
                reset_day: 1,
                reset_time: NaiveTime::MIN,
                balance_adjustment: None,
            },
            pricing: pricing::initial(),
            peak_defaults_initialized: true,
            capture_default_applied: true,
            onboarding_pending: true,
            run_on_open: false,
            revisions: BTreeMap::new(),
        };
        settings.bump(&["gateway", "models", "pricing", "budget", "retention"]);
        settings
    }
}

pub(crate) fn new_key() -> String {
    format!(
        "sk-{}{}",
        uuid::Uuid::new_v4().simple(),
        uuid::Uuid::new_v4().simple()
    )
}

pub(crate) fn valid_key(key: &str) -> bool {
    key.strip_prefix("sk-")
        .is_some_and(|suffix| !suffix.is_empty())
}

pub(crate) fn timezone() -> String {
    iana_time_zone::get_timezone().unwrap_or_else(|_| "Local".into())
}

pub(crate) fn decimal(value: &Value) -> Option<Decimal> {
    match value {
        Value::Number(number) => Decimal::from_str(&number.to_string())
            .or_else(|_| Decimal::from_scientific(&number.to_string()))
            .ok(),
        Value::String(text) => Decimal::from_str(text).ok(),
        _ => None,
    }
}

pub(crate) fn money(value: Decimal) -> Value {
    serde_json::from_str(&value.normalize().to_string()).expect("decimal is valid JSON")
}

impl Settings {
    pub(crate) fn bump(&mut self, sections: &[&str]) {
        for section in sections {
            self.revisions.insert(
                (*section).to_owned(),
                uuid::Uuid::new_v4().simple().to_string(),
            );
        }
    }

    pub(crate) fn document(&self, section: &str) -> Option<Value> {
        let value = match section {
            "gateway" => json!({
                "gateway_api_key_set": !self.gateway.gateway_key.is_empty(),
                "listen": { "host": self.gateway.host, "port": self.gateway.port },
                "model_map": self.models.model_aliases,
                "upstream": {
                    "base_url": self.gateway.base_url,
                    "timeout_seconds": self.gateway.timeout,
                    "extra_body": self.gateway.extra_body,
                    "api_key_set": !self.gateway.upstream_key.is_empty()
                }
            }),
            "models" => {
                let template = pricing::initial();
                json!({
                    "allowed": self.models.allowed_models,
                    "model_map": self.models.model_aliases,
                    "pricing": self.pricing,
                    "initial_prices": {"per": template["per"], "models": template["models"]}
                })
            }
            "pricing" => self.pricing.clone(),
            "budget" => json!({
                "monthly_yuan": money(self.budget.monthly_yuan),
                "balance_adjustment": self.budget.balance_adjustment,
                "reset_day": self.budget.reset_day,
                "reset_time": self.budget.reset_time.format("%H:%M:%S").to_string(),
                "timezone": timezone()
            }),
            "retention" => json!({
                "days": self.retention.body_days,
                "max_mib": self.retention.body_max_bytes / (1024 * 1024),
                "capture_kib": self.retention.capture_max_bytes / 1024,
                "metadata_days": self.retention.metadata_days
            }),
            _ => return None,
        };
        Some(json!({"value": value, "revision": self.revisions.get(section)}))
    }

    pub(crate) fn apply(&mut self, section: &str, value: &Value) -> Result<(), String> {
        match section {
            "gateway" => self.apply_gateway(value),
            "models" => {
                let allowed = value["allowed"].as_array().ok_or("请选择启用模型")?;
                let mut models = Vec::with_capacity(allowed.len());
                for model in allowed {
                    let model = model
                        .as_str()
                        .filter(|model| !model.trim().is_empty())
                        .ok_or("启用模型 ID 不能为空")?;
                    models.push(model.to_owned());
                }
                models.sort();
                models.dedup();
                let aliases: BTreeMap<String, String> =
                    serde_json::from_value(value["model_map"].clone())
                        .map_err(|_| "模型别名应由字符串及模型 ID 组成")?;
                if aliases
                    .iter()
                    .any(|(alias, target)| alias.trim().is_empty() || !models.contains(target))
                {
                    return Err("模型别名必须指向已启用模型".into());
                }
                if let Some(pricing) = value.get("pricing") {
                    self.pricing = pricing::normalize(pricing.clone())?;
                }
                self.models = Models {
                    allowed_models: models,
                    model_aliases: aliases,
                };
                self.bump(&["gateway", "models", "pricing"]);
                Ok(())
            }
            "pricing" => {
                self.pricing = pricing::normalize(value.clone())?;
                self.bump(&["pricing", "models"]);
                Ok(())
            }
            "budget" => {
                let monthly_yuan = decimal(&value["monthly_yuan"])
                    .filter(|value| !value.is_sign_negative())
                    .ok_or("月额度必须为非负数")?;
                let mut balance_adjustment = self.budget.balance_adjustment.clone();
                if let Some(value) = value.get("remaining_yuan").filter(|value| !value.is_null()) {
                    let yuan = decimal(value)
                        .filter(|amount| *amount >= Decimal::ZERO)
                        .ok_or("当前剩余额度必须为非负数")?;
                    balance_adjustment = Some(BalanceAdjustment {
                        yuan,
                        at_us: Utc::now().timestamp_micros(),
                    });
                }
                let reset_day = value["reset_day"]
                    .as_u64()
                    .filter(|day| (1..=31).contains(day))
                    .ok_or("重置日必须为 1 至 31")? as u32;
                let time = value["reset_time"].as_str().unwrap_or_default();
                let reset_time = NaiveTime::parse_from_str(time, "%H:%M:%S")
                    .or_else(|_| NaiveTime::parse_from_str(time, "%H:%M"))
                    .map_err(|_| "重置时刻格式错误")?;
                self.budget = Budget {
                    monthly_yuan,
                    reset_day,
                    reset_time,
                    balance_adjustment,
                };
                self.bump(&["budget"]);
                Ok(())
            }
            "retention" => {
                let days = integer(value, "days", 3650)?;
                let max_mib = integer(value, "max_mib", 65536)?;
                let capture_kib = integer(value, "capture_kib", 65536)?;
                let metadata_days = integer(value, "metadata_days", 3650)?;
                if metadata_days != 0 && metadata_days < 35 {
                    return Err("元数据保留天数须为 0 或 35 至 3650".into());
                }
                self.retention = Retention {
                    capture_max_bytes: capture_kib as usize * 1024,
                    body_days: days as i64,
                    body_max_bytes: max_mib * 1024 * 1024,
                    metadata_days: metadata_days as i64,
                };
                self.bump(&["retention"]);
                Ok(())
            }
            _ => Err("配置分区不存在".into()),
        }
    }

    fn apply_gateway(&mut self, value: &Value) -> Result<(), String> {
        if let Some(listen) = value.get("listen") {
            self.gateway.host = listen["host"]
                .as_str()
                .and_then(|value| value.parse::<IpAddr>().ok())
                .ok_or("监听地址必须是 IPv4 或 IPv6 地址")?
                .to_string();
            self.gateway.port = listen["port"]
                .as_u64()
                .and_then(|n| u16::try_from(n).ok())
                .filter(|n| *n != 0)
                .ok_or("端口须为 1 至 65535")?;
        }
        if let Some(upstream) = value.get("upstream") {
            let base_url = upstream["base_url"]
                .as_str()
                .unwrap_or_default()
                .trim()
                .trim_end_matches('/');
            let url = Url::parse(base_url).map_err(|_| "上游地址格式错误")?;
            if !matches!(url.scheme(), "http" | "https")
                || url.host().is_none()
                || !url.username().is_empty()
                || url.password().is_some()
                || url.query().is_some()
                || url.fragment().is_some()
            {
                return Err("上游地址必须是无凭据和参数的 HTTP(S) 地址".into());
            }
            let new_key = upstream["api_key"].as_str().unwrap_or_default().trim();
            let previous =
                Url::parse(&self.gateway.base_url).map_err(|_| "已保存的上游地址格式错误")?;
            let replacing_host = previous.origin() != url.origin();
            let clearing = upstream["clear_api_key"].as_bool().unwrap_or(false)
                || upstream.get("api_key").is_some_and(Value::is_null);
            if replacing_host && (new_key.is_empty() || clearing) {
                return Err("更换上游主机时，请输入对应的上游 Key".into());
            }
            if clearing {
                self.gateway.upstream_key.clear();
            } else if !new_key.is_empty() {
                self.gateway.upstream_key = new_key.into();
            }
            let timeout = upstream["timeout_seconds"]
                .as_f64()
                .filter(|timeout| *timeout > 0.0 && *timeout <= 3600.0)
                .ok_or("上游超时须大于 0 且不超过 3600 秒")?;
            let extra = upstream["extra_body"]
                .as_object()
                .ok_or("附加 JSON 必须是对象")?;
            self.gateway.base_url = base_url.into();
            self.gateway.timeout = timeout;
            self.gateway.extra_body = Value::Object(extra.clone());
        }
        if value["rotate_key"].as_bool().unwrap_or(false) {
            self.gateway.gateway_key = new_key();
        }
        self.bump(&["gateway"]);
        Ok(())
    }
}

fn integer(source: &Value, field: &str, max: u64) -> Result<u64, String> {
    source[field]
        .as_u64()
        .filter(|value| *value <= max)
        .ok_or_else(|| format!("{field} 须为 0 至 {max} 的整数"))
}

#[cfg(test)]
mod tests {
    use super::Settings;

    #[test]
    fn onboarding_is_pending_only_for_new_settings() {
        let mut saved = serde_json::to_value(Settings::default()).unwrap();
        assert!(serde_json::from_value::<Settings>(saved.clone())
            .unwrap()
            .onboarding_pending);

        saved["onboarding_pending"] = serde_json::Value::Bool(false);
        assert!(!serde_json::from_value::<Settings>(saved.clone())
            .unwrap()
            .onboarding_pending);

        saved.as_object_mut().unwrap().remove("onboarding_pending");
        assert!(!serde_json::from_value::<Settings>(saved)
            .unwrap()
            .onboarding_pending);
    }
}
