use std::collections::BTreeMap;

use serde_json::{json, Value};

use super::{
    copy_fields, field, list, new_id, object, optional_list, prefer, present, string, Object,
    Protocol,
};

pub fn upstream_payload(
    protocol: Protocol,
    body: &Value,
    model: &str,
    extra: &Value,
) -> Result<Value, String> {
    let request = object(body, "request body")?;
    let mut converted = match protocol {
        Protocol::Responses => request.clone().into(),
        Protocol::Chat => chat_request(body, request)?,
        Protocol::Messages => messages_request(body, request)?,
    };
    if let Some(extra) = extra.as_object() {
        converted
            .as_object_mut()
            .expect("converted object")
            .extend(extra.clone());
    }
    converted["model"] = json!(model);
    converted["stream"] = json!(body["stream"].as_bool().unwrap_or(false));
    Ok(converted)
}

fn tool_output(parts: Vec<Value>) -> Value {
    if parts.iter().all(|part| part["type"] == "input_text") {
        return json!(parts
            .iter()
            .map(|part| field(part, "text"))
            .collect::<Vec<_>>()
            .join("\n\n"));
    }
    json!(parts)
}

fn chat_parts(parts: &[Value], role: &str) -> Result<Vec<Value>, String> {
    parts
        .iter()
        .map(|part| {
            object(part, "content block")?;
            let kind = field(part, "type");
            match (kind, role) {
                ("text", _) => Ok(json!({
                    "type": if role == "assistant" { "output_text" } else { "input_text" },
                    "text": string(&part["text"], "text")?,
                })),
                ("refusal", "assistant") => Ok(json!({
                    "type": "refusal", "refusal": string(&part["refusal"], "refusal")?,
                })),
                ("image_url", "user") => {
                    let image = &part["image_url"];
                    object(image, "image_url")?;
                    Ok(json!({
                        "type": "input_image", "image_url": string(&image["url"], "image URL")?,
                        "detail": image.get("detail").cloned().unwrap_or(json!("auto")),
                    }))
                }
                ("file", "user") => {
                    let mut file = Object::from_iter([("type".into(), json!("input_file"))]);
                    copy_fields(
                        object(&part["file"], "file")?,
                        &mut file,
                        &["file_id", "file_data", "filename", "file_url"],
                    );
                    Ok(file.into())
                }
                _ => Err(format!("unsupported Chat content block: {kind:?}")),
            }
        })
        .collect()
}

fn function_call(call_id: &Value, function: &Value) -> Result<Value, String> {
    object(function, "tool call function")?;
    Ok(json!({
        "type": "function_call",
        "call_id": string(call_id, "tool call id")?,
        "name": string(&function["name"], "tool name")?,
        "arguments": string(&function["arguments"], "tool arguments")?,
    }))
}

fn chat_input(messages: &[Value]) -> Result<Vec<Value>, String> {
    let mut input = Vec::new();
    let mut last_function = BTreeMap::new();
    for message in messages {
        object(message, "message")?;
        let role = field(message, "role");
        let content = &message["content"];
        if matches!(role, "tool" | "function") {
            let call_id = message["tool_call_id"]
                .as_str()
                .filter(|name| !name.is_empty())
                .or_else(|| {
                    last_function
                        .get(field(message, "name"))
                        .map(String::as_str)
                })
                .ok_or("tool messages require a tool_call_id")?;
            let output = if let Some(parts) = content.as_array() {
                tool_output(chat_parts(parts, "user")?)
            } else {
                json!(string(content, "tool content")?)
            };
            input.push(json!({"type":"function_call_output", "call_id":call_id, "output":output}));
            continue;
        }
        if !matches!(role, "developer" | "system" | "user" | "assistant") {
            return Err(format!("unsupported message role: {role:?}"));
        }
        if !content.is_null() {
            let content = if let Some(parts) = content.as_array() {
                json!(chat_parts(parts, role)?)
            } else {
                json!(string(content, "message content")?)
            };
            input.push(json!({"type":"message", "role":role, "content":content}));
        }
        for call in optional_list(&message["tool_calls"], "tool_calls")? {
            object(call, "tool call")?;
            if role != "assistant" || call["type"] != "function" {
                return Err("assistant tool calls must be functions".into());
            }
            input.push(function_call(&call["id"], &call["function"])?);
        }
        let legacy = &message["function_call"];
        if present(legacy) {
            if role != "assistant" {
                return Err("assistant tool calls must be functions".into());
            }
            let id = new_id("call");
            last_function.insert(field(legacy, "name"), id.clone());
            input.push(function_call(&json!(id), legacy)?);
        }
    }
    Ok(input)
}

