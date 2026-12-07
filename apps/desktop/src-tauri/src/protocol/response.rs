use chrono::Utc;
use serde_json::{json, Value};

use super::{copy_fields, field, object, prefer, present, values, Protocol};

#[derive(Clone, Copy)]
pub struct Usage {
    pub input: u64,
    pub output: u64,
    pub cached: u64,
    pub reasoning: u64,
    pub total: u64,
}

impl Usage {
    pub fn read(usage: &Value) -> Option<Self> {
        usage.as_object().filter(|usage| !usage.is_empty())?;
        let input = fallback(usage, "input_tokens", "prompt_tokens")
            .as_u64()
            .unwrap_or(0);
        let output = fallback(usage, "output_tokens", "completion_tokens")
            .as_u64()
            .unwrap_or(0);
        let input_details = fallback(usage, "input_tokens_details", "prompt_tokens_details");
        let output_details = fallback(usage, "output_tokens_details", "completion_tokens_details");
        Some(Self {
            input,
            output,
            cached: input_details["cached_tokens"].as_u64().unwrap_or(0),
            reasoning: output_details["reasoning_tokens"].as_u64().unwrap_or(0),
            total: usage["total_tokens"]
                .as_u64()
                .filter(|total| *total != 0)
                .unwrap_or_else(|| input.saturating_add(output)),
        })
    }

    pub fn chat(usage: &Value) -> Value {
        let Some(counts) = Self::read(usage) else {
            return Value::Null;
        };
        let mut input = fallback(usage, "input_tokens_details", "prompt_tokens_details")
            .as_object()
            .cloned()
            .unwrap_or_default();
        input.insert("cached_tokens".into(), json!(counts.cached));
        let mut output = fallback(usage, "output_tokens_details", "completion_tokens_details")
            .as_object()
            .cloned()
            .unwrap_or_default();
        output.insert("reasoning_tokens".into(), json!(counts.reasoning));
        json!({
            "prompt_tokens":counts.input, "completion_tokens":counts.output, "total_tokens":counts.total,
            "prompt_tokens_details":input, "completion_tokens_details":output,
        })
    }

    pub fn messages(usage: &Value) -> Value {
        let (input, output, cache) = Self::read(usage)
            .map(|counts| (counts.input, counts.output, counts.cached.min(counts.input)))
            .unwrap_or_default();
        json!({
            "input_tokens":input-cache, "output_tokens":output,
            "cache_creation_input_tokens":0, "cache_read_input_tokens":cache,
        })
    }
}

fn fallback<'a>(value: &'a Value, name: &str, legacy: &str) -> &'a Value {
    value.get(name).unwrap_or(&value[legacy])
}

pub(super) fn legacy_functions(request: &Value) -> bool {
    present(&request["functions"]) && !present(&request["tools"])
}

pub(super) fn terminal_reason(
    response: &Value,
    protocol: Protocol,
    legacy: bool,
    streamed_tool: bool,
) -> &'static str {
    let chat = protocol == Protocol::Chat;
    if response["status"] == "incomplete" {
        match field(&response["incomplete_details"], "reason") {
            "max_output_tokens" => return if chat { "length" } else { "max_tokens" },
            "content_filter" => return if chat { "content_filter" } else { "refusal" },
            _ => {}
        }
    }
    if streamed_tool
        || values(&response["output"])
            .iter()
            .any(|item| item["type"] == "function_call")
    {
        return match (chat, legacy) {
            (true, true) => "function_call",
            (true, false) => "tool_calls",
            _ => "tool_use",
        };
    }
    if !chat
        && values(&response["output"])
            .iter()
            .flat_map(|item| values(&item["content"]))
            .any(|part| part["type"] == "refusal")
    {
        return "refusal";
    }
    if chat {
        "stop"
    } else {
        "end_turn"
    }
}

pub fn outward_response(
    protocol: Protocol,
    response: &Value,
    request_id: &str,
    model: &str,
    request: &Value,
) -> Result<Value, String> {
    match protocol {
        Protocol::Responses => Ok(response.clone()),
        Protocol::Chat => chat_response(response, request_id, model, request),
        Protocol::Messages => messages_response(response, request_id, model),
    }
}

fn nullable_text(text: String) -> Value {
    if text.is_empty() {
        Value::Null
    } else {
        json!(text)
    }
}

