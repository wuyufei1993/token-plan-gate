//! 开机启动登记。
//!
//! 桌面版以 `currentUser` 模式安装，登录项只写 `HKCU` 的 `Run` 键。写入
//! `HKLM` 需要管理员权限：应用若曾经以提权身份运行，`HKLM` 里会留下一条
//! 普通权限删不掉的同名登录项，关闭操作会静默失败。因此这里只操作当前用户
//! 的键，并把提权遗留当作需要显式提示的状态上报，而不是假装关闭成功。

#[cfg(windows)]
mod platform {
    use windows_registry::{Key, CURRENT_USER, LOCAL_MACHINE};
    use windows_result::Error;

    const RUN_KEY: &str = r"SOFTWARE\Microsoft\Windows\CurrentVersion\Run";
    const STARTUP_APPROVED_KEY: &str =
        r"SOFTWARE\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run";
    /// 登录项在「任务管理器 → 启动应用」里被启用时的标志位。
    ///
    /// Windows 的 `StartupApproved\Run` 值是 12 字节：首字节区分启用（`0x02`）与
    /// 禁用（`0x03`），后 8 字节是禁用时间戳。启用时清掉时间戳，避免旧的禁用时间
    /// 让条目继续被挡住。
    const STARTUP_APPROVED_ENABLED: [u8; 12] = [0x02, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0];
    /// Windows 用 `ERROR_FILE_NOT_FOUND` 和 `ERROR_PATH_NOT_FOUND` 表示键或值不存在。
    const MISSING: [i32; 2] = [0x8007_0002u32 as i32, 0x8007_0003u32 as i32];

    fn is_missing(error: &Error) -> bool {
        MISSING.contains(&error.code().0)
    }

    fn root(local_machine: bool) -> &'static Key {
        if local_machine {
            LOCAL_MACHINE
        } else {
            CURRENT_USER
        }
    }

    /// 读取登录项的命令行，不存在时返回 `None`。
    pub(super) fn read(name: &str, local_machine: bool) -> Result<Option<String>, String> {
        match root(local_machine).open(RUN_KEY).and_then(|key| key.get_string(name)) {
            Ok(command) => Ok(Some(command)),
            Err(error) if is_missing(&error) => Ok(None),
            Err(error) => Err(format!("无法读取开机启动项：{error}")),
        }
    }

    /// 只写登录项，不改「任务管理器」里的开关状态。
    ///
    /// 登录路径变化时用它改写条目，避免覆盖用户在任务管理器里手动设置的禁用。
    pub(super) fn write(name: &str, command: &str, local_machine: bool) -> Result<(), String> {
        root(local_machine)
            .options()
            .write()
            .create()
            .open(RUN_KEY)
            .and_then(|key| key.set_string(name, command))
            .map_err(|error| format!("无法写入开机启动项：{error}"))
    }

    /// `StartupApproved` 的首字节为 `0x02` 表示启用，`0x03` 表示禁用。
    /// 返回 `None` 表示没有这条记录，Windows 默认按启用处理。
    pub(super) fn approved(name: &str) -> Result<Option<bool>, String> {
        let value = match CURRENT_USER.open(STARTUP_APPROVED_KEY) {
            Ok(key) => match key.get_value(name) {
                Ok(value) => value,
                Err(error) if is_missing(&error) => return Ok(None),
                Err(error) => return Err(format!("无法读取启动开关状态：{error}")),
            },
            Err(error) if is_missing(&error) => return Ok(None),
            Err(error) => return Err(format!("无法读取启动开关状态：{error}")),
        };
        let bytes: &[u8] = &value;
        Ok(Some(bytes.first().is_none_or(|first| *first != 0x03)))
    }

    /// 打开可写的注册表键。
    ///
    /// `Key::open` 只申请读权限，用它调用 `remove_value` 会得到「拒绝访问」。
    fn open_for_write(root: &Key, path: &str) -> std::result::Result<Key, Error> {
        root.options().write().open(path)
    }

    fn clear_value(root: &Key, path: &str, name: &str) -> Result<(), String> {
        match open_for_write(root, path) {
            Ok(key) => match key.remove_value(name) {
                Ok(()) => Ok(()),
                Err(error) if is_missing(&error) => Ok(()),
                Err(error) => Err(format!("无法删除开机启动项：{error}")),
            },
            Err(error) if is_missing(&error) => Ok(()),
            Err(error) => Err(format!("无法删除开机启动项：{error}")),
        }
    }

    /// 删除当前用户的登录项，连同启动开关记录。
    ///
    /// 提权的 `HKLM` 条目和它一起删不掉，会原样保留，因此不能谎报成功。
    /// 顺序上先删开关记录再删 `Run` 值：`Run` 值消失是「已关闭」的唯一依据，
    /// 放在最后删可以让中途失败时状态仍然是「开」，不会出现开关记录已丢、
    /// 条目还在的半残状态。
    pub(super) fn remove(name: &str) -> Result<(), String> {
        clear_value(CURRENT_USER, STARTUP_APPROVED_KEY, name)?;
        clear_value(CURRENT_USER, RUN_KEY, name)
    }

    /// 清理提权运行留下的 `HKLM` 条目，用于安装包和卸载程序。
    pub(super) fn remove_machine_wide(name: &str) -> Result<(), String> {
        clear_value(LOCAL_MACHINE, STARTUP_APPROVED_KEY, name)?;
        clear_value(LOCAL_MACHINE, RUN_KEY, name)
    }

    /// 把登录项标记为已启用，避免它被「任务管理器」里旧的禁用状态挡住。
    ///
    /// 只在用户显式开启时调用；改写登录路径时不能调，否则会覆盖用户的禁用选择。
    pub(super) fn mark_enabled(name: &str) -> Result<(), String> {
        let key = CURRENT_USER
            .options()
            .write()
            .create()
            .open(STARTUP_APPROVED_KEY)
            .map_err(|error| format!("无法记录启动开关状态：{error}"))?;
        key.set_bytes(
            name,
            windows_registry::Type::Bytes,
            &STARTUP_APPROVED_ENABLED,
        )
        .map_err(|error| format!("无法记录启动开关状态：{error}"))
    }

    /// 测试用：拿到 `StartupApproved` 的可写句柄，模拟任务管理器的禁用操作。
    #[cfg(test)]
    pub(super) fn startup_approved_for_test() -> Key {
        CURRENT_USER
            .options()
            .write()
            .create()
            .open(STARTUP_APPROVED_KEY)
            .unwrap()
    }
}