fn chat_request(body: &Value, source: &Object) -> Result<Value, String> {
    if !body["n"].is_null() && body["n"] != 1 {
        return Err("n must be 1 for a Responses upstream".into());
    }
    let modalities = &body["modalities"];
    if [
        "logit_bias",
        "presence_penalty",
        "frequency_penalty",
        "stop",
        "audio",
    ]
    .into_iter()
    .any(|key| present(&body[key]))
        || !body["seed"].is_null()
        || (!modalities.is_null() && *modalities != json!([]) && *modalities != json!(["text"]))
    {
        return Err("one or more Chat options have no equivalent in the Responses protocol".into());
    }
    let input = chat_input(list(&body["messages"], "messages")?)?;
    if input.is_empty() {
        return Err("messages must contain at least one input item".into());
    }
    let mut result = Object::from_iter([("input".into(), json!(input))]);
    copy_fields(
        source,
        &mut result,
        &[
            "temperature",
            "top_p",
            "parallel_tool_calls",
            "service_tier",
            "store",
            "metadata",
            "prompt_cache_key",
            "prompt_cache_retention",
            "safety_identifier",
        ],
    );
    let mut result = Value::Object(result);
    if !body["max_completion_tokens"].is_null() || !body["max_tokens"].is_null() {
        result["max_output_tokens"] =
            prefer(&body["max_completion_tokens"], &body["max_tokens"]).clone();
    }
    if !body["reasoning_effort"].is_null() {
        result["reasoning"] = json!({"effort":body["reasoning_effort"]});
    }
    if present(&body["user"]) && result.get("safety_identifier").is_none() {
        result["safety_identifier"] = body["user"].clone();
    }
    if present(&body["logprobs"]) {
        result["include"] = json!(["message.output_text.logprobs"]);
        if !body["top_logprobs"].is_null() {
            result["top_logprobs"] = body["top_logprobs"].clone();
        }
    }
    let mut tools = Vec::new();
    for raw in optional_list(&body["tools"], "tools")? {
        object(raw, "tool")?;
        if raw["type"] != "function" {
            return Err("only Chat function tools are supported".into());
        }
        tools.push(object(&raw["function"], "tool function")?.clone());
    }
    for raw in optional_list(&body["functions"], "functions")? {
        tools.push(object(raw, "function")?.clone());
    }
    if !tools.is_empty() {
        for tool in &mut tools {
            tool.insert("type".into(), json!("function"));
            tool.entry("strict").or_insert(json!(false));
        }
        result["tools"] = json!(tools);
    }
    let choice = body.get("tool_choice").unwrap_or(&body["function_call"]);
    if choice.is_object() {
        let function = choice.get("function").unwrap_or(choice);
        object(function, "tool choice function")?;
        result["tool_choice"] = json!({
            "type": "function", "name": string(&function["name"], "tool choice name")?,
        });
    } else if !choice.is_null() {
        result["tool_choice"] = choice.clone();
    }
    let format = &body["response_format"];
    if present(format) {
        object(format, "response_format")?;
        let mut format = format.clone();
        if format["type"] == "json_schema" {
            format = object(&format["json_schema"], "json_schema")?
                .clone()
                .into();
            format["type"] = json!("json_schema");
        }
        result["text"] = json!({"format": format});
    }
    Ok(result)
}

