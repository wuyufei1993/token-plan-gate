use std::{
    collections::{HashMap, HashSet},
    io::{self, Write},
    net::SocketAddr,
    time::{Duration, Instant},
};

use axum::{
    body::Body,
    extract::{ConnectInfo, Request, State},
    http::{header, HeaderMap, HeaderValue, StatusCode, Version},
    response::{IntoResponse, Response},
    routing::{get, post},
    Json, Router,
};
use bytes::{Bytes, BytesMut};
use futures_util::{stream, StreamExt};
use serde_json::{json, Value};
use subtle::ConstantTimeEq;
use tokio::sync::{mpsc, watch, Mutex};

use crate::{
    config::{Gateway, Retention},
    protocol::{self, terminal_event, Frame, Frames, Protocol, StreamingResponse, Usage},
    DesktopState,
};

#[cfg(test)]
#[path = "protocol/compatibility_test.rs"]
mod tests;

const REQUEST_LIMIT: usize = 64 * 1024 * 1024;
const MODEL_LIST_LIMIT: usize = 16 * 1024 * 1024;
const JSON_TYPE: &str = "application/json";
const SSE_TYPE: &str = "text/event-stream";
const UPSTREAM_STATUS_CODES: &[u16] = &[400, 401, 403, 404, 413, 422, 429, 503, 529];

#[derive(Clone)]
pub struct ActiveRequests {
    count: watch::Sender<usize>,
    stop: watch::Sender<bool>,
}

impl Default for ActiveRequests {
    fn default() -> Self {
        let (count, _) = watch::channel(0);
        let (stop, _) = watch::channel(false);
        Self { count, stop }
    }
}

impl ActiveRequests {
    fn track(&self) -> ActiveRequest {
        self.count.send_modify(|count| *count += 1);
        ActiveRequest(self.clone())
    }

    pub fn cancel(&self) {
        self.stop.send_replace(true);
    }

    pub async fn drain(&self) {
        let mut updates = self.count.subscribe();
        while *updates.borrow_and_update() != 0 {
            if updates.changed().await.is_err() {
                break;
            }
        }
    }
}

struct ActiveRequest(ActiveRequests);

impl Drop for ActiveRequest {
    fn drop(&mut self) {
        self.0.count.send_modify(|count| *count -= 1);
    }
}

struct ModelCache {
    base_url: String,
    upstream_key: String,
    expires_at: Instant,
    models: Vec<Value>,
}

#[derive(Clone)]
struct Listener {
    desktop: DesktopState,
    active: ActiveRequests,
    model_cache: std::sync::Arc<Mutex<Option<ModelCache>>>,
}

impl Listener {
    async fn catalog(&self, gateway: &Gateway, refresh: bool) -> Result<Vec<Value>, UpstreamError> {
        let mut cache = self.model_cache.lock().await;
        if !refresh {
            if let Some(cache) = cache.as_ref().filter(|cache| {
                cache.expires_at > Instant::now()
                    && cache.base_url == gateway.base_url
                    && cache.upstream_key == gateway.upstream_key
            }) {
                return Ok(cache.models.clone());
            }
        }
        let models = fetch_models(&self.desktop.http, gateway).await?;
        *cache = Some(ModelCache {
            base_url: gateway.base_url.clone(),
            upstream_key: gateway.upstream_key.clone(),
            expires_at: Instant::now() + Duration::from_secs(30),
            models: models.clone(),
        });
        Ok(models)
    }
}

pub fn tracked_router(state: DesktopState, active: ActiveRequests) -> Router {
    Router::new()
        .route("/healthz", get(|| async { Json(json!({"ok":true})) }))
        .route("/models", get(public_models))
        .route("/v1/models", get(public_models))
        .route("/responses", post(responses))
        .route("/v1/responses", post(responses))
        .route("/chat/completions", post(chat))
        .route("/v1/chat/completions", post(chat))
        .route("/messages", post(messages))
        .route("/v1/messages", post(messages))
        .with_state(Listener {
            desktop: state,
            active,
            model_cache: Default::default(),
        })
}

