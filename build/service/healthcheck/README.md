# OpenResty 反向代理与主动健康检查

滚动发布时，OpenResty 直接请求每个节点、每个对外端口的 `GET /ready`，将摘流节点移出新流量的候选列表。应用的 `bin/control` 用 `/health` 判断本机能否完成启动。网关如果改查 `/health`，就无法识别正在摘流的节点。

| 服务 | 运行中可接流时的 /ready | 运行中摘流后的 /ready | 运行中的 /health |
| --- | --- | --- | --- |
| HTTP Gin | 200 | 503 | 200 |
| Realtime | 204 | 503 | 200 |

## 1. 从发布包找到五个网关文件

以 `baize new --service http --service realtime:app order-service` 为例。脚手架在宿主的 `deploy/openresty/` 中生成本文和下面五个文件。仅选择 HTTP 或 Realtime 时，只生成对应的后端组、路由和探测调用。纯后台项目跳过整个目录。

以 `deploy/openresty/` 为根，包内的 `conf/` 和 `lua/` 与网关运行前缀下的目录一一对应。项目目录保留原名中的连字符。以下示例假设网关运行前缀为 `/www/server/nginx`，主配置为 `/www/server/nginx/conf/nginx.conf`。

```text
deploy/openresty/
├── README.md
├── conf/
│   └── baize/
│       ├── http.conf
│       └── order-service/
│           ├── upstream.conf
│           └── location.conf
└── lua/
    ├── init_worker.lua
    └── order-service/
        └── healthcheck.lua
```

| 包内相对路径 | 网关目标路径 | 加载方式 |
| --- | --- | --- |
| `conf/baize/http.conf` | `/www/server/nginx/conf/baize/http.conf` | 在 `http {}` 内引入一次，整台网关共用 |
| `lua/init_worker.lua` | `/www/server/nginx/lua/init_worker.lua` | 由 `http.conf` 的 `init_worker_by_lua_file` 加载，整台网关共用 |
| `lua/order-service/healthcheck.lua` | `/www/server/nginx/lua/order-service/healthcheck.lua` | 由公共入口的 `require "order-service.healthcheck"` 加载 |
| `conf/baize/order-service/upstream.conf` | `/www/server/nginx/conf/baize/order-service/upstream.conf` | 在 `http {}` 内按项目引入 |
| `conf/baize/order-service/location.conf` | `/www/server/nginx/conf/baize/order-service/location.conf` | 在对应业务站点的 `server {}` 内引入 |

宿主存在 `deploy/openresty/` 时，`make package` 和 `make package-test` 将整个目录原样复制到各自输出目录，默认分别为 `output/deploy/openresty/` 和 `output-test/deploy/openresty/`。目录不存在时跳过，复用输出目录时不会清除旧文件。打包保留宿主修改，网关仍需单独部署。

升级 Baize 依赖不会刷新宿主副本。旧项目若将五个文件平铺在 `deploy/openresty/`，请先按上表移动文件并保留已有修改，再用空输出目录打包。存量项目可在临时父目录用相同项目名和服务选项执行 `baize new`，将生成的目录与现网配置对照后合并。不要直接加载 Baize 源码中的 `.tmpl` 文件。

### 核对应用和探测清单

```lua
check("order_service_http", "order-service", "/ready", 200)
check("order_service_ws_app", "order-service", "/ready", 204)
```