#[cfg(not(windows))]
mod platform {
    pub(super) fn read(_name: &str, _local_machine: bool) -> Result<Option<String>, String> {
        Ok(None)
    }
    pub(super) fn approved(_name: &str) -> Result<Option<bool>, String> {
        Ok(None)
    }
    pub(super) fn write(_name: &str, _command: &str, _local_machine: bool) -> Result<(), String> {
        Err("当前系统不支持开机启动".into())
    }
    pub(super) fn mark_enabled(_name: &str) -> Result<(), String> {
        Ok(())
    }
    pub(super) fn remove(_name: &str) -> Result<(), String> {
        Ok(())
    }
    pub(super) fn remove_machine_wide(_name: &str) -> Result<(), String> {
        Ok(())
    }
}

/// 登录项的注册表值名，同时用于卸载程序的清理。
pub(crate) const ENTRY_NAME: &str = "TokenPlanGate";

/// 登录后由托盘启动，不再弹出主窗口。
pub(crate) const TRAY_ARGUMENT: &str = "--tray";

/// 开机启动的当前状态。
///
/// `pending` 表示注册表里还有本程序删不掉的提权残留，需要用户以管理员身份处理。
/// `blocked` 表示条目存在，但被「任务管理器 → 启动应用」禁用了，登录时不会启动。
pub(crate) struct Status {
    pub(crate) enabled: bool,
    pub(crate) pending: Option<String>,
    pub(crate) blocked: bool,
}

/// 拼出登录项命令行。路径必须加引号，否则含空格的安装目录会被拆成两条参数。
pub(crate) fn command_line(exe: &str) -> String {
    format!("\"{exe}\" {TRAY_ARGUMENT}")
}

fn command_for(exe: &str) -> Result<String, String> {
    if !std::path::Path::new(exe).is_absolute() {
        return Err(format!("应用路径无效，无法设置开机启动：{exe}"));
    }
    Ok(command_line(exe))
}

/// 用户显式开启开机启动。
///
/// `Run` 值写入成功就代表开机启动已生效；`StartupApproved` 只影响「任务管理器」
/// 里的开关状态，写不进去不该把成功改成失败。
pub(crate) fn enable(entry: &str, exe: &str) -> Result<(), String> {
    let command = command_for(exe)?;
    platform::write(entry, &command, false)?;
    if let Err(error) = platform::mark_enabled(entry) {
        eprintln!("无法记录启动开关状态：{error}");
    }
    Ok(())
}

/// 修正已存在登录项的路径，但不动「任务管理器」里的开关状态。
///
/// 安装包升级会改变可执行文件位置。这里只改 `Run` 值：用户若在任务管理器里手动
/// 禁用过本程序，不能被这次改写顺手改回启用。
pub(crate) fn repoint(entry: &str, exe: &str) -> Result<(), String> {
    let command = command_for(exe)?;
    platform::write(entry, &command, false)
}

/// 取消开机启动。删除失败必须上报，不能静默当作成功。
pub(crate) fn disable(entry: &str) -> Result<(), String> {
    platform::remove(entry)
}