pub(crate) async fn models(
    client: &reqwest::Client,
    gateway: &Gateway,
) -> Result<Vec<Value>, String> {
    fetch_models(client, gateway)
        .await
        .map_err(|error| error.message)
}

fn upstream(
    client: &reqwest::Client,
    gateway: &Gateway,
    path: &str,
    stream: bool,
) -> reqwest::RequestBuilder {
    let endpoint = format!("{}{path}", gateway.base_url.trim_end_matches('/'));
    let method = if path == "/models" {
        reqwest::Method::GET
    } else {
        reqwest::Method::POST
    };
    client
        .request(method, endpoint)
        .bearer_auth(&gateway.upstream_key)
        .header(header::ACCEPT, if stream { SSE_TYPE } else { JSON_TYPE })
        .timeout(Duration::from_secs_f64(gateway.timeout))
}

struct UpstreamError {
    status: u16,
    message: String,
    code: Value,
    usage: Option<Usage>,
}

impl UpstreamError {
    fn unavailable(message: impl Into<String>) -> Self {
        Self {
            status: 502,
            message: message.into(),
            code: Value::Null,
            usage: None,
        }
    }

    async fn from_response(response: reqwest::Response, scope: &str) -> Self {
        let code = response.status().as_u16();
        let status = if UPSTREAM_STATUS_CODES.contains(&code) {
            code
        } else {
            502
        };
        let default_message = format!("upstream {scope} HTTP {code}");
        let data = read_bytes(response.bytes_stream(), 64 * 1024)
            .await
            .ok()
            .and_then(|body| serde_json::from_slice::<Value>(&body).ok())
            .unwrap_or(Value::Null);
        let error = data
            .get("error")
            .filter(|error| error.is_object())
            .unwrap_or(&data);
        Self {
            status,
            message: error["message"]
                .as_str()
                .filter(|message| !message.is_empty())
                .unwrap_or(&default_message)
                .to_owned(),
            code: error
                .get("code")
                .filter(|value| !value.is_null())
                .cloned()
                .unwrap_or(json!(code)),
            usage: Usage::read(&data["usage"]),
        }
    }
}

async fn fetch_models(
    client: &reqwest::Client,
    gateway: &Gateway,
) -> Result<Vec<Value>, UpstreamError> {
    let mut models = Vec::new();
    let mut ids = HashSet::new();
    let mut cursors = HashSet::new();
    let mut after = None::<String>;
    for _ in 0..50 {
        let mut request = upstream(client, gateway, "/models", false);
        if let Some(cursor) = &after {
            request = request.query(&[("after", cursor)]);
        }
        let response = request.send().await.map_err(|error| {
            UpstreamError::unavailable(upstream_failure("upstream /models unreachable", error))
        })?;
        if !response.status().is_success() {
            return Err(UpstreamError::from_response(response, "/models").await);
        }
        let body = read_bytes(response.bytes_stream(), MODEL_LIST_LIMIT)
            .await
            .map_err(|_| UpstreamError::unavailable("unable to read upstream /models"))?;
        let document: Value = serde_json::from_slice(&body)
            .map_err(|_| UpstreamError::unavailable("上游模型列表格式无效"))?;
        let items = document["data"]
            .as_array()
            .ok_or_else(|| UpstreamError::unavailable("上游模型列表格式无效"))?;
        models.extend(
            items
                .iter()
                .filter(|item| {
                    item["id"]
                        .as_str()
                        .is_some_and(|id| !id.is_empty() && ids.insert(id.to_owned()))
                })
                .cloned(),
        );
        if document["has_more"] != true {
            return Ok(models);
        }
        let next = document["last_id"]
            .as_str()
            .filter(|next| !next.is_empty() && cursors.insert(next.to_string()))
            .ok_or_else(|| UpstreamError::unavailable("上游模型列表分页无效"))?;
        after = Some(next.to_owned());
    }
    Err(UpstreamError::unavailable("上游模型列表分页超限"))
}

fn upstream_failure(context: &str, error: reqwest::Error) -> String {
    if error.is_timeout() {
        format!("{context}: timed out")
    } else {
        format!("{context}: {}", error.without_url())
    }
}

