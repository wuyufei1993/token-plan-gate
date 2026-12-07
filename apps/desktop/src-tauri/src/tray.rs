use tauri::{
    menu::{Menu, MenuItem},
    tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent},
    Manager,
};

use crate::{quit, show_window, DesktopState};

const SUMMARY_WINDOW: &str = "tray-summary";

#[tauri::command]
pub(crate) async fn tray_snapshot(
    state: tauri::State<'_, DesktopState>,
) -> Result<serde_json::Value, String> {
    use serde_json::{json, Value};

    let gateway = match state.runtime.try_lock() {
        Ok(runtime) if runtime.listener.is_some() => {
            let document = runtime.document(&state.store.settings());
            json!({ "status": "running", "address": document["address"] })
        }
        Ok(runtime) if runtime.error.is_some() => json!({ "status": "failed" }),
        Ok(_) => json!({ "status": "stopped" }),
        Err(_) => json!({ "status": "updating" }),
    };
    let usage = match crate::queries::summary(&state.store).await {
        Ok(summary) => json!({
            "reset_at": summary["cycle"]["end"],
            "budget_yuan": summary["budget_yuan"],
            "consumed_yuan": summary["consumed_yuan"],
            "remaining_yuan": summary["remaining_yuan"],
            "remaining_percent": summary["remaining_percent"],
            "request_count": summary["request_count"],
        }),
        Err(error) => {
            eprintln!("无法读取托盘用量：{error}");
            Value::Null
        }
    };
    Ok(json!({ "gateway": gateway, "usage": usage }))
}

#[tauri::command]
pub(crate) fn tray_open_main(app: tauri::AppHandle) {
    if let Some(window) = app.get_webview_window(SUMMARY_WINDOW) {
        let _ = window.hide();
    }
    show_window(&app);
}

pub(crate) fn build(app: &tauri::App) -> tauri::Result<()> {
    let show = MenuItem::with_id(app, "show", "显示窗口", true, None::<&str>)?;
    let start = MenuItem::with_id(app, "start", "启动网关", true, None::<&str>)?;
    let stop = MenuItem::with_id(app, "stop", "停止网关", true, None::<&str>)?;
    let exit = MenuItem::with_id(app, "exit", "退出应用", true, None::<&str>)?;
    let mut tray = TrayIconBuilder::with_id("token-plan-gate")
        .tooltip("TokenPlanGate")
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id().as_ref() {
            "show" => show_window(app),
            "start" | "stop" => {
                let method = if event.id().as_ref() == "start" {
                    "POST"
                } else {
                    "DELETE"
                };
                let app = app.clone();
                tauri::async_runtime::spawn(async move {
                    let state = app.state::<DesktopState>();
                    let _ = state.runtime(&app, method).await;
                });
            }
            "exit" => quit(app.clone()),
            _ => {}
        });

    #[cfg(windows)]
    {
        let menus = windows::TrayMenus::new(app, &show, start, &stop, &exit)?;
        tray = tray
            .show_menu_on_right_click(false)
            .on_tray_icon_event(move |tray, event| menus.handle_event(tray, event));
    }
    #[cfg(not(windows))]
    {
        let menu = Menu::with_items(app, &[&show, &start, &stop, &exit])?;
        tray = tray.menu(&menu).on_tray_icon_event(|tray, event| {
            if matches!(
                event,
                TrayIconEvent::Click {
                    button: MouseButton::Left,
                    button_state: MouseButtonState::Up,
                    ..
                }
            ) {
                show_window(tray.app_handle());
            }
        });
    }

    if let Some(icon) = app.default_window_icon() {
        tray = tray.icon(icon.clone());
    }
    tray.build(app)?;
    Ok(())
}

#[cfg(windows)]
mod windows {
    use std::{
        sync::{atomic::Ordering, Arc, Mutex},
        time::Duration,
    };

    use tauri::{
        tray::TrayIcon, App, Manager, Monitor, PhysicalPosition, PhysicalSize, WebviewUrl,
        WebviewWindow, WebviewWindowBuilder, WindowEvent,
    };
    use windows_sys::Win32::UI::Input::KeyboardAndMouse::GetDoubleClickTime;

    use super::{Menu, MenuItem, MouseButton, MouseButtonState, TrayIconEvent, SUMMARY_WINDOW};
    use crate::{show_window, DesktopState};

    const WIDTH: f64 = 356.0;
    const HEIGHT: f64 = 304.0;
    const GAP: f64 = 8.0;

    #[derive(Default)]
    struct Clicks {
        generation: u64,
        suppress_left_release: bool,
        controls_open: bool,
    }

    #[derive(Clone, Copy)]
    enum Popup {
        Summary {
            cursor: PhysicalPosition<f64>,
            icon: tauri::Rect,
        },
        Controls,
    }