fn chat_response(
    response: &Value,
    id: &str,
    model: &str,
    request: &Value,
) -> Result<Value, String> {
    let mut text = String::new();
    let mut refusal = String::new();
    let mut reasoning = String::new();
    let mut tools = Vec::new();
    let mut logprobs = Vec::new();
    for item in values(&response["output"]) {
        match field(item, "type") {
            "function_call" => tools.push(json!({
                "id": prefer(&item["call_id"], &item["id"]),
                "type":"function",
                "function":{"name":field(item, "name"),"arguments":field(item,"arguments")},
            })),
            "message" => {
                for part in values(&item["content"]) {
                    match field(part, "type") {
                        "output_text" => {
                            text.push_str(field(part, "text"));
                            logprobs.extend_from_slice(values(&part["logprobs"]));
                        }
                        "refusal" => refusal.push_str(field(part, "refusal")),
                        _ => {}
                    }
                }
            }
            "reasoning" => {
                for part in values(&item["summary"]) {
                    if part["type"] == "summary_text" {
                        reasoning.push_str(field(part, "text"));
                    }
                }
            }
            _ => {}
        }
    }
    let mut message = json!({"role":"assistant", "content":nullable_text(text), "refusal":nullable_text(refusal)});
    if !reasoning.is_empty() {
        message["reasoning_content"] = json!(reasoning);
    }
    let legacy = legacy_functions(request);
    if let Some(tool) = tools.first() {
        if legacy {
            message["function_call"] = tool["function"].clone();
        } else {
            message["tool_calls"] = json!(tools);
        }
    }
    let logprobs = if logprobs.is_empty() {
        Value::Null
    } else {
        json!({"content":logprobs,"refusal":null})
    };
    let mut result = json!({
        "id":id, "object":"chat.completion", "model":model,
        "created":response["created_at"].as_i64().filter(|time| *time != 0).unwrap_or_else(|| Utc::now().timestamp()),
        "choices":[{"index":0, "message":message, "logprobs":logprobs,
            "finish_reason":terminal_reason(response, Protocol::Chat, legacy, false)}],
    });
    let usage = Usage::chat(&response["usage"]);
    if !usage.is_null() {
        result["usage"] = usage;
    }
    if let Some(response) = response.as_object() {
        copy_fields(
            response,
            result.as_object_mut().expect("response object"),
            &["service_tier", "system_fingerprint"],
        );
    }
    Ok(result)
}

fn messages_response(response: &Value, id: &str, model: &str) -> Result<Value, String> {
    let mut content = Vec::new();
    for item in values(&response["output"]) {
        match field(item, "type") {
            "message" => {
                for part in values(&item["content"]) {
                    if matches!(field(part, "type"), "output_text" | "refusal") {
                        let text = part
                            .get("text")
                            .map(|value| value.as_str().unwrap_or_default())
                            .unwrap_or_else(|| field(part, "refusal"));
                        content.push(json!({"type":"text","text":text}));
                    }
                }
            }
            "function_call" => {
                let arguments = field(item, "arguments");
                let input: Value = serde_json::from_str(if arguments.is_empty() {
                    "{}"
                } else {
                    arguments
                })
                .map_err(|_| "upstream returned invalid function arguments".to_owned())?;
                content.push(json!({
                    "type":"tool_use", "id":prefer(&item["call_id"], &item["id"]),
                    "name":item["name"], "input":object(&input, "function arguments")?,
                }));
            }
            _ => {}
        }
    }
    Ok(json!({
        "id":id, "type":"message", "role":"assistant", "model":model, "content":content,
        "stop_reason":terminal_reason(response, Protocol::Messages, false, false),
        "stop_sequence":null, "usage":Usage::messages(&response["usage"]),
    }))
}

pub fn error_payload(protocol: Protocol, status: u16, message: &str, code: Value) -> Value {
    if protocol == Protocol::Messages {
        let kind = match status {
            400 | 422 => "invalid_request_error",
            401 => "authentication_error",
            403 => "permission_error",
            404 => "not_found_error",
            413 => "request_too_large",
            429 => "rate_limit_error",
            529 => "overloaded_error",
            _ => "api_error",
        };
        return json!({"type":"error","error":{"type":kind,"message":message}});
    }
    let kind = match status {
        400 | 404 => "invalid_request_error",
        401 => "authentication_error",
        403 => "permission_error",
        429 => "rate_limit_error",
        _ => "upstream_error",
    };
    json!({"error":{"message":message,"type":kind,"code":code}})
}
