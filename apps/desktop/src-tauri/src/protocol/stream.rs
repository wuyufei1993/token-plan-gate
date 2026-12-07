use std::collections::BTreeMap;

use bytes::{Bytes, BytesMut};
use chrono::Utc;
use serde_json::{json, Value};

use super::response::{legacy_functions, terminal_reason};
use super::{copy_fields, error_payload, field, prefer, present, values, Protocol, Usage};

const MAX_FRAME: usize = 64 * 1024 * 1024;

pub struct Frame {
    pub event: String,
    pub data: String,
    pub comments: Vec<String>,
}

impl Frame {
    pub fn passthrough(&self) -> Bytes {
        let mut output = String::new();
        for comment in &self.comments {
            output.push_str(comment);
            output.push('\n');
        }
        if !self.event.is_empty() {
            output.push_str("event: ");
            output.push_str(&self.event);
            output.push('\n');
        }
        if !self.data.is_empty() {
            for line in self.data.split('\n') {
                output.push_str("data: ");
                output.push_str(line);
                output.push('\n');
            }
        }
        output.push('\n');
        output.into()
    }
}

#[derive(Default)]
pub struct Frames {
    pending: BytesMut,
    scanned: usize,
    after_cr: bool,
    event: String,
    data: String,
    comments: Vec<String>,
    size: usize,
}

impl Frames {
    pub fn push(&mut self, chunk: Bytes) {
        self.pending.extend_from_slice(&chunk);
    }

    pub fn next(&mut self, eof: bool) -> Result<Option<Frame>, String> {
        loop {
            if self.after_cr && !self.pending.is_empty() {
                if self.pending[0] == b'\n' {
                    let _ = self.pending.split_to(1);
                }
                self.after_cr = false;
            }
            let separator = self.pending[self.scanned..]
                .iter()
                .position(|byte| matches!(byte, b'\n' | b'\r'))
                .map(|offset| self.scanned + offset);
            let length = separator.unwrap_or(self.pending.len());
            if self.size.saturating_add(length) > MAX_FRAME {
                return Err("upstream event exceeds the frame limit".into());
            }
            match separator {
                Some(index) => {
                    let line = self.pending.split_to(index + 1);
                    self.scanned = 0;
                    self.after_cr = line[index] == b'\r';
                    if index == 0 {
                        if let Some(frame) = self.take() {
                            return Ok(Some(frame));
                        }
                    } else {
                        self.line(&line[..index]);
                    }
                }
                None if eof => {
                    let rest = std::mem::take(&mut self.pending);
                    self.scanned = 0;
                    if !rest.is_empty() {
                        self.line(&rest);
                    }
                    return Ok(self.take());
                }
                None => {
                    self.scanned = length;
                    return Ok(None);
                }
            }
        }
    }

    fn line(&mut self, line: &[u8]) {
        self.size += line.len();
        let line = String::from_utf8_lossy(line);
        if line.starts_with(':') {
            self.comments.push(line.into_owned());
            return;
        }
        if let Some((name, value)) = line.split_once(':') {
            let value = value.strip_prefix(' ').unwrap_or(value);
            match name {
                "event" => self.event = value.to_owned(),
                "data" => {
                    if !self.data.is_empty() {
                        self.data.push('\n');
                    }
                    self.data.push_str(value);
                }
                _ => {}
            }
        }
    }

    fn take(&mut self) -> Option<Frame> {
        self.size = 0;
        let frame = Frame {
            event: std::mem::take(&mut self.event),
            data: std::mem::take(&mut self.data),
            comments: std::mem::take(&mut self.comments),
        };
        if frame.data.is_empty() && frame.comments.is_empty() {
            None
        } else {
            Some(frame)
        }
    }
}

fn encode(data: &Value, event: &str) -> Bytes {
    if event.is_empty() {
        return format!("data: {data}\n\n").into();
    }
    format!("event: {event}\ndata: {data}\n\n").into()
}

fn done() -> Bytes {
    Bytes::from_static(b"data: [DONE]\n\n")
}

fn anthropic(event: &str, mut data: Value) -> Bytes {
    data["type"] = json!(event);
    encode(&data, event)
}

pub fn terminal_event(kind: &str) -> bool {
    matches!(
        kind,
        "response.completed" | "response.incomplete" | "response.failed" | "response.cancelled"
    )
}

#[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
enum Part {
    Content,
    Refusal,
    Reasoning,
    Tool,
}

impl Part {
    fn chat_field(self) -> &'static str {
        match self {
            Self::Content => "content",
            Self::Refusal => "refusal",
            Self::Reasoning => "reasoning_content",
            Self::Tool => "arguments",
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, PartialOrd, Ord)]
struct Key(Part, u64, u64);

struct Block {
    index: usize,
    bytes: usize,
    closed: bool,
}