fn authorized(headers: &HeaderMap, key: &str) -> bool {
    if key.is_empty() {
        return false;
    }
    let authorization = header_text(headers, header::AUTHORIZATION.as_str()).unwrap_or("");
    let bearer = authorization
        .split_once(' ')
        .filter(|(scheme, _)| scheme.eq_ignore_ascii_case("bearer"))
        .map(|(_, credential)| credential.trim())
        .unwrap_or("");
    let api_key = header_text(headers, "x-api-key").unwrap_or("");
    bool::from(bearer.as_bytes().ct_eq(key.as_bytes()) | api_key.as_bytes().ct_eq(key.as_bytes()))
}

async fn public_models(State(listener): State<Listener>, headers: HeaderMap) -> Response {
    let settings = listener.desktop.store.settings();
    let anthropic =
        header_text(&headers, "anthropic-version").is_some_and(|version| !version.is_empty());
    let protocol = if anthropic {
        Protocol::Messages
    } else {
        Protocol::Responses
    };
    if !authorized(&headers, &settings.gateway.gateway_key) {
        return error_response(protocol, 401, "invalid gateway api key", Value::Null);
    }
    let models = match listener.catalog(&settings.gateway, true).await {
        Ok(models) => models,
        Err(error) => return error_response(protocol, error.status, &error.message, error.code),
    };
    let enabled = settings
        .models
        .allowed_models
        .iter()
        .map(String::as_str)
        .collect::<HashSet<_>>();
    let mut data = models
        .into_iter()
        .filter(|model| model["id"].as_str().is_some_and(|id| enabled.contains(id)))
        .collect::<Vec<_>>();
    let index = data
        .iter()
        .filter_map(|model| {
            model["id"]
                .as_str()
                .map(|id| (id.to_owned(), model.clone()))
        })
        .collect::<HashMap<_, _>>();
    for (alias, id) in &settings.models.model_aliases {
        let existing = data.iter().position(|model| model["id"] == alias.as_str());
        if let Some(model) = index.get(id) {
            let mut model = model.clone();
            model["id"] = json!(alias);
            if let Some(index) = existing {
                data[index] = model;
            } else {
                data.push(model);
            }
        } else if let Some(index) = existing {
            data.remove(index);
        }
    }
    let body = if anthropic {
        let data = data
            .into_iter()
            .map(|model| {
                json!({
                    "id":model["id"], "type":"model", "display_name":model["id"],
                    "created_at":"1970-01-01T00:00:00Z",
                })
            })
            .collect::<Vec<_>>();
        json!({"first_id":data.first().map(|model| &model["id"]),
            "last_id":data.last().map(|model| &model["id"]),"has_more":false,"data":data})
    } else {
        json!({"object":"list","data":data})
    };
    ([(header::CACHE_CONTROL, "no-store")], Json(body)).into_response()
}

fn error_response(protocol: Protocol, status: u16, message: &str, code: Value) -> Response {
    (
        StatusCode::from_u16(status).unwrap_or(StatusCode::BAD_GATEWAY),
        Json(protocol::error_payload(protocol, status, message, code)),
    )
        .into_response()
}

async fn responses(State(state): State<Listener>, request: Request) -> Response {
    generate(state, request, Protocol::Responses).await
}

async fn chat(State(state): State<Listener>, request: Request) -> Response {
    generate(state, request, Protocol::Chat).await
}

async fn messages(State(state): State<Listener>, request: Request) -> Response {
    generate(state, request, Protocol::Messages).await
}

enum ReadError {
    TooLarge,
    Interrupted,
}

async fn read_bytes<E>(
    body: impl futures_util::Stream<Item = Result<Bytes, E>>,
    limit: usize,
) -> Result<Bytes, ReadError> {
    futures_util::pin_mut!(body);
    let mut result = BytesMut::new();
    while let Some(chunk) = body.next().await {
        let chunk = chunk.map_err(|_| ReadError::Interrupted)?;
        if chunk.len() > limit - result.len() {
            return Err(ReadError::TooLarge);
        }
        result.extend_from_slice(&chunk);
    }
    Ok(result.freeze())
}