fn inline_data(source: &Value, label: &str) -> Result<String, String> {
    let media = string(&source["media_type"], &format!("{label} media type"))?;
    let data = string(&source["data"], &format!("{label} data"))?;
    Ok(format!("data:{media};base64,{data}"))
}

fn messages_content(part: &Value, role: &str) -> Result<Value, String> {
    object(part, "content block")?;
    let source = &part["source"];
    let kind = field(part, "type");
    match (kind, role) {
        ("text", _) => Ok(json!({
            "type": if role == "assistant" { "output_text" } else { "input_text" },
            "text": string(&part["text"], "text")?,
        })),
        ("image", "user") => {
            object(source, "image source")?;
            let url = match field(source, "type") {
                "base64" => inline_data(source, "image")?,
                "url" => string(&source["url"], "image URL")?.to_owned(),
                _ => return Err("image source must be base64 or URL".into()),
            };
            Ok(json!({"type":"input_image", "image_url":url, "detail":"auto"}))
        }
        ("document", "user") => {
            object(source, "document source")?;
            match field(source, "type") {
                "base64" => Ok(json!({
                    "type":"input_file",
                    "filename":prefer(&part["title"], &json!("document.pdf")),
                    "file_data":inline_data(source, "document")?,
                })),
                "url" => Ok(
                    json!({"type":"input_file", "file_url":string(&source["url"], "document URL")?}),
                ),
                "text" => Ok(
                    json!({"type":"input_text", "text":string(&source["data"], "document text")?}),
                ),
                _ => Err("document source must be base64, text or URL".into()),
            }
        }
        _ => Err(format!("unsupported Messages content block: {kind:?}")),
    }
}

fn messages_tool_result(part: &Value) -> Result<Value, String> {
    let failed = present(&part["is_error"]);
    let empty = json!("");
    let content = part.get("content").unwrap_or(&empty);
    if let Some(blocks) = content.as_array() {
        let mut output = Vec::new();
        if failed {
            output.push(json!({"type":"input_text","text":"Tool execution failed"}));
        }
        for block in blocks {
            output.push(messages_content(block, "user")?);
        }
        return Ok(tool_output(output));
    }
    let text = string(content, "tool result")?;
    Ok(if failed {
        json!(format!("Tool execution failed: {text}"))
    } else {
        json!(text)
    })
}

fn messages_message(message: &Value, input: &mut Vec<Value>) -> Result<(), String> {
    object(message, "message")?;
    let role = field(message, "role");
    if !matches!(role, "user" | "assistant") {
        return Err(format!("unsupported Messages role: {role:?}"));
    }
    let content = &message["content"];
    if content.is_string() {
        input.push(json!({"type":"message", "role":role, "content":content}));
        return Ok(());
    }
    let mut parts = Vec::new();
    for part in list(content, "message content")? {
        object(part, "content block")?;
        let kind = field(part, "type");
        if matches!(kind, "thinking" | "redacted_thinking") && role == "assistant" {
            continue;
        }
        if !matches!(kind, "tool_use" | "tool_result") {
            parts.push(messages_content(part, role)?);
            continue;
        }
        if !parts.is_empty() {
            input
                .push(json!({"type":"message", "role":role, "content":std::mem::take(&mut parts)}));
        }
        match (kind, role) {
            ("tool_use", "assistant") => input.push(json!({
                "type":"function_call", "call_id":string(&part["id"], "tool use id")?,
                "name":string(&part["name"], "tool name")?,
                "arguments":serde_json::to_string(object(&part["input"], "tool input")?)
                    .map_err(|error| error.to_string())?,
            })),
            ("tool_result", "user") => input.push(json!({
                "type":"function_call_output",
                "call_id":string(&part["tool_use_id"], "tool use id")?,
                "output":messages_tool_result(part)?,
            })),
            _ => return Err(format!("{kind} block is invalid in a {role} message")),
        }
    }
    if !parts.is_empty() {
        input.push(json!({"type":"message", "role":role, "content":parts}));
    }
    Ok(())
}

