#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod config;
mod inference;
mod ledger;
mod pricing;
mod protocol;
mod queries;
mod secrets;
mod startup;
mod tray;

use std::{
    collections::BTreeMap,
    net::{IpAddr, SocketAddr},
    path::PathBuf,
    sync::{
        atomic::{AtomicBool, Ordering},
        Arc,
    },
    time::{Duration, Instant},
};

use axum::Router;
use config::Settings;
use ledger::Store;
use serde::Serialize;
use serde_json::{json, Value};
use tauri::{AppHandle, Emitter, Manager, WebviewWindow};
use tokio::{
    net::TcpListener,
    sync::{oneshot, Mutex},
    task::JoinHandle,
};

#[derive(Clone)]
pub(crate) struct DesktopState {
    pub(crate) store: Store,
    pub(crate) http: reqwest::Client,
    runtime: Arc<Mutex<Runtime>>,
    exiting: Arc<AtomicBool>,
}

#[derive(Default)]
struct Runtime {
    listener: Option<Running>,
    error: Option<String>,
}

struct Running {
    stop: oneshot::Sender<()>,
    task: JoinHandle<()>,
    active: inference::ActiveRequests,
    started: Instant,
}

impl Running {
    async fn stop(self) {
        let Self {
            stop,
            mut task,
            active,
            ..
        } = self;
        let _ = stop.send(());
        let graceful = tokio::time::timeout(Duration::from_secs(15), async {
            let _ = (&mut task).await;
            active.drain().await;
        })
        .await;
        if graceful.is_err() {
            active.cancel();
            let _ = tokio::time::timeout(Duration::from_secs(2), active.drain()).await;
            task.abort();
        }
    }
}

impl DesktopState {
    fn new(data: PathBuf) -> Result<Self, String> {
        std::fs::create_dir_all(&data).map_err(ledger::as_error)?;
        let http = reqwest::Client::builder()
            .redirect(reqwest::redirect::Policy::none())
            .retry(reqwest::retry::never())
            .build()
            .map_err(ledger::as_error)?;
        Ok(Self {
            store: Store::open(&data.join("ledger.sqlite3"))?,
            http,
            runtime: Arc::default(),
            exiting: Arc::default(),
        })
    }

    async fn bind(settings: &Settings) -> Result<TcpListener, String> {
        let gateway = &settings.gateway;
        let ip = gateway.host.parse::<IpAddr>().map_err(ledger::as_error)?;
        TcpListener::bind(SocketAddr::new(ip, gateway.port))
            .await
            .map_err(|error| format!("无法监听 {}:{}。{error}", gateway.host, gateway.port))
    }

    fn start_listener(&self, listener: TcpListener) -> Running {
        let active = inference::ActiveRequests::default();
        let router: Router = inference::tracked_router(self.clone(), active.clone());
        let (stop, shutdown) = oneshot::channel();
        let task = tokio::spawn(async move {
            let server = axum::serve(
                listener,
                router.into_make_service_with_connect_info::<SocketAddr>(),
            );
            if let Err(error) = server
                .with_graceful_shutdown(async {
                    let _ = shutdown.await;
                })
                .await
            {
                eprintln!("推理监听失败：{error}");
            }
        });
        Running {
            stop,
            task,
            active,
            started: Instant::now(),
        }
    }

    async fn runtime(&self, app: &AppHandle, method: &str) -> Result<Value, ApiError> {
        let mut runtime = self.runtime.lock().await;
        let mut settings = self.store.settings();
        match method {
            "POST" => {
                if self.exiting.load(Ordering::Acquire) {
                    return Err(ApiError::bad("应用正在退出"));
                }
                if !settings.run_on_open {
                    settings.run_on_open = true;
                    self.store
                        .update(settings.clone())
                        .await
                        .map_err(ApiError::internal)?;
                }
                if runtime.listener.is_none() {
                    match Self::bind(&settings).await {
                        Ok(listener) => {
                            runtime.listener = Some(self.start_listener(listener));
                            runtime.error = None;
                        }
                        Err(error) => runtime.error = Some(error),
                    }
                }
            }
            "DELETE" => {
                if settings.run_on_open {
                    settings.run_on_open = false;
                    self.store
                        .update(settings.clone())
                        .await
                        .map_err(ApiError::internal)?;
                }
                if let Some(running) = runtime.listener.take() {
                    running.stop().await;
                }
                runtime.error = None;
            }
            "GET" => {}
            _ => return Err(ApiError::missing()),
        }
        let value = runtime.document(&settings);
        if method != "GET" {
            let _ = app.emit_to("main", "gateway-status", &value);
        }
        Ok(value)
    }