fn header_text<'a>(headers: &'a HeaderMap, key: &str) -> Option<&'a str> {
    headers.get(key).and_then(|value| value.to_str().ok())
}

fn redact_headers(headers: &HeaderMap) -> Vec<(&str, String)> {
    let sensitive = [
        "authorization",
        "cookie",
        "cookie2",
        "token",
        "secret",
        "password",
        "credential",
        "key",
        "apikey",
    ];
    headers
        .iter()
        .map(|(name, value)| {
            let name = name.as_str();
            let value = if name.split(['_', '-']).any(|word| sensitive.contains(&word)) {
                "[已隐藏]".to_owned()
            } else {
                String::from_utf8_lossy(value.as_bytes()).into_owned()
            };
            (name, value)
        })
        .collect()
}

fn version(version: Version) -> &'static str {
    match version {
        Version::HTTP_10 => "HTTP/1.0",
        Version::HTTP_2 => "HTTP/2",
        Version::HTTP_3 => "HTTP/3",
        _ => "HTTP/1.1",
    }
}

#[derive(Default)]
struct Capture {
    bytes: Vec<u8>,
    limit: usize,
    truncated: bool,
}

impl Capture {
    fn new(limit: usize) -> Self {
        Self {
            limit,
            ..Self::default()
        }
    }

    fn push(&mut self, input: &[u8]) {
        if self.limit == 0 {
            return;
        }
        let len = input.len().min(self.limit - self.bytes.len());
        self.bytes.extend_from_slice(&input[..len]);
        self.truncated |= len < input.len();
    }

    fn captured(&self) -> Value {
        if self.limit == 0 {
            return Value::Null;
        }
        json!(String::from_utf8_lossy(&self.bytes))
    }

    fn json(&mut self, value: &Value) -> Value {
        if self.limit == 0 {
            return Value::Null;
        }
        let _ = serde_json::to_writer(&mut *self, value);
        if self.truncated {
            self.captured()
        } else {
            value.clone()
        }
    }
}

impl Write for Capture {
    fn write(&mut self, bytes: &[u8]) -> io::Result<usize> {
        self.push(bytes);
        Ok(bytes.len())
    }

    fn flush(&mut self) -> io::Result<()> {
        Ok(())
    }
}

struct Generation {
    protocol: Protocol,
    request_id: String,
    requested_model: String,
    model: String,
    stream: bool,
    started: Instant,
    first_token_ms: Option<u64>,
    client_ip: Option<String>,
    request: Value,
    capture_limit: usize,
    response_protocol: &'static str,
}

impl Generation {
    fn new(protocol: Protocol, request: &Request, retention: &Retention) -> Self {
        let capture_limit = if retention.body_days == 0 || retention.body_max_bytes == 0 {
            0
        } else {
            retention.capture_max_bytes
        };
        let headers = request.headers();
        let protocol_version = version(request.version());
        Self {
            protocol,
            request_id: protocol.request_id(),
            requested_model: String::new(),
            model: String::new(),
            stream: false,
            started: Instant::now(),
            first_token_ms: None,
            client_ip: request
                .extensions()
                .get::<ConnectInfo<SocketAddr>>()
                .map(|peer| peer.0.ip().to_string()),
            request: json!({
                "method":request.method().as_str(), "path":request.uri().path(),
                "protocol":protocol_version, "headers":redact_headers(headers),
                "content_type":header_text(headers, header::CONTENT_TYPE.as_str()),
                "content_length":header_text(headers, header::CONTENT_LENGTH.as_str()),
                "body":null,
            }),
            capture_limit,
            response_protocol: protocol_version,
        }
    }

    fn duration_ms(&self) -> u64 {
        self.started.elapsed().as_millis() as u64
    }

    fn capture_request(&mut self, raw: &[u8]) {
        let mut capture = Capture::new(self.capture_limit / 2);
        capture.push(raw);
        self.request["body"] = capture.captured();
        self.request["truncated"] = json!(capture.truncated);
    }

