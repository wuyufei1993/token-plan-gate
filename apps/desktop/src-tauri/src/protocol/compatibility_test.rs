use std::path::Path;

use axum::extract::Query;
use tokio::net::TcpListener;

use super::*;
use crate::ledger::Store;

const FIXTURE: &str = include_str!("../../../../../contracts/fixtures/protocol-matrix.json");

async fn test_server(router: Router) -> (String, tokio::task::JoinHandle<()>) {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base_url = format!("http://{}", listener.local_addr().unwrap());
    let task = tokio::spawn(async move {
        axum::serve(
            listener,
            router.into_make_service_with_connect_info::<SocketAddr>(),
        )
        .await
        .unwrap();
    });
    (base_url, task)
}

fn test_state() -> DesktopState {
    DesktopState {
        store: Store::open(Path::new(":memory:")).unwrap(),
        http: reqwest::Client::builder()
            .no_proxy()
            .redirect(reqwest::redirect::Policy::none())
            .retry(reqwest::retry::never())
            .build()
            .unwrap(),
        runtime: Default::default(),
        exiting: Default::default(),
    }
}

#[tokio::test]
async fn onboarding_tests_draft_upstream_without_saving() {
    let upstream = Router::new().route(
        "/v1/models",
        get(|headers: HeaderMap| async move {
            if headers[header::AUTHORIZATION] == "Bearer draft-key" {
                (
                    StatusCode::OK,
                    Json(json!({"data": [{"id": "test-model"}]})),
                )
            } else {
                (
                    StatusCode::UNAUTHORIZED,
                    Json(json!({"error": {"message": "invalid wrong-key"}})),
                )
            }
        }),
    );
    let (url, task) = test_server(upstream).await;
    let state = test_state();
    let saved = state.store.settings().document("gateway");
    let mut draft = json!({"upstream": {
        "base_url": format!("{url}/v1"),
        "api_key": "draft-key",
        "timeout_seconds": 3,
        "extra_body": {},
    }});
    assert!(state.test_upstream(&draft).await.is_ok());
    assert_eq!(state.store.settings().document("gateway"), saved);

    draft["upstream"]["api_key"] = json!("wrong-key");
    let error = state.test_upstream(&draft).await.err().unwrap();
    assert_eq!(error.code, "upstream_error");
    assert_eq!(error.message, "invalid ••••");
    assert_eq!(state.store.settings().document("gateway"), saved);
    task.abort();
}

async fn summary(store: &Store, request_id: String) -> Value {
    store
        .call(move |connection| {
            let raw: String = connection
                .query_row(
                    "SELECT summary FROM requests WHERE request_id = ?",
                    [&request_id],
                    |row| row.get(0),
                )
                .map_err(crate::ledger::as_error)?;
            serde_json::from_str(&raw).map_err(crate::ledger::as_error)
        })
        .await
        .unwrap()
}

fn check_events(body: &str, request_id: &str, expected: &Value) {
    let mut decoder = Frames::default();
    for chunk in body.as_bytes().chunks(11) {
        decoder.push(Bytes::copy_from_slice(chunk));
    }
    let mut events = Vec::new();
    while let Some(frame) = decoder.next(true).unwrap() {
        if !frame.data.is_empty() {
            let data = match frame.data.as_str() {
                "[DONE]" => json!("[DONE]"),
                data => serde_json::from_str(&data.replace(request_id, "$request_id")).unwrap(),
            };
            events.push(json!({"event":frame.event,"data":data}));
        }
    }
    assert_eq!(&json!(events), expected);
}

