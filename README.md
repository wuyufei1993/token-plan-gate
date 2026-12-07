# TokenPlanGate

TokenPlanGate 将阿里云百炼 Token Plan 接入兼容 OpenAI Responses、Chat Completions 和 Anthropic Messages 的推理网关，支持 JSON 和 SSE、模型白名单与别名、人民币费用估算和请求详情。费用按上游返回的 Token 用量与配置费率估算，订阅额度的实际扣减以百炼控制台为准。

- **Linux 服务**提供推理 API 和 Web 控制台，支持 Sub2API 额度同步。
- **Windows x64 桌面应用**提供本机网关、用量和请求记录、托盘及可选的登录启动。

## Linux 快速开始

从源码构建需要 Go 1.25+ 和 Node.js 22.12+。

```bash
npm ci
npm run build:web
mkdir -p dist
CGO_ENABLED=0 go build -trimpath -tags webui -o dist/tokenplangate ./server/cmd/tokenplangate
./dist/tokenplangate serve --data ./data
```

在浏览器打开 `http://127.0.0.1:8300`。在「网关设置」填写上游 API Key，在「模型目录」启用并保存所需模型，然后复制推理地址和调用 Key。发布包、容器、systemd 和远程访问的配置见 [Linux 部署说明](docs/linux-deployment.md)。

## Windows 快速开始

运行 x64 NSIS 安装程序。安装器会在需要时安装 WebView2。打开「连接」，填写上游 API Key、启用模型、启动网关，再复制接入信息。默认监听 `127.0.0.1:8300`。关闭窗口后可在托盘继续使用，通过托盘的「退出」停止网关。安装升级会保留用户数据。

从源码构建安装包和测试覆盖升级见 [Windows 桌面版打包说明](docs/windows-packaging.md)。

## 调用网关

| 接口 | 路径 | 认证请求头 |
| --- | --- | --- |
| OpenAI Responses | `POST /v1/responses` | `Authorization: Bearer <调用 Key>` |
| OpenAI Chat Completions | `POST /v1/chat/completions` | `Authorization: Bearer <调用 Key>` |
| Anthropic Messages | `POST /v1/messages` | `x-api-key: <调用 Key>` |
| 已启用的模型 | `GET /v1/models` | `Authorization` 或 `x-api-key` |
| 健康检查 | `GET /healthz` | 无 |

推理接口也接受省略 `/v1` 的路径。将 `GATEWAY_API_KEY` 设为界面里的调用 Key，并将请求中的模型名改为已启用的 ID 或别名。

```bash
curl -N http://127.0.0.1:8300/v1/responses \
  -H "Authorization: Bearer ${GATEWAY_API_KEY}" \
  -H 'Content-Type: application/json' \
  -d '{"model":"your-enabled-model","input":"你好","stream":true}'
```

## 数据和隐私

- 请求记录可能包含客户端地址、请求正文、模型回复和流式响应片段。可在「记录存储」将「单次采集」设为 `0` 停止采集正文。
- Linux 服务将配置和账本保存在数据目录，默认为 `./data`。Windows 桌面数据位于 `%LOCALAPPDATA%\com.tokenplangate.desktop`。
- 配置、账本、日志和 `export` 导出的配置可能含有凭据或请求内容。提交代码或反馈问题时，只附上脱敏后的最小示例。

## 目录与验证

| 目录 | 内容 |
| --- | --- |
| `server/` | Go 推理、管理、账本、配置、迁移与 Sub2API |
| `apps/server-web/` | Web 控制台和可嵌入的前端产物 |
| `apps/desktop/` | 桌面页面和 Rust/Tauri 应用 |
| `packages/ui/` | 共用的账单、趋势、模型、活动及设置组件 |
| `contracts/` | 共用价格目录、查询契约、建表脚本和兼容夹具 |
| `deploy/` | Linux 配置样例和部署文件 |

运行 `npm ci` 后，从仓库根目录执行前端和服务端检查。

```bash
npm run typecheck
npm run build
go test -tags webui ./...
go vet -tags webui ./...
```

在 Windows 上构建桌面前端后，执行 `cargo test --locked --manifest-path apps/desktop/src-tauri/Cargo.toml`。费率及来源见 [参考价格](contracts/reference/sources.md)。