pub struct StreamingResponse {
    protocol: Protocol,
    request_id: String,
    model: String,
    include_usage: bool,
    legacy: bool,
    created: i64,
    started: bool,
    pub response: Value,
    blocks: BTreeMap<Key, Block>,
    pending_arguments: BTreeMap<u64, String>,
    sequence: u64,
}

impl StreamingResponse {
    pub fn new(protocol: Protocol, request_id: &str, model: &str, request: &Value) -> Self {
        Self {
            protocol,
            request_id: request_id.into(),
            model: model.into(),
            include_usage: request["stream_options"]["include_usage"] == true,
            legacy: legacy_functions(request),
            created: Utc::now().timestamp(),
            started: false,
            response: json!({}),
            blocks: BTreeMap::new(),
            pending_arguments: BTreeMap::new(),
            sequence: 0,
        }
    }

    fn chat(
        &self,
        delta: Option<Value>,
        finish: Option<&str>,
        usage: Value,
        logprobs: &Value,
    ) -> Bytes {
        let logprobs = if present(logprobs) {
            json!({"content":logprobs,"refusal":null})
        } else {
            Value::Null
        };
        let choices = delta
            .map(|delta| {
                json!([{
                    "index":0,"delta":delta,"finish_reason":finish,"logprobs":logprobs,
                }])
            })
            .unwrap_or_else(|| json!([]));
        let mut result = json!({
            "id":self.request_id,"object":"chat.completion.chunk","model":self.model,
            "created":self.created,"choices":choices,
        });
        if self.include_usage {
            result["usage"] = usage;
        }
        if let Some(response) = self.response.as_object() {
            copy_fields(
                response,
                result.as_object_mut().expect("chat chunk object"),
                &["service_tier", "system_fingerprint"],
            );
        }
        encode(&result, "")
    }

    fn chat_delta(&self, delta: Value) -> Bytes {
        self.chat(Some(delta), None, Value::Null, &Value::Null)
    }

    fn start(&mut self, frames: &mut Vec<Bytes>) {
        if self.started {
            return;
        }
        self.started = true;
        frames.push(match self.protocol {
            Protocol::Chat => self.chat_delta(json!({"role":"assistant","content":""})),
            _ => anthropic(
                "message_start",
                json!({"message":{
                    "id":self.request_id,"type":"message","role":"assistant","model":self.model,
                    "content":[],"stop_reason":null,"stop_sequence":null,
                    "usage":Usage::messages(&self.response["usage"]),
                }}),
            ),
        });
    }

    fn add(&mut self, key: Key, content: Value, frames: &mut Vec<Bytes>) -> bool {
        if self.blocks.contains_key(&key) {
            return false;
        }
        let index = if self.protocol == Protocol::Chat {
            self.blocks.keys().filter(|key| key.0 == Part::Tool).count()
        } else {
            self.blocks.len()
        };
        self.blocks.insert(
            key,
            Block {
                index,
                bytes: 0,
                closed: false,
            },
        );
        if self.protocol == Protocol::Messages {
            frames.push(anthropic(
                "content_block_start",
                json!({"index":index,"content_block":content}),
            ));
        }
        true
    }

    fn close(&mut self, key: Key, frames: &mut Vec<Bytes>) {
        if let Some(block) = self.blocks.get_mut(&key).filter(|block| !block.closed) {
            block.closed = true;
            if self.protocol == Protocol::Messages {
                frames.push(anthropic(
                    "content_block_stop",
                    json!({"index":block.index}),
                ));
            }
        }
    }

    fn chat_tool(&self, index: usize, delta: Value, item: Option<&Value>) -> Bytes {
        if self.legacy {
            return self.chat_delta(json!({"function_call":delta}));
        }
        let mut tool = json!({"index":index,"function":delta});
        if let Some(item) = item {
            tool["id"] = prefer(&item["call_id"], &item["id"]).clone();
            tool["type"] = json!("function");
        }
        self.chat_delta(json!({"tool_calls":[tool]}))
    }

    fn tool(&mut self, output: u64, item: &Value, frames: &mut Vec<Bytes>) {
        let key = Key(Part::Tool, output, 0);
        let id = prefer(&item["call_id"], &item["id"]);
        let name = field(item, "name");
        if !self.add(
            key,
            json!({"type":"tool_use","id":id,"name":name,"input":{}}),
            frames,
        ) {
            return;
        }
        if self.protocol == Protocol::Chat {
            frames.push(self.chat_tool(
                self.blocks[&key].index,
                json!({"name":name,"arguments":""}),
                Some(item),
            ));
        }
        if let Some(pending) = self.pending_arguments.remove(&output) {
            self.delta(key, &pending, false, &Value::Null, frames);
        }
        let arguments = field(item, "arguments");
        if !arguments.is_empty() {
            self.delta(key, arguments, true, &Value::Null, frames);
        }
    }