    enum Action {
        OpenWindow,
        OpenPopup { generation: u64, popup: Popup },
        Ignore,
    }

    impl Clicks {
        fn handle(&mut self, event: TrayIconEvent) -> Action {
            let popup = match event {
                TrayIconEvent::DoubleClick {
                    button: MouseButton::Left,
                    ..
                } => {
                    self.generation += 1;
                    self.suppress_left_release = true;
                    return Action::OpenWindow;
                }
                TrayIconEvent::Click {
                    button: MouseButton::Left,
                    button_state: MouseButtonState::Down,
                    ..
                } => {
                    // The tray overflow can close before Windows delivers the last release.
                    self.suppress_left_release = false;
                    self.generation += 1;
                    return Action::Ignore;
                }
                TrayIconEvent::Click {
                    button: MouseButton::Left,
                    button_state: MouseButtonState::Up,
                    position,
                    rect,
                    ..
                } => {
                    if std::mem::take(&mut self.suppress_left_release) {
                        return Action::Ignore;
                    }
                    Popup::Summary {
                        cursor: position,
                        icon: rect,
                    }
                }
                TrayIconEvent::Click {
                    button: MouseButton::Right,
                    button_state: MouseButtonState::Up,
                    ..
                } => Popup::Controls,
                _ => return Action::Ignore,
            };
            self.generation += 1;
            Action::OpenPopup {
                generation: self.generation,
                popup,
            }
        }
    }

    #[derive(Clone)]
    pub(super) struct TrayMenus {
        clicks: Arc<Mutex<Clicks>>,
        summary: WebviewWindow,
        start_menu: Menu<tauri::Wry>,
        stop_menu: Menu<tauri::Wry>,
        start: MenuItem<tauri::Wry>,
    }

    impl TrayMenus {
        pub(super) fn new(
            app: &App,
            show: &MenuItem<tauri::Wry>,
            start: MenuItem<tauri::Wry>,
            stop: &MenuItem<tauri::Wry>,
            exit: &MenuItem<tauri::Wry>,
        ) -> tauri::Result<Self> {
            let summary = WebviewWindowBuilder::new(
                app,
                SUMMARY_WINDOW,
                WebviewUrl::App("tray-summary.html".into()),
            )
            .title("TokenPlanGate 托盘摘要")
            .inner_size(WIDTH, HEIGHT)
            .visible(false)
            .focused(false)
            .decorations(false)
            .resizable(false)
            .skip_taskbar(true)
            .always_on_top(true)
            .build()?;
            let window = summary.clone();
            summary.on_window_event(move |event| {
                if matches!(event, WindowEvent::Focused(false)) {
                    let _ = window.hide();
                }
            });
            Ok(Self {
                clicks: Arc::default(),
                summary,
                start_menu: Menu::with_items(app, &[show, &start, exit])?,
                stop_menu: Menu::with_items(app, &[show, stop, exit])?,
                start,
            })
        }

        fn show_controls(&self, tray: &TrayIcon, state: &DesktopState) -> tauri::Result<()> {
            self.summary.hide()?;
            let running = state
                .runtime
                .try_lock()
                .ok()
                .map(|runtime| runtime.listener.is_some());
            let menu = if running == Some(true) {
                &self.stop_menu
            } else {
                self.start.set_enabled(running == Some(false))?;
                &self.start_menu
            };
            tray.set_menu(Some(menu.clone()))?;
            tray.show_menu()
        }

        fn show_summary(
            &self,
            monitor: &Monitor,
            cursor: PhysicalPosition<f64>,
            icon: tauri::Rect,
        ) -> tauri::Result<()> {
            let work = monitor.work_area();
            let scale = monitor.scale_factor();
            let left = f64::from(work.position.x);
            let top = f64::from(work.position.y);
            let right = left + f64::from(work.size.width);
            let bottom = top + f64::from(work.size.height);
            let gap = GAP * scale;
            let width = (WIDTH * scale).round().min(f64::from(work.size.width));
            let height = (HEIGHT * scale).round().min(f64::from(work.size.height));
            let icon_height = icon.size.to_physical::<f64>(1.0).height;
            let icon_top = if icon_height > 0.0 {
                icon.position.to_physical::<f64>(1.0).y
            } else {
                cursor.y
            };
            let icon_bottom = icon_top + icon_height;
            let x = (cursor.x - width / 2.0).clamp(left, right - width);
            let above = icon_top - height - gap;
            let below = icon_bottom + gap;
            let y = if above >= top || below + height > bottom {
                above
            } else {
                below
            }
            .clamp(top, bottom - height);
            self.summary
                .set_position(PhysicalPosition::new(x.round() as i32, y.round() as i32))?;
            self.summary
                .set_size(PhysicalSize::new(width as u32, height as u32))?;
            self.summary.show()?;
            self.summary.set_focus()
        }