    async fn save_section(
        &self,
        app: &AppHandle,
        section: &str,
        body: Value,
    ) -> Result<Value, ApiError> {
        let mut runtime = self.runtime.lock().await;
        let mut settings = self.store.settings();
        let previous = settings.document(section).ok_or_else(ApiError::missing)?;
        if body["revision"] != previous["revision"] {
            return Err(ApiError {
                code: "conflict",
                message: "配置已被修改，请重新载入后再保存".into(),
            });
        }
        let value = body
            .get("value")
            .filter(|value| value.is_object())
            .ok_or_else(|| ApiError::bad("配置值须为对象"))?;
        let previous_address = (settings.gateway.host.clone(), settings.gateway.port);
        settings.apply(section, value).map_err(ApiError::bad)?;

        let address_changed =
            previous_address != (settings.gateway.host.clone(), settings.gateway.port);
        let first_bind = if address_changed && runtime.listener.is_some() {
            Some(Self::bind(&settings).await.map_err(ApiError::bad)?)
        } else {
            None
        };
        self.store
            .update(settings.clone())
            .await
            .map_err(ApiError::internal)?;

        if let Some(listener) = first_bind {
            let previous = runtime.listener.replace(self.start_listener(listener));
            if let Some(running) = previous {
                tokio::spawn(running.stop());
            }
        }
        if address_changed {
            runtime.error = None;
            let _ = app.emit_to("main", "gateway-status", runtime.document(&settings));
        }
        if section == "retention" {
            let store = self.store.clone();
            tokio::spawn(async move {
                let _ = store.prune().await;
            });
        }
        Ok(settings.document(section).expect("validated section"))
    }

    async fn test_upstream(&self, value: &Value) -> Result<Value, ApiError> {
        let mut settings = self.store.settings();
        let upstream = value
            .get("upstream")
            .filter(|upstream| upstream.is_object())
            .ok_or_else(|| ApiError::bad("请填写上游连接配置"))?;
        settings
            .apply("gateway", &json!({"upstream": upstream}))
            .map_err(ApiError::bad)?;
        let gateway = &settings.gateway;
        if gateway.upstream_key.is_empty() {
            return Err(ApiError::bad("请填写上游 API Key"));
        }
        inference::models(&self.http, gateway)
            .await
            .map_err(|message| ApiError {
                code: "upstream_error",
                message: message.replace(&gateway.upstream_key, "••••"),
            })?;
        Ok(json!({"ok": true}))
    }
}

impl Runtime {
    fn document(&self, settings: &Settings) -> Value {
        let host = &settings.gateway.host;
        let port = settings.gateway.port;
        let connect_host = match host.as_str() {
            "0.0.0.0" => "127.0.0.1",
            "::" => "::1",
            _ => host,
        };
        let address = connect_host
            .parse::<IpAddr>()
            .map(|ip| SocketAddr::new(ip, port).to_string())
            .unwrap_or_else(|_| format!("{host}:{port}"));
        json!({"running": self.listener.is_some(), "host":host, "port":port,
            "address": format!("http://{address}"), "error":self.error,
            "uptime_seconds": self.listener.as_ref().map(|running| running.started.elapsed().as_secs())})
    }
}

#[derive(Serialize)]
struct ApiError {
    code: &'static str,
    message: String,
}

impl ApiError {
    fn bad(message: impl Into<String>) -> Self {
        Self {
            code: "invalid_request",
            message: message.into(),
        }
    }

    fn missing() -> Self {
        Self {
            code: "not_found",
            message: "没有此管理操作".into(),
        }
    }

    fn internal(message: String) -> Self {
        eprintln!("桌面管理操作失败：{message}");
        Self {
            code: "server_error",
            message: "操作未保存，请检查用户数据目录".into(),
        }
    }
}