    fn arguments(&mut self, output: u64, text: &str, complete: bool, frames: &mut Vec<Bytes>) {
        let key = Key(Part::Tool, output, 0);
        if self.blocks.contains_key(&key) {
            self.delta(key, text, complete, &Value::Null, frames);
        } else {
            let pending = self.pending_arguments.entry(output).or_default();
            if complete {
                pending.clear();
            }
            pending.push_str(text);
        }
    }

    fn text(
        &mut self,
        key: Key,
        text: &str,
        complete: bool,
        logprobs: &Value,
        frames: &mut Vec<Bytes>,
    ) {
        if key.0 == Part::Reasoning && self.protocol == Protocol::Messages {
            return;
        }
        self.add(key, json!({"type":"text","text":""}), frames);
        self.delta(key, text, complete, logprobs, frames);
    }

    fn delta(
        &mut self,
        key: Key,
        text: &str,
        complete: bool,
        logprobs: &Value,
        frames: &mut Vec<Bytes>,
    ) {
        let block = self.blocks.get_mut(&key).expect("stream block");
        let text = if complete {
            text.get(block.bytes..).unwrap_or_default()
        } else {
            text
        };
        if text.is_empty() || block.closed {
            return;
        }
        block.bytes += text.len();
        let index = block.index;
        frames.push(match (self.protocol, key.0) {
            (Protocol::Chat, Part::Tool) => self.chat_tool(index, json!({"arguments":text}), None),
            (Protocol::Chat, part) => self.chat(
                Some(json!({part.chat_field():text})),
                None,
                Value::Null,
                logprobs,
            ),
            (_, Part::Tool) => anthropic(
                "content_block_delta",
                json!({
                    "index":index,"delta":{"type":"input_json_delta","partial_json":text},
                }),
            ),
            _ => anthropic(
                "content_block_delta",
                json!({"index":index,"delta":{"type":"text_delta","text":text}}),
            ),
        });
    }

    fn finish_item(&mut self, index: u64, item: &Value, frames: &mut Vec<Bytes>) {
        match field(item, "type") {
            "function_call" => {
                self.tool(index, item, frames);
                let input = field(item, "arguments");
                self.arguments(
                    index,
                    if input.is_empty() { "{}" } else { input },
                    true,
                    frames,
                );
                self.close(Key(Part::Tool, index, 0), frames);
            }
            "message" => {
                for (content_index, part) in values(&item["content"]).iter().enumerate() {
                    let (kind, name) = match field(part, "type") {
                        "output_text" => (Part::Content, "text"),
                        "refusal" => (Part::Refusal, "refusal"),
                        _ => continue,
                    };
                    let key = Key(kind, index, content_index as u64);
                    self.text(key, field(part, name), true, &part["logprobs"], frames);
                    self.close(key, frames);
                }
            }
            "reasoning" if self.protocol == Protocol::Chat => {
                for (summary_index, part) in values(&item["summary"]).iter().enumerate() {
                    if part["type"] == "summary_text" {
                        self.text(
                            Key(Part::Reasoning, index, summary_index as u64),
                            field(part, "text"),
                            true,
                            &Value::Null,
                            frames,
                        );
                    }
                }
            }
            _ => {}
        }
    }

    fn finish(&mut self, frames: &mut Vec<Bytes>) {
        if matches!(field(&self.response, "status"), "failed" | "cancelled")
            || self.response["error"].is_object()
        {
            let (message, code) = self.error("upstream generation did not complete");
            frames.extend(self.fail(&message, code));
            return;
        }
        self.start(frames);
        let output = values(&self.response["output"]).to_vec();
        for (index, item) in output.iter().enumerate() {
            self.finish_item(index as u64, item, frames);
        }
        let mut keys = self.blocks.keys().copied().collect::<Vec<_>>();
        keys.sort_by_key(|key| self.blocks[key].index);
        for key in keys {
            self.close(key, frames);
        }
        let reason = terminal_reason(
            &self.response,
            self.protocol,
            self.legacy,
            self.blocks.keys().any(|key| key.0 == Part::Tool),
        );
        if self.protocol == Protocol::Chat {
            frames.push(self.chat(Some(json!({})), Some(reason), Value::Null, &Value::Null));
            if self.include_usage {
                frames.push(self.chat(
                    None,
                    None,
                    Usage::chat(&self.response["usage"]),
                    &Value::Null,
                ));
            }
            frames.push(done());
        } else {
            frames.push(anthropic(
                "message_delta",
                json!({
                    "delta":{"stop_reason":reason,"stop_sequence":null},
                    "usage":Usage::messages(&self.response["usage"]),
                }),
            ));
            frames.push(anthropic("message_stop", json!({})));
        }
    }