    fn response_headers(&self, headers: &mut HeaderMap, content_type: &'static str) {
        headers.insert(header::CONTENT_TYPE, HeaderValue::from_static(content_type));
        headers.insert(
            self.protocol.request_id_header(),
            HeaderValue::from_str(&self.request_id).expect("valid request ID"),
        );
    }

    async fn error(
        self,
        state: &DesktopState,
        status: u16,
        message: &str,
        code: Value,
    ) -> Response {
        let response = protocol::error_payload(self.protocol, status, message, code);
        self.respond(state, status, "failed", response, None).await
    }

    async fn respond(
        self,
        state: &DesktopState,
        http_status: u16,
        status: &str,
        body: Value,
        usage: Option<Usage>,
    ) -> Response {
        let status_code = StatusCode::from_u16(http_status).unwrap_or(StatusCode::BAD_GATEWAY);
        let mut response = (status_code, Json(&body)).into_response();
        self.response_headers(response.headers_mut(), JSON_TYPE);
        self.record(
            state,
            http_status,
            status,
            &body,
            usage,
            response.headers(),
            None,
        )
        .await;
        response
    }

    async fn record(
        self,
        state: &DesktopState,
        http_status: u16,
        status: &str,
        body: &Value,
        usage: Option<Usage>,
        headers: &HeaderMap,
        sse: Option<Capture>,
    ) {
        let duration_ms = self.duration_ms();
        let error = body["error"]
            .as_str()
            .or_else(|| body["error"]["message"].as_str())
            .map(|message| message.chars().take(500).collect::<String>());
        let summary = json!({
            "request_id":self.request_id, "ts":crate::ledger::now(),
            "requested_model":self.requested_model, "model":self.model,
            "protocol":self.protocol.name(), "status":status, "stream":self.stream, "error":error,
            "client_ip":self.client_ip, "http_status":http_status, "duration_ms":duration_ms,
            "first_token_ms":self.first_token_ms, "usage_reported":usage.is_some(),
            "input_tokens":usage.map(|usage| usage.input), "output_tokens":usage.map(|usage| usage.output),
            "cached_tokens":usage.map(|usage| usage.cached), "reasoning_tokens":usage.map(|usage| usage.reasoning),
            "total_tokens":usage.map(|usage| usage.total),
        });
        let mut capture = Capture::new(self.capture_limit / if sse.is_some() { 4 } else { 2 });
        let response_body = capture.json(body);
        let detail = json!({
            "client_ip":self.client_ip, "duration_ms":duration_ms, "first_token_ms":self.first_token_ms,
            "request":self.request, "response":{
                "http_status":http_status, "protocol":self.response_protocol, "headers":redact_headers(headers),
                "content_type":header_text(headers, header::CONTENT_TYPE.as_str()),
                "usage_reported":usage.is_some(), "body":response_body, "truncated":capture.truncated,
                "sse":sse.map(|capture| json!({"text":capture.captured(),"truncated":capture.truncated})),
            },
        });
        if let Err(error) = state.store.record(summary, detail).await {
            eprintln!("failed to record inference {}: {error}", self.request_id);
        }
    }
}