#[tauri::command]
async fn admin_request(
    window: WebviewWindow,
    method: String,
    path: String,
    body: Option<Value>,
) -> Result<Value, ApiError> {
    if window.label() != "main" {
        return Err(ApiError {
            code: "forbidden",
            message: "管理操作只能在主窗口打开".into(),
        });
    }
    let app = window.app_handle();
    let state = app.state::<DesktopState>();
    let body = body.unwrap_or(Value::Null);
    if body.to_string().len() > 1024 * 1024 {
        return Err(ApiError::bad("配置请求超过 1 MiB"));
    }
    let (path, query) = path.split_once('?').unwrap_or((&path, ""));
    let parameters: Vec<(String, String)> = url::form_urlencoded::parse(query.as_bytes())
        .into_owned()
        .collect();
    let query: BTreeMap<_, _> = parameters.iter().cloned().collect();
    let method = method.to_uppercase();
    match (method.as_str(), path) {
        ("GET", "/admin/onboarding") => {
            Ok(json!({"pending": state.store.settings().onboarding_pending}))
        }
        ("POST", "/admin/onboarding/test-upstream") => state.test_upstream(&body).await,
        ("POST", "/admin/onboarding/finish") => {
            let _lock = state.runtime.lock().await;
            let mut settings = state.store.settings();
            if settings.onboarding_pending {
                settings.onboarding_pending = false;
                state
                    .store
                    .update(settings)
                    .await
                    .map_err(ApiError::internal)?;
            }
            Ok(json!({"pending": false}))
        }
        (verb, "/admin/runtime") => state.runtime(app, verb).await,
        ("GET", "/admin/gateway-key") => {
            Ok(json!({"key":state.store.settings().gateway.gateway_key}))
        }
        ("GET", "/admin/models") => inference::models(&state.http, &state.store.settings().gateway)
            .await
            .map(|items| json!({"items":items}))
            .map_err(|message| ApiError {
                code: "upstream_error",
                message,
            }),
        ("GET", "/admin/price-catalog") => {
            let models = parameters
                .into_iter()
                .filter(|(key, _)| key == "model")
                .map(|(_, value)| value)
                .collect::<Vec<_>>();
            Ok(pricing::catalog(
                &models,
                query.get("search").map(String::as_str).unwrap_or_default(),
            ))
        }
        ("GET", "/admin/clock") => Ok(json!({"now": chrono::Local::now().to_rfc3339()})),
        ("GET", "/admin/summary") => queries::summary(&state.store)
            .await
            .map_err(ApiError::internal),
        ("GET", "/admin/trends") => queries::trends(&state.store)
            .await
            .map_err(ApiError::internal),
        ("GET", "/admin/requests") => queries::requests(&state.store, query)
            .await
            .map_err(ApiError::bad),
        ("GET", "/admin/pricing") => Ok(state.store.settings().pricing),
        ("GET", "/admin/settings/autostart") | ("PUT", "/admin/settings/autostart") => {
            let exe = current_exe()?;
            if method == "PUT" {
                if body["enabled"]
                    .as_bool()
                    .ok_or_else(|| ApiError::bad("请选择启动状态"))?
                {
                    startup::enable(startup::ENTRY_NAME, &exe).map_err(ApiError::bad)?;
                } else {
                    startup::disable(startup::ENTRY_NAME).map_err(ApiError::bad)?;
                }
            }
            startup_status(&exe)
        }
        ("GET", section) if section.starts_with("/admin/settings/") => state
            .store
            .settings()
            .document(&section["/admin/settings/".len()..])
            .ok_or_else(ApiError::missing),
        ("PUT", section) if section.starts_with("/admin/settings/") => {
            state
                .save_section(app, &section["/admin/settings/".len()..], body)
                .await
        }
        ("GET", request) if request.starts_with("/admin/requests/") => {
            let id = request["/admin/requests/".len()..].trim();
            queries::request(&state.store, id.into())
                .await
                .map_err(ApiError::internal)?
                .ok_or_else(ApiError::missing)
        }
        _ => Err(ApiError::missing()),
    }
}

fn show_window(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.unminimize();
        let _ = window.show();
        let _ = window.set_focus();
    }
}