#[tokio::test]
async fn protocol_matrix_through_local_http() {
    let fixture: Value = serde_json::from_str(FIXTURE).unwrap();
    let actual = fixture["actual_model"].as_str().unwrap();
    let alias = fixture["alias"].as_str().unwrap();
    let state = test_state();
    let store = state.store.clone();
    let http = state.http.clone();
    let active = ActiveRequests::default();
    let (local, local_task) = test_server(tracked_router(state, active.clone())).await;

    for case in fixture["cases"].as_array().unwrap() {
        for streamed in [false, true] {
            let response = fixture["upstream_reply"].clone();
            let events = fixture["upstream_events"].as_array().unwrap().clone();
            let mut expected = case["expected_upstream"].clone();
            expected["stream"] = json!(streamed);
            let actual_model = actual.to_owned();
            let upstream = Router::new()
                .route("/v1/models", get(move |Query(query): Query<HashMap<String, String>>| {
                    let actual = actual_model.clone();
                    async move {
                        Json(if query.get("after").is_none() {
                            json!({"data":[{"id":"another"}],"has_more":true,"last_id":"another"})
                        } else {
                            assert_eq!(query["after"], "another");
                            json!({"data":[{"id":"another"},{"id":actual}]})
                        })
                    }
                }))
                .route("/v1/responses", post(move |headers: HeaderMap, Json(payload): Json<Value>| async move {
                    assert_eq!(headers[header::AUTHORIZATION], "Bearer upstream-key");
                    assert_eq!(payload, expected);
                    if !streamed {
                        assert_eq!(headers[header::ACCEPT], JSON_TYPE);
                        return Json(response).into_response();
                    }
                    assert_eq!(headers[header::ACCEPT], SSE_TYPE);
                    let heartbeat = Ok::<_, std::convert::Infallible>(Bytes::from_static(b": heartbeat\r\n\r\n"));
                    let pieces = std::iter::once(heartbeat).chain(events.into_iter().enumerate().map(|(index, event)| {
                        let kind = event["type"].as_str().unwrap();
                        let data = event.to_string();
                        let body = if index == 2 {
                            let (left, right) = data.split_once(',').unwrap();
                            format!("event: {kind}\r\ndata: {left},\r\ndata: {right}\r\n\r\n")
                        } else {
                            format!("event: {kind}\ndata: {data}\n\n")
                        };
                        Ok(Bytes::from(body))
                    }));
                    ([(header::CONTENT_TYPE, SSE_TYPE)], Body::from_stream(stream::iter(pieces))).into_response()
                }));
            let (upstream_url, upstream_task) = test_server(upstream).await;
            let mut settings = store.settings();
            settings.gateway.base_url = format!("{upstream_url}/v1/");
            settings.gateway.upstream_key = "upstream-key".into();
            settings.gateway.gateway_key = "gateway-key".into();
            settings.gateway.extra_body = fixture["extra_body"].clone();
            settings.models.allowed_models = vec![actual.into()];
            settings
                .models
                .model_aliases
                .insert(alias.into(), actual.into());
            store.update(settings).await.unwrap();

            let path = case["path"].as_str().unwrap();
            let mut request = case["request"].clone();
            request["stream"] = json!(streamed);
            let messages = case["protocol"] == "messages";
            let authorization = if messages {
                ("x-api-key", "gateway-key")
            } else {
                ("authorization", "Bearer gateway-key")
            };
            let reply = http
                .post(format!("{local}{path}"))
                .header(authorization.0, authorization.1)
                .header(header::COOKIE, "secret=synthetic")
                .json(&request)
                .send()
                .await
                .unwrap();
            assert_eq!(reply.status(), reqwest::StatusCode::OK);
            let request_id = header_text(
                reply.headers(),
                if messages {
                    "request-id"
                } else {
                    "x-request-id"
                },
            )
            .unwrap()
            .to_owned();
            if streamed {
                assert_eq!(reply.headers()["x-accel-buffering"], "no");
            }
            let body = reply.text().await.unwrap();
            active.drain().await;
            if streamed {
                check_events(&body, &request_id, &case["expected_events"]);
            } else {
                let body: Value =
                    serde_json::from_str(&body.replace(&request_id, "$request_id")).unwrap();
                assert_eq!(body, case["expected_reply"]);
            }
            let summary = summary(&store, request_id).await;
            assert_eq!(summary["protocol"], case["protocol"]);
            assert_eq!(summary["model"], actual);
            assert_eq!(summary["requested_model"], alias);
            assert_eq!(summary["status"], "completed");
            assert_eq!(summary["input_tokens"], 1000);
            assert_eq!(summary["output_tokens"], 200);
            assert_eq!(summary["cached_tokens"], 400);
            assert_eq!(summary["reasoning_tokens"], 17);
            assert_eq!(summary["total_tokens"], 1200);
            assert_eq!(summary["first_token_ms"].is_u64(), streamed);
            upstream_task.abort();
        }
    }
    local_task.abort();
}