async fn generate(listener: Listener, request: Request, protocol: Protocol) -> Response {
    let state = &listener.desktop;
    let settings = state.store.settings();
    let gateway = &settings.gateway;
    let mut generation = Generation::new(protocol, &request, &settings.retention);
    if !authorized(request.headers(), &gateway.gateway_key) {
        return generation
            .error(state, 401, "invalid gateway api key", Value::Null)
            .await;
    }
    let raw = match read_bytes(request.into_body().into_data_stream(), REQUEST_LIMIT).await {
        Ok(bytes) => bytes,
        Err(ReadError::TooLarge) => {
            return generation
                .error(state, 413, "request body too large", Value::Null)
                .await
        }
        Err(ReadError::Interrupted) => {
            return generation
                .error(state, 400, "unable to read request body", Value::Null)
                .await
        }
    };
    generation.capture_request(&raw);
    let body: Value = match serde_json::from_slice::<Value>(&raw) {
        Ok(body) if body.is_object() => body,
        Ok(_) => {
            return generation
                .error(state, 400, "request body must be an object", Value::Null)
                .await
        }
        Err(error) => {
            return generation
                .error(
                    state,
                    400,
                    &format!("bad request body: {error}"),
                    Value::Null,
                )
                .await
        }
    };
    generation.stream = match body.get("stream") {
        Some(value) if !value.is_boolean() => {
            return generation
                .error(state, 400, "stream must be a boolean", Value::Null)
                .await
        }
        Some(value) => value == true,
        None => false,
    };
    let public_model = match body["model"].as_str().filter(|model| !model.is_empty()) {
        Some(model) => model,
        None => {
            return generation
                .error(state, 400, "model is required", Value::Null)
                .await
        }
    };
    generation.requested_model = public_model.to_owned();
    let model = settings
        .models
        .model_aliases
        .get(public_model)
        .map(String::as_str)
        .unwrap_or(public_model);
    if !settings
        .models
        .allowed_models
        .iter()
        .any(|allowed| allowed == model)
    {
        generation.model = public_model.to_owned();
        return generation
            .error(
                state,
                404,
                &format!("model is not allowed: {public_model}"),
                json!("model_not_found"),
            )
            .await;
    }
    generation.model = model.to_owned();
    match listener.catalog(gateway, false).await {
        Ok(catalog) if catalog.iter().any(|item| item["id"] == model) => {}
        Ok(_) => {
            return generation
                .error(
                    state,
                    404,
                    &format!("model is unavailable upstream: {public_model}"),
                    json!("model_not_found"),
                )
                .await
        }
        Err(_) => {
            return generation
                .error(
                    state,
                    502,
                    "unable to verify upstream model availability",
                    Value::Null,
                )
                .await
        }
    }
    let converted = match protocol::upstream_payload(protocol, &body, model, &gateway.extra_body) {
        Ok(payload) => payload,
        Err(error) => {
            return generation
                .error(
                    state,
                    400,
                    &format!("bad request body: {error}"),
                    Value::Null,
                )
                .await
        }
    };
    let deadline = tokio::time::Instant::now() + Duration::from_secs_f64(gateway.timeout);
    let response = upstream(&state.http, gateway, "/responses", generation.stream)
        .json(&converted)
        .send()
        .await;
    let response = match response {
        Ok(response) if response.status().is_success() => response,
        Ok(response) => {
            let error = UpstreamError::from_response(response, "/responses").await;
            let body = protocol::error_payload(protocol, error.status, &error.message, error.code);
            return generation
                .respond(state, error.status, "failed", body, error.usage)
                .await;
        }
        Err(error) => {
            return generation
                .error(
                    state,
                    502,
                    &upstream_failure("upstream unreachable", error),
                    Value::Null,
                )
                .await
        }
    };
    if generation.stream {
        if !header_text(response.headers(), header::CONTENT_TYPE.as_str()).is_some_and(|value| {
            value
                .split(';')
                .next()
                .is_some_and(|mime| mime.trim().eq_ignore_ascii_case(SSE_TYPE))
        }) {
            return generation
                .error(
                    state,
                    502,
                    "upstream did not return an event stream",
                    Value::Null,
                )
                .await;
        }
        let adapter = StreamingResponse::new(protocol, &generation.request_id, public_model, &body);
        return stream_response(&listener, generation, response, adapter, body, deadline);
    }
    json_response(state, generation, response, &body).await
}

fn response_error(body: &Value) -> (&str, Value) {
    let message = body["error"]["message"]
        .as_str()
        .filter(|message| !message.is_empty())
        .unwrap_or("upstream generation did not complete");
    (message, body["error"]["code"].clone())
}