/// 读出真实状态，并判断注册表里是否还有本程序删不掉的提权残留。
pub(crate) fn status(entry: &str, exe: &str) -> Result<Status, String> {
    let current_user = platform::read(entry, false)?;
    let machine_wide = platform::read(entry, true)?;
    let expected = command_line(exe);

    if let Some(command) = &machine_wide {
        let pending = if command == &expected {
            "检测到需要管理员权限才能取消的系统级开机启动项。".to_string()
        } else {
            format!("检测到指向旧版程序的系统级开机启动项：{command}")
        };
        return Ok(Status {
            enabled: true,
            pending: Some(pending),
            blocked: false,
        });
    }

    Ok(Status {
        enabled: current_user.is_some(),
        pending: None,
        blocked: current_user.is_some() && platform::approved(entry)? == Some(false),
    })
}

/// 安装包卸载与升级前的清理入口。
pub(crate) fn remove_machine_wide(entry: &str) -> Result<(), String> {
    platform::remove_machine_wide(entry)
}

#[cfg(test)]
mod tests {
    use super::{command_line, enable, status, ENTRY_NAME};
    #[cfg(windows)]
    use super::platform;

    #[test]
    fn command_line_quotes_paths_that_contain_spaces() {
        assert_eq!(
            command_line(r"C:\Program Files\TokenPlanGate\token-plan-gate-desktop.exe"),
            r#""C:\Program Files\TokenPlanGate\token-plan-gate-desktop.exe" --tray"#
        );
    }

    #[test]
    fn entry_name_matches_the_installer_cleanup() {
        assert_eq!(ENTRY_NAME, "TokenPlanGate");
    }

    /// 用独立的注册表值名，避免测试改动真实的登录项。
    #[test]
    #[cfg(windows)]
    fn enable_and_disable_round_trip_through_the_current_user_hive() {
        const PROBE: &str = "TokenPlanGate Autostart Test";
        let exe = std::env::current_exe().unwrap().display().to_string();
        let _ = super::disable(PROBE);
        let result = std::panic::catch_unwind(|| {
            assert!(!status(PROBE, &exe).unwrap().enabled, "清理后应为关闭状态");

            enable(PROBE, &exe).unwrap();
            let enabled = status(PROBE, &exe).unwrap();
            assert!(enabled.enabled, "启用后应读到开启状态");
            assert!(enabled.pending.is_none(), "用户级条目不应有遗留提示");
            assert_eq!(platform::read(PROBE, false).unwrap(), Some(command_line(&exe)));

            super::disable(PROBE).unwrap();
            assert!(!status(PROBE, &exe).unwrap().enabled, "关闭后应恢复关闭状态");
            assert_eq!(platform::read(PROBE, false).unwrap(), None, "值应被真正删除");

            // 关闭一个不存在的条目必须是幂等的，不能报错。
            super::disable(PROBE).unwrap();
        });
        let _ = super::disable(PROBE);
        if let Err(panic) = result {
            std::panic::resume_unwind(panic);
        }
    }

    #[test]
    #[cfg(windows)]
    fn enable_rejects_a_relative_executable_path() {
        let error = enable("TokenPlanGate Autostart Test", "token-plan-gate-desktop.exe").unwrap_err();
        assert!(error.contains("路径无效"), "应拒绝相对路径：{error}");
    }

    /// 升级改写路径时必须保留「任务管理器」里的禁用状态，
    /// 否则用户的手动禁用会在下次启动程序时被抹掉。
    #[test]
    #[cfg(windows)]
    fn repoint_keeps_the_task_manager_disabled_state() {
        const PROBE: &str = "TokenPlanGate Repoint Test";
        let exe = std::env::current_exe().unwrap().display().to_string();
        let _ = super::disable(PROBE);
        let result = std::panic::catch_unwind(|| {
            enable(PROBE, &exe).unwrap();
            assert!(!status(PROBE, &exe).unwrap().blocked, "刚开启时不应是禁用状态");

            // 模拟用户在任务管理器里禁用：首字节写成 0x03。
            platform::startup_approved_for_test()
                .set_bytes(
                    PROBE,
                    windows_registry::Type::Bytes,
                    &[0x03, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0],
                )
                .unwrap();
            assert!(status(PROBE, &exe).unwrap().blocked, "应读到禁用状态");

            super::repoint(PROBE, &exe).unwrap();
            assert!(
                status(PROBE, &exe).unwrap().blocked,
                "改写路径后禁用状态必须保留"
            );

            // 用户重新勾选开启时，才允许把禁用状态改回启用。
            enable(PROBE, &exe).unwrap();
            assert!(!status(PROBE, &exe).unwrap().blocked, "显式开启应恢复启用");
        });
        let _ = super::disable(PROBE);
        if let Err(panic) = result {
            std::panic::resume_unwind(panic);
        }
    }
}
