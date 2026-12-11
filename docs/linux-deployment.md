# Linux 部署说明

服务在同一个端口提供推理 API 和 Web 控制台。默认监听 `127.0.0.1:8300`。从源码构建见 [快速开始](../README.md#linux-快速开始)。

## 使用发布包

Linux x64 发布包包含嵌入 Web 控制台和参考费率的二进制、`config.json` 和 systemd 服务文件。解压后从该目录启动。

```bash
./tokenplangate serve --config ./config.json --data ./data
```

## 配置文件与远程访问

将仓库里的 [配置样例](../deploy/config.example.json) 复制到数据目录，命名为 `config.json`。`serve` 默认读取数据目录里的这个文件，也可用 `--config` 指定路径。编辑 `gateway.listen.host` 和 `gateway.listen.port` 后重启服务。`--host` 和 `--port` 可覆盖文件中的监听地址和端口。

新数据目录可通过 `TOKENPLAN_API_KEY`、`TOKENPLAN_BASE_URL` 和 `GATEWAY_API_KEY` 初始化配置。调用 Key 以 `sk-` 开头。参考费率可在模型目录中编辑对应模型配置。

`config.json` 中的 `admin_password` 用于开启管理登录。省略此字段或设为空字符串时，能访问服务的人可以免登录使用管理控制台及管理 API。开放远程访问前，先设置管理员密码并重启服务。

通过 HTTPS 反向代理时，用 `--admin-origin https://gateway.example.com` 设置浏览器访问管理控制台的外部来源，用 `--public-url https://gateway.example.com` 设置界面提供的推理根地址。反向代理应关闭推理响应缓冲，以便逐条送达 SSE 事件。

## systemd

在仓库根目录执行以下命令，其中 `dist/tokenplangate` 是构建后的二进制。

```bash
sudo useradd --system --user-group --no-create-home --shell /usr/sbin/nologin tokenplangate
sudo install -m 755 dist/tokenplangate /usr/local/bin/tokenplangate
sudo install -d -o tokenplangate -g tokenplangate -m 700 /var/lib/tokenplangate
sudo install -m 644 deploy/systemd/tokenplangate.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now tokenplangate
sudo journalctl -u tokenplangate -f
```

使用发布包时，从解压目录安装 `tokenplangate` 和 `tokenplangate.service`。需要修改配置时，将样例复制为 `/var/lib/tokenplangate/config.json`，把文件所有者设为 `tokenplangate`，权限设为 `600`。升级时继续使用原有数据目录和配置。通过 `sudo systemctl edit tokenplangate` 添加启动参数，修改配置后执行 `sudo systemctl restart tokenplangate`。

## 容器

```bash
docker compose -f deploy/container/compose.yml up -d --build
```

默认将容器端口映射到宿主机的 `127.0.0.1:8300`。命名卷 `state` 保存配置和账本。Compose 将宿主机的 `/etc/localtime` 只读挂载到容器，供网关读取系统时区。可将配置写到卷内的 `/data/config.json`，也可用只读挂载提供该文件，容器内的服务用户需要能读取它。默认容器命令通过 `--host 0.0.0.0` 允许宿主机访问容器内的服务。修改容器监听端口时，同时更新容器端口映射和健康检查。

### Sub2API 额度同步

管理地址需要使用网关所在环境的回环地址，例如 `http://127.0.0.1:8080`，端口以自己的 Sub2API 部署为准。容器连接宿主机回环地址时，使用 [Linux host 网络示例](../deploy/container/compose.sub2api.yml) 启动网关。进入「网关设置 → 额度同步」，填入管理地址和管理 Key，验证连接，选择账号并保存。迁移或切换实例前先停止旧网关的同步任务。

## 从旧版本升级

- 从双端口版本升级时，移除 `--admin-listen` 和容器的 `8301` 端口映射，再将原管理端口的反向代理上游改为共用端口。模型目录路径为 `/model-catalog`。
- 仍可读取旧配置中顶层的 `listen`。如果没有提供 JSON 配置，服务也会读取数据目录中已有的 `admin.bcrypt`。提供了 JSON 配置时，以文件里的 `admin_password` 为准。
- 首次启动会替换旧格式的调用 Key。使用旧 Key 的客户端需要重新复制接入信息。