    fn error(&self, fallback: &str) -> (String, Value) {
        let error = &self.response["error"];
        let message = error["message"]
            .as_str()
            .filter(|message| !message.is_empty())
            .unwrap_or(fallback);
        (message.to_owned(), error["code"].clone())
    }

    pub fn fail(&mut self, message: &str, code: Value) -> Vec<Bytes> {
        let error = error_payload(self.protocol, 502, message, code);
        match self.protocol {
            Protocol::Responses => {
                if !present(&self.response["id"]) {
                    self.response["id"] = json!(self.request_id);
                }
                if !present(&self.response["model"]) {
                    self.response["model"] = json!(self.model);
                }
                if !present(&self.response["output"]) {
                    self.response["output"] = json!([]);
                }
                self.response["object"] = json!("response");
                self.response["status"] = json!("failed");
                self.response["error"] = error["error"].clone();
                vec![encode(
                    &json!({
                        "type":"response.failed","sequence_number":self.sequence.saturating_add(1),"response":self.response,
                    }),
                    "response.failed",
                )]
            }
            Protocol::Chat => vec![encode(&error, ""), done()],
            Protocol::Messages => vec![encode(&error, "error")],
        }
    }

    pub fn feed(&mut self, kind: &str, data: &Value) -> Result<Vec<Bytes>, String> {
        if let Some(sequence) = data["sequence_number"].as_u64() {
            self.sequence = self.sequence.max(sequence);
        }
        if data["response"].is_object() {
            self.response = data["response"].clone();
            if let Some(created) = self.response["created_at"].as_i64() {
                self.created = created;
            }
        }
        let terminal = terminal_event(kind);
        if terminal {
            self.response["status"] = json!(kind.trim_start_matches("response."));
        }
        if kind == "error" {
            self.response["status"] = json!("failed");
            self.response["error"] = data
                .get("error")
                .filter(|error| error.is_object())
                .cloned()
                .unwrap_or_else(
                    || json!({"message":data["message"],"code":data["code"],"type":data["type"]}),
                );
        }
        if self.protocol == Protocol::Responses {
            return Ok(Vec::new());
        }
        if kind == "error" {
            let (message, code) = self.error("upstream returned a stream error");
            return Ok(self.fail(&message, code));
        }
        let mut frames = Vec::new();
        if matches!(kind, "response.created" | "response.in_progress") {
            self.start(&mut frames);
        } else if terminal {
            self.finish(&mut frames);
        } else {
            self.content_event(kind, data, &mut frames)?;
        }
        Ok(frames)
    }

    fn content_event(
        &mut self,
        kind: &str,
        data: &Value,
        frames: &mut Vec<Bytes>,
    ) -> Result<(), String> {
        let index = event_index(data, "output_index")?;
        let complete = kind.ends_with(".done");
        let name = kind
            .rsplit_once('.')
            .map(|(name, _)| name)
            .unwrap_or_default();
        if matches!(
            kind,
            "response.output_item.added" | "response.output_item.done"
        ) && data["item"].is_object()
        {
            self.start(frames);
            if complete {
                self.finish_item(index, &data["item"], frames);
            } else if data["item"]["type"] == "function_call" {
                self.tool(index, &data["item"], frames);
            }
        } else if matches!(
            kind,
            "response.function_call_arguments.delta" | "response.function_call_arguments.done"
        ) {
            self.start(frames);
            let text = event_text(data, if complete { "arguments" } else { "delta" })?;
            self.arguments(index, text, complete, frames);
        } else if complete || kind.ends_with(".delta") {
            let (part, field, index_name) = match name {
                "response.output_text" => (Part::Content, "text", "content_index"),
                "response.refusal" => (Part::Refusal, "refusal", "content_index"),
                "response.reasoning_summary_text" => (Part::Reasoning, "text", "summary_index"),
                "response.reasoning_text" => (Part::Reasoning, "text", "content_index"),
                _ => return Ok(()),
            };
            self.start(frames);
            let key = Key(part, index, event_index(data, index_name)?);
            let text = event_text(data, if complete { field } else { "delta" })?;
            self.text(key, text, complete, &data["logprobs"], frames);
            if complete {
                self.close(key, frames);
            }
        }
        Ok(())
    }
}

fn event_index(data: &Value, name: &str) -> Result<u64, String> {
    match data.get(name) {
        None => Ok(0),
        Some(value) => value
            .as_u64()
            .ok_or_else(|| format!("invalid Responses {name}")),
    }
}

fn event_text<'a>(data: &'a Value, name: &str) -> Result<&'a str, String> {
    if !present(&data[name]) {
        return Ok("");
    }
    data[name]
        .as_str()
        .ok_or_else(|| format!("invalid Responses {name}"))
}