#[tokio::test]
async fn stream_without_terminal_or_forced_shutdown_keeps_usage() {
    let first = Bytes::from_static(
        b"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"usage\":{\"input_tokens\":23}}}\n\n",
    );
    let upstream = Router::new()
        .route(
            "/models",
            get(|| async { Json(json!({"data":[{"id":"actual"}]})) }),
        )
        .route(
            "/responses",
            post(move |Json(payload): Json<Value>| {
                let first = first.clone();
                async move {
                    let pending = payload["metadata"]["hold_stream"] == true;
                    let start =
                        stream::once(async move { Ok::<_, std::convert::Infallible>(first) });
                    let body = if pending {
                        Body::from_stream(start.chain(stream::pending()))
                    } else {
                        let done = Bytes::from_static(b"data: [DONE]\n\n");
                        Body::from_stream(start.chain(stream::once(async move { Ok(done) })))
                    };
                    ([(header::CONTENT_TYPE, SSE_TYPE)], body)
                }
            }),
        );
    let (upstream, upstream_task) = test_server(upstream).await;
    let state = test_state();
    let store = state.store.clone();
    let http = state.http.clone();
    let mut settings = store.settings();
    settings.gateway.base_url = upstream;
    settings.gateway.gateway_key = "gateway-key".into();
    settings.models.allowed_models = vec!["actual".into()];
    store.update(settings).await.unwrap();
    let active = ActiveRequests::default();
    let (local, local_task) = test_server(tracked_router(state, active.clone())).await;

    for (hold_stream, expected) in [(false, "failed"), (true, "incomplete")] {
        let mut reply = http
            .post(format!("{local}/v1/responses"))
            .bearer_auth("gateway-key")
            .json(&json!({"model":"actual","stream":true,"metadata":{"hold_stream":hold_stream}}))
            .send()
            .await
            .unwrap();
        assert_eq!(reply.status(), StatusCode::OK);
        let id = reply.headers()["x-request-id"].to_str().unwrap().to_owned();
        if hold_stream {
            assert!(reply.chunk().await.unwrap().is_some());
            active.cancel();
        }
        let text = tokio::time::timeout(Duration::from_secs(3), reply.text())
            .await
            .unwrap()
            .unwrap();
        if !hold_stream {
            assert!(text.contains("response.failed"));
        }
        let summary = summary(&store, id).await;
        assert_eq!(summary["status"], expected);
        assert_eq!(summary["input_tokens"], 23);
        assert_eq!(summary["http_status"], 200);
    }
    upstream_task.abort();
    local_task.abort();
}

#[tokio::test]
async fn downstream_disconnect_keeps_upstream_terminal_usage() {
    let upstream = Router::new().route(
        "/responses",
        post(|| async {
            (
                [(header::CONTENT_TYPE, SSE_TYPE)],
                "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":23,\"output_tokens\":2}}}\n\n",
            )
        }),
    );
    let (upstream, upstream_task) = test_server(upstream).await;
    let state = test_state();
    let response = state
        .http
        .post(format!("{upstream}/responses"))
        .send()
        .await
        .unwrap();
    let store = state.store.clone();
    let active = ActiveRequests::default();
    let listener = Listener {
        desktop: state,
        active: active.clone(),
        model_cache: Default::default(),
    };
    let request = Request::new(Body::empty());
    let mut generation =
        Generation::new(Protocol::Responses, &request, &store.settings().retention);
    generation.model = "actual".to_owned();
    generation.stream = true;
    let id = generation.request_id.clone();
    let adapter = StreamingResponse::new(Protocol::Responses, &id, "actual", &Value::Null);
    let result = stream_response(
        &listener,
        generation,
        response,
        adapter,
        Value::Null,
        tokio::time::Instant::now() + Duration::from_secs(3),
    );
    drop(result);
    tokio::time::timeout(Duration::from_secs(3), active.drain())
        .await
        .unwrap();
    let summary = summary(&store, id).await;
    assert_eq!(summary["status"], "client_disconnected");
    assert_eq!(summary["input_tokens"], 23);
    assert_eq!(summary["output_tokens"], 2);
    upstream_task.abort();
}