async fn json_response(
    state: &DesktopState,
    generation: Generation,
    response: reqwest::Response,
    request: &Value,
) -> Response {
    let http_status = response.status().as_u16();
    let bytes = match read_bytes(response.bytes_stream(), REQUEST_LIMIT).await {
        Ok(bytes) => bytes,
        Err(_) => {
            return generation
                .error(state, 502, "upstream read failed", Value::Null)
                .await
        }
    };
    let body: Value = match serde_json::from_slice::<Value>(&bytes) {
        Ok(body) if body.is_object() => body,
        _ => {
            return generation
                .error(state, 502, "invalid upstream response", Value::Null)
                .await
        }
    };
    let status = body["status"]
        .as_str()
        .filter(|status| !status.is_empty())
        .unwrap_or_else(|| {
            if body["error"].is_null() {
                "completed"
            } else {
                "failed"
            }
        });
    let usage = Usage::read(&body["usage"]);
    if matches!(status, "failed" | "cancelled")
        && (generation.protocol != Protocol::Responses || body["id"].is_null())
    {
        let (message, code) = response_error(&body);
        let response = protocol::error_payload(generation.protocol, 502, message, code);
        return generation
            .respond(state, 502, status, response, usage)
            .await;
    }
    match protocol::outward_response(
        generation.protocol,
        &body,
        &generation.request_id,
        &generation.requested_model,
        request,
    ) {
        Ok(response) => {
            generation
                .respond(state, http_status, status, response, usage)
                .await
        }
        Err(error) => {
            let response = protocol::error_payload(generation.protocol, 502, &error, Value::Null);
            generation
                .respond(state, 502, "failed", response, usage)
                .await
        }
    }
}

fn stream_response(
    listener: &Listener,
    generation: Generation,
    response: reqwest::Response,
    adapter: StreamingResponse,
    request: Value,
    deadline: tokio::time::Instant,
) -> Response {
    let (sender, receiver) = mpsc::channel::<Bytes>(2);
    let output = stream::unfold(receiver, |mut receiver| async {
        receiver
            .recv()
            .await
            .map(|frame| (Ok::<_, std::convert::Infallible>(frame), receiver))
    });
    let mut result = Response::new(Body::from_stream(output));
    let headers = result.headers_mut();
    generation.response_headers(headers, SSE_TYPE);
    headers.insert(header::CACHE_CONTROL, HeaderValue::from_static("no-cache"));
    headers.insert("x-accel-buffering", HeaderValue::from_static("no"));

    let state = listener.desktop.clone();
    let active = listener.active.track();
    let headers = headers.clone();
    let mut output = StreamOutput {
        sender,
        capture: Capture::new(generation.capture_limit / 4),
        deadline,
        disconnected: false,
        write_timeout: false,
        stop: listener.active.stop.subscribe(),
        stopped: false,
    };
    // The upstream must reach its terminal event even when the downstream drops the response body.
    tokio::spawn(async move {
        let result = read_stream(response, generation, adapter, &mut output).await;
        let (generation, adapter, interruption) = result;
        let usage = Usage::read(&adapter.response["usage"]);
        let status = if output.stopped {
            "incomplete"
        } else if output.disconnected || output.sender.is_closed() {
            "client_disconnected"
        } else if interruption.is_some() {
            "failed"
        } else {
            adapter.response["status"].as_str().unwrap_or("failed")
        };
        let mut body = if generation.protocol == Protocol::Responses || interruption.is_some() {
            adapter.response.clone()
        } else if matches!(
            adapter.response["status"].as_str(),
            Some("failed" | "cancelled")
        ) {
            let (message, code) = response_error(&adapter.response);
            protocol::error_payload(generation.protocol, 502, message, code)
        } else {
            protocol::outward_response(
                generation.protocol,
                &adapter.response,
                &generation.request_id,
                &generation.requested_model,
                &request,
            )
            .unwrap_or_else(|_| adapter.response.clone())
        };
        if let Some(message) = interruption {
            body["status"] = json!(if output.stopped {
                "incomplete"
            } else {
                "failed"
            });
            body["error"] = json!({"message":message});
        }
        let StreamOutput {
            sender, capture, ..
        } = output;
        generation
            .record(&state, 200, status, &body, usage, &headers, Some(capture))
            .await;
        drop(sender);
        drop(active);
    });
    result
}

struct StreamOutput {
    sender: mpsc::Sender<Bytes>,
    capture: Capture,
    deadline: tokio::time::Instant,
    disconnected: bool,
    write_timeout: bool,
    stop: watch::Receiver<bool>,
    stopped: bool,
}