/// 当前程序的绝对路径。开机启动项必须指向它，否则升级或移动后会启动旧版本。
fn current_exe() -> Result<String, ApiError> {
    let path = std::env::current_exe()
        .map_err(|error| ApiError::bad(format!("无法确定应用程序路径：{error}")))?;
    Ok(path.display().to_string())
}

fn startup_status(exe: &str) -> Result<Value, ApiError> {
    let status = startup::status(startup::ENTRY_NAME, exe).map_err(ApiError::bad)?;
    Ok(json!({"enabled":status.enabled, "pending":status.pending, "blocked":status.blocked}))
}

/// 修正登录项，使其指向当前程序。
///
/// 这里只处理历史遗留，**不改变用户的开机启动选择**：
///
/// 1. 旧版本以管理员身份运行过，把登录项写进了 `HKLM`。那条记录只有提权才删得掉，
///    普通权限的「关闭」会一直失败。当前进程恰好有权限时清掉它即可；用户若仍想要
///    开机启动，会在设置页看到开关已关闭后自行打开。没有权限则保留，由设置页提示。
/// 2. 安装包升级会改动可执行文件位置，`HKCU` 条目仍指向旧路径时登录后会启动一个
///    已经消失的程序。此时只改路径，不动「任务管理器」里的开关状态。
fn refresh_entry(exe: &str) {
    match startup::status(startup::ENTRY_NAME, exe) {
        Ok(status) if status.pending.is_some() => {
            if let Err(error) = startup::remove_machine_wide(startup::ENTRY_NAME) {
                eprintln!("无法清理系统级开机启动项：{error}");
            }
        }
        Ok(status) if status.enabled => {
            if let Err(error) = startup::repoint(startup::ENTRY_NAME, exe) {
                eprintln!("无法更新开机启动路径：{error}");
            }
        }
        Ok(_) => {}
        Err(error) => eprintln!("无法读取开机启动状态：{error}"),
    }
}

fn quit(app: AppHandle) {
    let state = app.state::<DesktopState>().inner().clone();
    if state.exiting.swap(true, Ordering::AcqRel) {
        return;
    }
    tauri::async_runtime::spawn(async move {
        let mut runtime = state.runtime.lock().await;
        if let Some(running) = runtime.listener.take() {
            running.stop().await;
        }
        let _ = state
            .store
            .call(|connection| {
                connection
                    .execute_batch("PRAGMA wal_checkpoint(TRUNCATE);")
                    .map_err(ledger::as_error)
            })
            .await;
        app.exit(0);
    });
}

fn main() {
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_single_instance::init(|app, _, _| {
            show_window(app)
        }))
        .invoke_handler(tauri::generate_handler![
            admin_request,
            tray::tray_snapshot,
            tray::tray_open_main
        ])
        .setup(|app| {
            let data_dir = app.path().app_local_data_dir()?;
            let state = DesktopState::new(data_dir).map_err(std::io::Error::other)?;
            let settings = state.store.settings();
            app.manage(state.clone());
            let handle = app.handle().clone();
            tray::build(app)?;
            if let Ok(exe) = std::env::current_exe() {
                refresh_entry(&exe.display().to_string());
            }
            if !std::env::args().any(|arg| arg == "--tray") {
                show_window(app.handle());
            }
            tauri::async_runtime::spawn(async move {
                if settings.run_on_open {
                    let _ = state.runtime(&handle, "POST").await;
                }
                let mut interval = tokio::time::interval(Duration::from_secs(300));
                loop {
                    interval.tick().await;
                    if state.exiting.load(Ordering::Acquire) {
                        break;
                    }
                    if let Err(error) = state.store.prune().await {
                        eprintln!("账本清理失败：{error}");
                    }
                }
            });
            Ok(())
        })
        .on_window_event(|window, event| {
            if let tauri::WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .build(tauri::generate_context!())
        .expect("could not initialize TokenPlanGate desktop");
    app.run(|app, event| {
        if let tauri::RunEvent::ExitRequested { api, .. } = event {
            let state = app.state::<DesktopState>();
            if !state.exiting.load(Ordering::Acquire) {
                api.prevent_exit();
                quit(app.clone());
            }
        }
    });
}
