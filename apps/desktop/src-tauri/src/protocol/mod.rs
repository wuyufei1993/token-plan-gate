mod request;
mod response;
mod stream;

pub use request::upstream_payload;
pub use response::{error_payload, outward_response, Usage};
pub use stream::{terminal_event, Frame, Frames, StreamingResponse};

use serde_json::{Map, Value};
use uuid::Uuid;

#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Protocol {
    Responses,
    Chat,
    Messages,
}

impl Protocol {
    pub fn name(self) -> &'static str {
        match self {
            Self::Responses => "responses",
            Self::Chat => "chat",
            Self::Messages => "messages",
        }
    }

    pub fn request_id(self) -> String {
        let prefix = match self {
            Self::Responses => "resp",
            Self::Chat => "chatcmpl",
            Self::Messages => "msg",
        };
        let separator = if self == Self::Chat { '-' } else { '_' };
        let id = Uuid::new_v4().simple().to_string();
        format!("{prefix}{separator}{}", &id[..24])
    }

    pub fn request_id_header(self) -> &'static str {
        match self {
            Self::Messages => "request-id",
            _ => "x-request-id",
        }
    }
}

fn new_id(prefix: &str) -> String {
    let id = Uuid::new_v4().simple().to_string();
    format!("{prefix}_{}", &id[..24])
}

type Object = Map<String, Value>;

fn copy_fields(source: &Object, target: &mut Object, fields: &[&str]) {
    for key in fields {
        if let Some(value) = source.get(*key).filter(|value| !value.is_null()) {
            target.insert((*key).into(), value.clone());
        }
    }
}

fn present(value: &Value) -> bool {
    match value {
        Value::Null => false,
        Value::Bool(value) => *value,
        Value::Number(value) => value.as_f64() != Some(0.0),
        Value::String(value) => !value.is_empty(),
        Value::Array(value) => !value.is_empty(),
        Value::Object(value) => !value.is_empty(),
    }
}

fn string<'a>(value: &'a Value, label: &str) -> Result<&'a str, String> {
    value
        .as_str()
        .ok_or_else(|| format!("{label} must be a string"))
}

fn object<'a>(value: &'a Value, label: &str) -> Result<&'a Object, String> {
    value
        .as_object()
        .ok_or_else(|| format!("{label} must be an object"))
}

fn list<'a>(value: &'a Value, label: &str) -> Result<&'a [Value], String> {
    value
        .as_array()
        .map(Vec::as_slice)
        .ok_or_else(|| format!("{label} must be an array"))
}

fn optional_list<'a>(value: &'a Value, label: &str) -> Result<&'a [Value], String> {
    if present(value) {
        list(value, label)
    } else {
        Ok(&[])
    }
}

fn values(value: &Value) -> &[Value] {
    value.as_array().map(Vec::as_slice).unwrap_or_default()
}

fn field<'a>(value: &'a Value, key: &str) -> &'a str {
    value[key].as_str().unwrap_or_default()
}

fn prefer<'a>(first: &'a Value, second: &'a Value) -> &'a Value {
    if present(first) {
        first
    } else {
        second
    }
}