impl StreamOutput {
    async fn emit(&mut self, frame: Bytes) {
        self.capture.push(&frame);
        if !self.disconnected && !self.write_timeout && !self.stopped {
            let result = tokio::select! {
                _ = self.stop.wait_for(|stop| *stop) => {
                    self.stopped = true;
                    return;
                }
                result = tokio::time::timeout_at(self.deadline, self.sender.send(frame)) => result,
            };
            match result {
                Ok(Ok(())) => {}
                Ok(Err(_)) => self.disconnected = true,
                Err(_) => self.write_timeout = true,
            }
        }
    }
}

async fn read_stream(
    response: reqwest::Response,
    mut generation: Generation,
    mut adapter: StreamingResponse,
    output: &mut StreamOutput,
) -> (Generation, StreamingResponse, Option<String>) {
    let upstream = response.bytes_stream();
    futures_util::pin_mut!(upstream);
    let mut decoder = Frames::default();
    let mut eof = false;
    let result = 'read: loop {
        output.stopped |= *output.stop.borrow();
        if output.stopped {
            break 'read Err("gateway shutdown interrupted the stream".to_owned());
        }
        match decoder.next(eof) {
            Ok(Some(frame)) => {
                match process_frame(frame, &mut generation, &mut adapter, output).await {
                    Ok(StreamProgress::More) => {}
                    Ok(StreamProgress::Terminal) => break 'read Ok(()),
                    Ok(StreamProgress::Done) => {
                        break 'read Err("upstream stream ended before completion".into())
                    }
                    Err(error) => break 'read Err(error),
                }
            }
            Ok(None) if eof => break 'read Err("upstream stream ended before completion".into()),
            Err(error) => break 'read Err(error),
            Ok(None) => {
                let chunk = tokio::select! {
                    _ = output.stop.wait_for(|stop| *stop) => {
                        output.stopped = true;
                        continue;
                    }
                    next = upstream.next() => next,
                    _ = output.sender.closed(), if !output.disconnected => {
                        output.disconnected = true;
                        continue;
                    }
                };
                match chunk {
                    Some(Ok(chunk)) => decoder.push(chunk),
                    Some(Err(error)) => {
                        break 'read Err(upstream_failure("upstream stream interrupted", error))
                    }
                    None => eof = true,
                }
            }
        }
    };
    let interruption = result.err().or_else(|| {
        if output.stopped {
            Some("gateway shutdown interrupted the stream".to_owned())
        } else {
            output
                .write_timeout
                .then(|| "downstream stream timed out".to_owned())
        }
    });
    if let Some(message) = &interruption {
        for frame in adapter.fail(message, Value::Null) {
            output.emit(frame).await;
        }
    }
    (generation, adapter, interruption)
}

enum StreamProgress {
    More,
    Terminal,
    Done,
}

async fn process_frame(
    mut frame: Frame,
    generation: &mut Generation,
    adapter: &mut StreamingResponse,
    output: &mut StreamOutput,
) -> Result<StreamProgress, String> {
    if frame.data == "[DONE]" {
        return Ok(StreamProgress::Done);
    }
    let decoded = serde_json::from_str::<Value>(&frame.data)
        .ok()
        .filter(Value::is_object);
    let kind = decoded
        .as_ref()
        .and_then(|data| data["type"].as_str())
        .filter(|kind| !kind.is_empty())
        .unwrap_or(&frame.event)
        .to_owned();
    if generation.protocol == Protocol::Responses {
        if frame.event.is_empty() && !kind.is_empty() {
            frame.event.clone_from(&kind);
        }
        output.emit(frame.passthrough()).await;
    }
    let Some(data) = decoded else {
        return Ok(StreamProgress::More);
    };
    if kind.is_empty() {
        return Ok(StreamProgress::More);
    }
    if generation.first_token_ms.is_none() && kind.ends_with(".delta") {
        generation.first_token_ms = Some(generation.duration_ms());
    }
    for frame in adapter.feed(&kind, &data)? {
        output.emit(frame).await;
    }
    if terminal_event(&kind) || kind == "error" {
        return Ok(StreamProgress::Terminal);
    }
    Ok(StreamProgress::More)
}