- 参数依次是 upstream 组名、探测请求的 Host、路径和唯一成功状态码。项目名前缀中的连字符转为下划线，`_ws_` 后保留实例原名。共用网关时核对组名全局唯一，必要时同步修改 Lua 和网关配置。Host 默认取项目名，有域名校验时改为实际允许的值。
- 脚本携带 `PIXIU-Log-Id: gateway-probe`，以兼容 Gin 的 `requireLogID`。Realtime 使用普通 HTTP 探测，无需发起 WebSocket 握手。
- 以各环境的 `conf/app.yaml` 中的 `disabledServices`、`conf/http.yaml` 和 `conf/realtime.<实例名>.yaml` 为准。增删、禁用服务或调整端口、路径后，同步更新探测清单和代理配置。
- 默认监听回环地址。跨机器部署时，将应用的 `addr` 改为网关可达的内网监听地址，用防火墙限制来源。示例使用两台节点，HTTP 端口为 8888，Realtime 端口为 8889，升级路径为 `/ws/app`。多个 Realtime 实例按声明顺序从 8889 递增，每个实例占用独立的端口和 `/ws/<实例名>` 路径。

先让所有节点运行支持探针的版本。从网关逐台直连，检查以下命令分别输出 200 和 204，再启用主动检查。

```sh
for ip in 10.0.0.11 10.0.0.12; do
    for port in 8888 8889; do
        curl --max-time 2 -sS -o /dev/null -w "$ip:$port %{http_code}\n" \
            -H 'Host: order-service' -H 'PIXIU-Log-Id: gateway-probe' "http://$ip:$port/ready"
    done
done
```

## 2. 在网关安装依赖并复制文件