        pub(super) fn handle_event(&self, tray: &TrayIcon, event: TrayIconEvent) {
            let action = self.clicks.lock().unwrap().handle(event);
            match action {
                Action::OpenWindow => {
                    let _ = self.summary.hide();
                    show_window(tray.app_handle());
                }
                Action::OpenPopup { generation, popup } => {
                    let menus = self.clone();
                    let tray = tray.clone();
                    let app = tray.app_handle().clone();
                    let monitor = match popup {
                        Popup::Summary { cursor, .. } => app
                            .monitor_from_point(cursor.x, cursor.y)
                            .ok()
                            .flatten()
                            .or_else(|| app.primary_monitor().ok().flatten()),
                        Popup::Controls => None,
                    };
                    tauri::async_runtime::spawn(async move {
                        if let (Popup::Summary { cursor, .. }, Some(monitor)) = (popup, &monitor) {
                            let work = monitor.work_area();
                            let left = f64::from(work.position.x);
                            let top = f64::from(work.position.y);
                            if (left..left + f64::from(work.size.width)).contains(&cursor.x)
                                && (top..top + f64::from(work.size.height)).contains(&cursor.y)
                            {
                                // Windows dismisses the overflow as soon as the panel takes focus.
                                // Leave time for a second click on an icon inside that flyout.
                                let delay = unsafe { GetDoubleClickTime() };
                                tokio::time::sleep(Duration::from_millis(u64::from(delay))).await;
                            }
                        }
                        let _ = app.run_on_main_thread(move || {
                            let state = tray.app_handle().state::<DesktopState>();
                            {
                                let mut clicks = menus.clicks.lock().unwrap();
                                if clicks.generation != generation
                                    || clicks.controls_open
                                    || state.exiting.load(Ordering::Acquire)
                                {
                                    return;
                                }
                                clicks.controls_open = matches!(popup, Popup::Controls);
                            }
                            let result = match (popup, monitor) {
                                (Popup::Summary { cursor, icon }, Some(monitor)) => {
                                    menus.show_summary(&monitor, cursor, icon)
                                }
                                (Popup::Summary { .. }, None) => Ok(()),
                                (Popup::Controls, _) => menus.show_controls(&tray, &state),
                            };
                            menus.clicks.lock().unwrap().controls_open = false;
                            if let Err(error) = result {
                                eprintln!("无法显示托盘弹窗：{error}");
                            }
                        });
                    });
                }
                Action::Ignore => {}
            }
        }
    }

    #[cfg(test)]
    mod tests {
        use super::*;
        use tauri::Rect;

        #[test]
        fn mouse_buttons_open_distinct_popups_and_double_click_opens_the_window() {
            let mut clicks = Clicks::default();
            let position = PhysicalPosition::new(100.0, 100.0);
            let rect = Rect {
                position: PhysicalPosition::new(100, 100).into(),
                size: PhysicalSize::new(24, 24).into(),
            };
            let release = TrayIconEvent::Click {
                id: "tray-test".into(),
                position,
                rect,
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
            };
            let press = TrayIconEvent::Click {
                id: "tray-test".into(),
                position,
                rect,
                button: MouseButton::Left,
                button_state: MouseButtonState::Down,
            };
            let right_release = TrayIconEvent::Click {
                id: "tray-test".into(),
                position,
                rect,
                button: MouseButton::Right,
                button_state: MouseButtonState::Up,
            };
            let double_click = TrayIconEvent::DoubleClick {
                id: "tray-test".into(),
                position,
                rect,
                button: MouseButton::Left,
            };

            let Action::OpenPopup {
                generation,
                popup: Popup::Summary { .. },
            } = clicks.handle(release.clone())
            else {
                panic!("a single release should open the summary");
            };
            let Action::OpenPopup {
                generation: right_generation,
                popup: Popup::Controls,
            } = clicks.handle(right_release)
            else {
                panic!("right-click should open the controls");
            };
            assert_ne!(generation, right_generation);
            let Action::OpenPopup {
                generation,
                popup: Popup::Summary { .. },
            } = clicks.handle(release.clone())
            else {
                panic!("left-click should open the summary again");
            };
            assert!(matches!(
                clicks.handle(double_click.clone()),
                Action::OpenWindow
            ));
            assert_ne!(clicks.generation, generation);
            assert!(matches!(clicks.handle(release.clone()), Action::Ignore));
            assert!(matches!(
                clicks.handle(release.clone()),
                Action::OpenPopup { .. }
            ));

            assert!(matches!(clicks.handle(double_click), Action::OpenWindow));
            assert!(matches!(clicks.handle(press), Action::Ignore));
            assert!(matches!(clicks.handle(release), Action::OpenPopup { .. }));
        }
    }
}