fn messages_request(body: &Value, source: &Object) -> Result<Value, String> {
    if present(&body["stop_sequences"]) {
        return Err("stop_sequences has no equivalent in the Responses protocol".into());
    }
    let max = body["max_tokens"]
        .as_u64()
        .filter(|max| *max > 0)
        .ok_or("max_tokens must be a positive integer")?;
    let mut input = Vec::new();
    for message in list(&body["messages"], "messages")? {
        messages_message(message, &mut input)?;
    }
    if input.is_empty() {
        return Err("messages must contain at least one input item".into());
    }
    let mut result = Object::from_iter([
        ("input".into(), json!(input)),
        ("max_output_tokens".into(), json!(max)),
    ]);
    copy_fields(source, &mut result, &["temperature", "top_p"]);
    let mut result = Value::Object(result);

    let system = &body["system"];
    if let Some(parts) = system.as_array() {
        let texts = parts
            .iter()
            .map(|part| {
                object(part, "system block")?;
                if part["type"] != "text" {
                    return Err("system blocks must contain text".into());
                }
                string(&part["text"], "system text")
            })
            .collect::<Result<Vec<_>, _>>()?;
        result["instructions"] = json!(texts.join("\n\n"));
    } else if !system.is_null() {
        result["instructions"] = json!(string(system, "system")?);
    }
    let metadata = &body["metadata"];
    if present(metadata) {
        object(metadata, "metadata")?;
        if present(&metadata["user_id"]) {
            result["safety_identifier"] = json!(string(&metadata["user_id"], "metadata.user_id")?);
        }
    }
    let mut tools = Vec::new();
    for raw in optional_list(&body["tools"], "tools")? {
        object(raw, "tool")?;
        if !raw["type"].is_null() && raw["type"] != "custom" {
            return Err("only Messages custom function tools are supported".into());
        }
        let mut tool = json!({
            "type":"function", "name":string(&raw["name"], "tool name")?,
            "parameters":object(&raw["input_schema"], "tool input_schema")?,
            "strict":raw.get("strict").cloned().unwrap_or(json!(false)),
        });
        if !raw["description"].is_null() {
            tool["description"] = raw["description"].clone();
        }
        tools.push(tool);
    }
    if !tools.is_empty() {
        result["tools"] = json!(tools);
    }
    let choice = &body["tool_choice"];
    if present(choice) {
        object(choice, "tool_choice")?;
        result["tool_choice"] = match field(choice, "type") {
            "tool" => {
                json!({"type":"function", "name":string(&choice["name"], "tool choice name")?})
            }
            "any" => json!("required"),
            "auto" | "none" => choice["type"].clone(),
            _ => return Err("unsupported Messages tool choice".into()),
        };
        if present(&choice["disable_parallel_tool_use"]) {
            result["parallel_tool_calls"] = json!(false);
        }
    }
    let thinking = &body["thinking"];
    if thinking["type"] == "enabled" {
        let budget = thinking["budget_tokens"]
            .as_u64()
            .filter(|budget| *budget > 0)
            .ok_or("thinking.budget_tokens must be a positive integer")?;
        let effort = if budget < 4096 {
            "low"
        } else if budget < 16384 {
            "medium"
        } else {
            "high"
        };
        result["reasoning"] = json!({"effort":effort});
    }
    let output = &body["output_config"];
    if !output["effort"].is_null() {
        result["reasoning"]["effort"] = match output["effort"].as_str() {
            Some("max" | "xhigh") => json!("high"),
            _ => output["effort"].clone(),
        };
    }
    if output["format"]["type"] == "json_schema" {
        result["text"] = json!({"format":{
            "type":"json_schema", "name":"response", "strict":true,
            "schema":object(&output["format"]["schema"], "schema")?,
        }});
    }
    Ok(result)
}