在网关上检查 [lua-resty-upstream-healthcheck](https://github.com/openresty/lua-resty-upstream-healthcheck) 是否可加载。有 `resty` 命令时执行第一行，缺少模块时使用 [OPM](https://opm.openresty.org/package/openresty/lua-resty-upstream-healthcheck/) 安装后重试。

```sh
resty -e 'require "resty.upstream.healthcheck"'
# 仅在缺少模块时安装
opm get openresty/lua-resty-upstream-healthcheck
```

复制前先将 `upstream.conf` 中的 `10.0.0.11` 和 `10.0.0.12` 换为实际节点，核对端口和节点数量。检查 `location.conf` 中的 `/v1/` 和 `/ws/app` 是否与业务路由一致。两份文件的后端组名必须与 `healthcheck.lua` 的 `check()` 调用一致。

### 首次部署

把生产包的 `output/deploy/openresty/` 或测试包的 `output-test/deploy/openresty/` 上传到网关的临时目录。进入包含 `README.md`、`conf/`、`lua/` 的目录后执行以下示例。请按实际安装调整 `prefix`，先检查并备份已有配置。只复制网关目录，应用包根目录下的 `conf/` 用于业务服务。

```sh
prefix=/www/server/nginx
mkdir -p "$prefix/conf/baize" "$prefix/lua"
cp -R conf/baize/. "$prefix/conf/baize/"
cp -R lua/. "$prefix/lua/"
```

**以上整目录复制仅适用于首次安装且目标文件无冲突的网关。** 若网关已接入其他项目，请使用第 3 步的新增项目命令，以免覆盖公共入口。首次安装的 `lua/init_worker.lua` 已包含当前项目的注册行。

`http.conf` 的 `$prefix` 和相对 Lua 文件路径使用 OpenResty 运行前缀。若使用自定义 Lua 根目录，需同时调整 `lua_package_path` 中的 `?.lua`、`?/init.lua` 两项与 `init_worker_by_lua_file` 的文件位置。保留 `;;` 以继续搜索默认路径，并确保 worker 能读取脚本。

## 3. 在 nginx.conf 引入配置

在 `/www/server/nginx/conf/nginx.conf` 已有的 `http {}` 中加入前两条 `include`，放在加载站点配置之前。第三条放入业务站点已有的 `server {}`，即使该站点单独保存在其他文件中也一样。以下仅示意嵌套位置，保留现有域名、证书和端口。相对 `include` 路径以主配置所在目录为基准。不要用通配符把三个文件加载到同一层。

```nginx
http {
    # 在加载业务站点前定义日志格式、Upgrade 变量和后端组。
    include baize/http.conf;
    include baize/order-service/upstream.conf;

    server {
        listen 8080;
        server_name order.example.invalid;
        include baize/order-service/location.conf;
    }
}
```

若网关已有 Lua 搜索路径、名为 `healthcheck` 的共享字典、`baize_access` 日志格式、`$baize_connection_upgrade` 映射或本机 18080 监听，请合并或调整冲突项。共享字典名须与 Lua 的 `shm` 一致。`lua_socket_log_errors off` 在整个 http 范围生效，已有其他 Lua 服务时按网关的错误日志策略决定是否保留。

### 在同一网关新增项目

以新增 `account-service` 为例。**保留网关现有的 `http.conf` 和 `init_worker.lua`，不要用新项目包中的文件覆盖它们。**

进入新项目包的 `deploy/openresty/`，只复制该项目的两个子目录。确认目标项目目录尚未使用。

```sh
prefix=/www/server/nginx
project=account-service
mkdir -p "$prefix/conf/baize/$project" "$prefix/lua/$project"
cp -R "conf/baize/$project/." "$prefix/conf/baize/$project/"
cp -R "lua/$project/." "$prefix/lua/$project/"
```

在已有 `http {}` 中追加 `include baize/account-service/upstream.conf;`，在新项目的业务 `server {}` 中加入 `include baize/account-service/location.conf;`。公共 `http.conf` 只引入一次。

将新项目包中 `lua/init_worker.lua` 的一行 `require` 追加到网关的 `/www/server/nginx/lua/init_worker.lua`。每个项目只注册一次，无论它有几个监听端口。合并后的示例如下。

```lua
require "order-service.healthcheck"
require "account-service.healthcheck"
```

按第 5 步重载并确认状态页同时列出新旧项目的所有后端组。注意 `order-service` 和 `order_service` 会生成相同的组名前缀。若有冲突，需同步修改 Lua 调用、upstream 声明和 `proxy_pass`。

### 更新已有项目

应用滚动发布时，网关配置未变就无需重新安装。若路由、节点或探测规则变化，核对并更新 `conf/baize/<项目名>/` 和 `lua/<项目名>/` 下的三个独立文件，保留公共文件和已有注册行，按第 5 步验证。新增 Realtime 实例也无需再追加 `require`。

旧版网关若直接加载 `lua/order-service/healthcheck.lua`，先准备包含所有现有项目的公共 `lua/init_worker.lua`，再将原指令替换为 `init_worker_by_lua_file lua/init_worker.lua;`。若网关已有其他 worker 初始化任务，在原入口合并注册行并保留原有任务，确保只有一个 `init_worker_by_lua_block` 或 `init_worker_by_lua_file` 入口。

## 4. 核对代理行为和日志

- **HTTP 路由**由脚手架的 `/v1` 路由组决定。默认代理 `/v1/` 下的请求，`proxy_pass` 不附加 URI，原始业务前缀会传给 Gin。业务改用其他前缀时同步修改 location。若还需处理恰好为 `/v1` 的请求，单独配置精确匹配。避免向公网开放后端探针。
- **转发地址**使用 `X-Real-IP`、`X-Forwarded-For` 和 `X-Forwarded-Proto`。在 `conf/gin.yaml` 的 `trustedProxies` 中只填写实际可信的代理 IP 或 CIDR。前置 CDN 或负载均衡时，先在网关按可信来源配置真实 IP 和协议。日志中的 `$remote_addr` 默认是直接对端，Realtime 的 `Session.RemoteAddr()` 也不会自动解析转发头。
- **请求关联**默认在入口用 `$request_id` 覆盖客户端传入的 `PIXIU-Log-Id`，兼容 Gin 的 `requireLogID`。若需要沿用可信上游的日志 ID，应先限定可信来源，再调整对应路由的请求头策略。访问日志的 `request_id` 来自网关，`log_id` 来自上游返回的 `PIXIU-Log-Id`，上游未回写时可能显示 `-`。
- **访问日志**默认写入运行前缀下的 `logs/access.log`。确认目录存在，按现网日志轮转策略调整。格式记录路径、状态、上游地址和耗时，省略查询串与 Referer。异常连接的 OpenResty 错误日志仍可能包含带票据的完整 URL。限制日志读取权限和保留时间，采集时脱敏，并核对其他访问日志和应用日志。
- **失败切换**使用主动检查，示例 `max_fails=0` 关闭被动失败计数。HTTP 最多尝试两次，写请求不要开启 `non_idempotent` 重试。WebSocket 握手可能消耗一次性票据，已禁用代理重试。
- **WebSocket 握手**按实例精确匹配路径，保留 Upgrade 和 Origin。网关终止 TLS 或外部端口与后端不同时，在宿主 `internal/realtime/server.go` 的 `Transport.AllowedOrigins` 中显式列出允许的网页来源，例如 `https://app.example.invalid`。默认同源校验依据后端 TLS 状态和 Host，仅设置转发协议头不足以通过校验。读写超时示例为 120 秒，按实际心跳调整。详见 [WebSocket 代理说明](https://nginx.org/en/docs/http/websocket.html)。

## 5. 加载并验证摘流

使用与运行实例一致的二进制、前缀和配置文件。以下假设网关程序为 `/www/server/nginx/sbin/nginx`，已包含 OpenResty 所需模块。按实际安装修改命令和日志路径。配置检查通过后再重载，并检查错误日志和状态页。语法检查无法确认 worker 已成功启动探测。

```sh
prefix=/www/server/nginx
"$prefix/sbin/nginx" -p "$prefix/" -c conf/nginx.conf -t &&
    "$prefix/sbin/nginx" -p "$prefix/" -c conf/nginx.conf -s reload
tail -n 50 "$prefix/logs/error.log"
curl -fsS http://127.0.0.1:18080/__upstream_health
```

状态页只允许网关本机访问，首行显示处理请求的 worker PID，随后列出各组节点。不要将该端口转发到公网。用已注册的 HTTP 接口核对路径和日志 ID。Realtime 还需在宿主实现握手认证，客户端携带有效凭证并协商 `baize.realtime.v1.json` 或 `baize.realtime.v1.protobuf`，确认返回 101。默认脚手架拒绝业务握手，`/ready` 的 204 只表明监听端口已就绪。

先在测试环境演练。确认每组至少有另一台健康节点可接流，逐步执行下表操作，每一步都在网关核对所有相关组中目标节点的 IP 和端口。多台网关需逐台确认。

| 在目标节点部署根目录执行 | 直连目标端口 | 网关应观察到 |
| --- | --- | --- |
| `./bin/control status` | 所有 `/health` 返回 200，`/ready` 返回各自成功码 | 各组目标节点均为 UP |
| `./bin/control drain` | `/health` 仍为 200，`/ready` 均为 503 | 目标节点变为 DOWN，其余节点保持 UP |
| 确认摘流并等待在途请求收尾后执行 `./bin/control restart` | 启动成功后 `/health` 为 200，`/ready` 仍为 503 | 目标节点保持 DOWN |
| `./bin/control undrain` | `/ready` 恢复各自成功码 | 目标节点恢复 UP，再发布下一台 |

脚本每 1000 毫秒探测一次，超时 800 毫秒，连续失败或成功两次后切换状态，并发数为 10。若状态不变，先看错误日志中是否有模块加载或 `failed to spawn` 错误，再按第 1 步核对网络、Host、请求头、状态码及组名。异常时暂停后续节点发布。

正式逐台发布可直接运行 `./bin/deploy_local_node.sh`。它摘流后等待 30 秒，重启并通过本机健康检查后恢复接流，再等待 10 秒。脚本不查询网关状态，重启失败会保留摘流标记。已有 WebSocket 连接可能在重启时断开，客户端需支持重连和恢复订阅。
