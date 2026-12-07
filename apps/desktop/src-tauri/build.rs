fn main() {
    tauri_build::try_build(tauri_build::Attributes::new().app_manifest(
        tauri_build::AppManifest::new().commands(&[
            "admin_request",
            "tray_snapshot",
            "tray_open_main",
        ]),
    ))
    .expect("could not build Tauri resources");
}
