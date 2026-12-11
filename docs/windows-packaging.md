# Windows 桌面版打包说明

TokenPlanGate 的 Rust/Tauri 桌面版使用 Windows x64 NSIS 安装包。安装向导使用简体中文。检测到同一 Windows 账号下已有较旧的 NSIS 版本时，向导跳过卸载选择页，默认沿用原安装路径覆盖安装。用户数据目录为 `%LOCALAPPDATA%\com.tokenplangate.desktop`。

## 1. 准备版本

在 Windows x64 上使用 Node.js 22.12+、Rust stable MSVC、Visual Studio C++ 构建工具和 WebView2。在新开的 PowerShell 窗口中，从仓库根目录执行以下命令。

确认 [tauri.conf.json](../apps/desktop/src-tauri/tauri.conf.json)、[Cargo.toml](../apps/desktop/src-tauri/Cargo.toml) 和 [Cargo.lock](../apps/desktop/src-tauri/Cargo.lock) 中 `token-plan-gate-desktop` 的版本一致。用于覆盖升级测试的安装包版本应高于已安装的版本。

保留应用标识 `com.tokenplangate.desktop` 和当前用户安装模式。语言由 Tauri 配置中的 `languages: ["SimpChinese"]` 指定。升级跳过选择页的逻辑在 [installer.nsi](../apps/desktop/src-tauri/windows/installer.nsi) 的 `PageUpgradeOrReinstall` 中。升级 Tauri CLI 时用新版本构建一次并复测该页面。

### 开机启动

桌面版以当前用户安装模式发布，开机启动只登记到 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 的 `TokenPlanGate` 值，实现见 [startup.rs](../apps/desktop/src-tauri/src/startup.rs)。不要改回写 `HKLM`：普通权限的用户无法删除系统级登录项，应用会在「设置」里表现为关不掉且没有报错。

历史版本以管理员身份运行过时会留下 `HKLM` 条目。当前进程若具备管理员权限，启动时会清理它；普通权限下删不掉，会在「设置 → 启动行为」提示用户以管理员身份运行一次。清理不会在 `HKCU` 重新登记，用户若仍要开机启动，需要自行在设置页重新开启。卸载程序在 [hooks.nsh](../apps/desktop/src-tauri/windows/hooks.nsh) 中同时清理两处的 `Run` 和 `StartupApproved\Run` 值。改动这块后，用普通权限和管理员权限各跑一次开启、关闭，并确认任务管理器「启动应用」里没有残留条目。

## 2. 检查并打包

```powershell
npm ci
if ($LASTEXITCODE -ne 0) { throw '依赖安装失败' }
npm run typecheck
if ($LASTEXITCODE -ne 0) { throw 'TypeScript 类型检查失败' }
npm run build:desktop
if ($LASTEXITCODE -ne 0) { throw '桌面前端构建失败' }
cargo test --locked --manifest-path apps/desktop/src-tauri/Cargo.toml
if ($LASTEXITCODE -ne 0) { throw 'Rust 测试失败' }

$version = (Get-Content -Raw 'apps/desktop/src-tauri/tauri.conf.json' | ConvertFrom-Json).version
$env:CARGO_TARGET_DIR = Join-Path (Get-Location).Path "apps/desktop/src-tauri/target/packaging/v$version"
$repoDir = (Get-Location).Path
$cargoDir = if ($env:CARGO_HOME) { (Resolve-Path -LiteralPath $env:CARGO_HOME).Path } else { Join-Path $env:USERPROFILE '.cargo' }
$env:CARGO_ENCODED_RUSTFLAGS = @(
    "--remap-path-prefix=$repoDir=/src"
    "--remap-path-prefix=$cargoDir=/cargo"
    "--remap-path-prefix=$($repoDir.Replace('\', '/'))=/src"
    "--remap-path-prefix=$($cargoDir.Replace('\', '/'))=/cargo"
) -join [char]0x1f
npm run bundle -w @token-plan-gate/desktop -- --ci
if ($LASTEXITCODE -ne 0) { throw 'NSIS 打包失败' }

$setupName = "TokenPlanGate_${version}_x64-setup.exe"
$setupPath = Join-Path $env:CARGO_TARGET_DIR "release/bundle/nsis/$setupName"
$setup = Get-Item -LiteralPath $setupPath -ErrorAction Stop
if ($setup.VersionInfo.ProductVersion -ne $version) { throw '安装包版本与配置不一致' }

$artifactDir = New-Item -ItemType Directory -Force -Path "dist/v$version" -ErrorAction Stop
Copy-Item -LiteralPath $setup.FullName -Destination $artifactDir.FullName -ErrorAction Stop
Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $artifactDir.FullName $setupName)
```

使用独立的输出目录可以避开开发版正在运行时锁住默认目录下的 `token-plan-gate-desktop.exe`。打包命令会先构建桌面前端，安装包交付路径为 `dist/v<版本>/TokenPlanGate_<版本>_x64-setup.exe`。

Rust 编译时会把源码目录和 Cargo 缓存路径映射为通用路径。公开发布前，解包检查其中的 `token-plan-gate-desktop.exe`，确认文件字符串中没有构建机用户名和本机源码路径。发布附件只包含经检查的安装包和校验和，调试符号留在构建目录。可参阅 [Rust 源码路径映射说明](https://doc.rust-lang.org/rustc/remap-source-paths.html)。

## 3. 验证安装

在专用 Windows 测试账号中运行旧版，使用测试上游 URL、测试 API Key、模型费率倍率、预算和一条模拟用量记录，并完成首次引导。通过托盘退出旧版后，直接双击新版安装包。

1. 确认欢迎页、按钮和安装目录页为简体中文。点「下一步」后直接进入安装目录页，默认路径与旧版一致。
2. 安装完成后打开应用，确认直接进入主界面。逐项核对原有 URL、API Key、模型费率倍率、预算和用量记录。

只走到安装目录页时，验证范围是安装器语言和页面流程。完成覆盖安装并逐项核对后，才能确认旧数据保留。
