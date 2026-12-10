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

### 选择主节点和备用节点

在 `conf/baize/<项目名>/upstream.conf` 中按组配置节点。默认启用两台等权主节点，第三台的 `backup` 行已注释。将示例 IP 和端口替换为实际值，按需选择以下部署方式。

| 部署方式 | 如何修改每个 upstream 组 | 新流量如何分配 |
| --- | --- | --- |
| 双主 | 保留两个 `weight=1`，保持备用行注释 | 两台健康时等权分流，一台摘流后由另一台承接 |
| 双主单备 | 取消 `10.0.0.13` 所在的 `backup` 行注释 | 两台主节点均不可用后，由健康的备用节点接管 |
| 单主单备 | 仅保留一台主节点，启用备用行 | 主节点摘流时由备用节点接管，主节点恢复后新流量回到主节点 |
| 主节点容量不同 | 例如将两台主节点的权重设为 `weight=2` 和 `weight=1` | 两台健康时按约 2∶1 分配新请求或握手，已有连接不迁移 |

例如，HTTP 双主单备启用后的配置如下。

```nginx
upstream order_service_http {
    server 10.0.0.11:8888 weight=1 max_fails=0;
    server 10.0.0.12:8888 weight=1 max_fails=0;
    server 10.0.0.13:8888 backup max_fails=0;
    keepalive 64;
}
```

Realtime 各组独立切换，使用各实例的监听端口。Lua 会主动探测同组的主备节点，无需为备用节点新增 `check()`。即使备用节点显示 UP，只要还有可用主节点，它通常也不会收到业务流量。`backup` 只影响网关选路，备用进程中的 Cron、NATS 消费者仍可运行。按业务需要在该节点的 `conf/app.yaml` 中通过 `disabledServices` 禁用相应服务。

先让所有节点运行支持探针的版本。从网关逐台直连，检查以下命令分别输出 200 和 204，再启用主动检查。启用备用节点时，把它的实际地址也加入检查列表。只检查各节点已启用的端口。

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
project=order-service
mkdir -p "$prefix/conf/baize" "$prefix/lua" "$prefix/logs/$project"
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

若网关已有 Lua 搜索路径、名为 `healthcheck` 的共享字典、`baize_access` 或 `baize_access_json` 日志格式、`$baize_connection_upgrade` 映射或本机 18080 监听，请合并或调整冲突项。共享字典名须与 Lua 的 `shm` 一致。`lua_socket_log_errors off` 在整个 http 范围生效，已有其他 Lua 服务时按网关的错误日志策略决定是否保留。

### 在同一网关新增项目

以新增 `account-service` 为例。**保留网关现有的 `http.conf` 和 `init_worker.lua`，不要用新项目包中的文件覆盖它们。**

进入新项目包的 `deploy/openresty/`，只复制该项目的两个子目录。确认目标项目目录尚未使用。

```sh
prefix=/www/server/nginx
project=account-service
mkdir -p "$prefix/conf/baize/$project" "$prefix/lua/$project" "$prefix/logs/$project"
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
- **失败切换**使用主动检查，示例 `max_fails=0` 关闭被动失败计数。HTTP 的 `proxy_next_upstream_tries 2` 包含首次尝试。若两台故障主节点尚未被标记为 DOWN，同一请求可能用完两次机会，未能尝试备用节点。双主单备可在评估延迟预算后改为 3，仅对符合重试条件的请求生效。写请求不要开启 `non_idempotent` 重试。WebSocket 握手可能消耗一次性票据，已禁用代理重试。
- **WebSocket 握手**按实例精确匹配路径，保留 Upgrade 和 Origin。网关终止 TLS 或外部端口与后端不同时，在宿主 `internal/realtime/server.go` 的 `Transport.AllowedOrigins` 中显式列出允许的网页来源，例如 `https://app.example.invalid`。默认同源校验依据后端 TLS 状态和 Host，仅设置转发协议头不足以通过校验。读写超时示例为 120 秒，按实际心跳调整。详见 [WebSocket 代理说明](https://nginx.org/en/docs/http/websocket.html)。

### 每个项目一份访问日志

公共 `conf/baize/http.conf` 定义两种格式。默认使用 `baize_access_json`，每行一个 JSON 对象，便于日志平台采集。普通文本格式 `baize_access` 适合直接查看。两种格式记录相同的 22 个字段，均省略查询串、Referer、Cookie 和认证头。

每个项目在 `conf/baize/<项目名>/location.conf` 中独立选择格式。HTTP 和全部 Realtime 实例共用该项目的 `logs/<项目名>/access.log`，目录名保留连字符。例如 `order-service` 的默认配置如下。

```nginx
access_log logs/order-service/access.log baize_access_json;
# access_log logs/order-service/access.log baize_access;
```

**切换为普通文本**时，在该项目的每个 HTTP 和 WebSocket location 中注释第一行，取消第二行的注释。每个 location 只启用一行，避免同一请求重复写入。其他项目可继续使用 JSON。按第 5 步检查配置并重载。

**升级已有网关**时，先确认 `/www/server/nginx/logs/<项目名>/` 已创建且 Nginx 能打开日志文件。将公共配置中的旧日志定义替换为模板中的两条 `log_format`，保留其他自定义配置。若旧配置用 `baize_access escape=json` 定义 JSON，务必在同一次重载前将所有需要保留 JSON 的站点切换到 `baize_access_json`。新配置中的 `baize_access` 表示普通文本。

从 18 个字段升级时，普通文本在原有字段末尾追加四个具名字段。按固定列数解析文本或严格校验 JSON 字段的采集器需要同步更新。切换格式不会转换已有记录。按需轮转旧文件，并同步调整采集规则。重载前已建立的 WebSocket 可能在断开时仍按旧格式写入，切换期间应兼容两种格式。

#### 同一请求的两种日志示例

默认 JSON 格式如下，实际写入时每条记录占一行。

```json
{"time":"2026-12-10T11:30:00+08:00","msec":1796873400.123,"hostname":"gateway-01","request_id":"a8f37d21","log_id":"a8f37d21","remote_addr":"192.0.2.10","host":"order.example.invalid","scheme":"https","method":"GET","uri":"/v1/orders","protocol":"HTTP/1.1","status":200,"request_completion":"OK","request_length":180,"body_bytes_sent":512,"request_time":0.035,"upstream":"order_service_http","upstream_addr":"10.0.0.11:8888","upstream_status":"200","upstream_connect_time":"0.001","upstream_header_time":"0.032","upstream_response_time":"0.033"}
```

普通文本中的方括号依次表示请求总字节数和响应正文字节数。

```text
2026-12-10T11:30:00+08:00 - 0.035 - 200 - order.example.invalid - GET /v1/orders HTTP/1.1 - [180/512] - order_service_http - 10.0.0.11:8888 - 200 - 0.001 - 0.032 - 0.033 - 192.0.2.10 - request_id=a8f37d21 - log_id=a8f37d21 - msec=1796873400.123 - hostname=gateway-01 - scheme=https - request_completion=OK
```

#### JSON 字段说明

| 字段 | 类型与排障用途 |
| --- | --- |
| `time`、`remote_addr`、`host`、`method`、`uri`、`protocol` | 字符串。按时间、来源、域名和请求路径定位请求，`uri` 不含查询参数。 |
| `msec` | 数值。写入访问日志时的 Unix 时间戳，单位为秒，精度为毫秒。 |
| `hostname` | 字符串。处理请求的网关主机名，可与请求域名 `host` 区分。 |
| `scheme` | 字符串。当前网关收到请求时使用的 `http` 或 `https`。若前置代理终止 TLS，该值可能与客户端使用的协议不同。 |
| `request_completion` | 字符串。请求完成时为 `OK`，否则为空。结合状态码和错误日志排查中断原因，完成标记本身不代表业务成功。 |
| `request_id`、`log_id` | 字符串。网关用 `$request_id` 覆盖客户端传入的 `PIXIU-Log-Id`，兼容 Gin 的 `requireLogID`。`log_id` 取最后一个上游响应的同名头，未回写时可为空。 |
| `status`、`request_length`、`body_bytes_sent`、`request_time` | 数值。依次为最终状态码、请求总字节数、发送给客户端的响应正文字节数、请求总耗时（秒）。 |
| `upstream`、`upstream_addr`、`upstream_status` | 字符串。分别记录代理目标组、实际节点地址和上游状态码。重试时可能出现 `"502, 200"`，即使最终 `status` 为 200。 |
| `upstream_connect_time`、`upstream_header_time`、`upstream_response_time` | 字符串。分别记录连接、收到响应头和接收完整响应的耗时（秒），可能有多个值或缺失，不能直接相加。 |

WebSocket 连接结束后才写入访问记录。`status` 为 101 时，`request_time` 包含连接存续时间，分析握手延迟可查看 `upstream_header_time`。统计 HTTP 慢请求时请单独处理升级连接。

### 每个项目一份代理错误日志

每个 HTTP 和 WebSocket 代理 location 都包含下面的指令。同一项目的所有实例共用 `logs/<项目名>/error.log`，目录与访问日志相同。切换访问日志格式时保留此行。

```nginx
error_log logs/order-service/error.log warn;
```

- **记录范围**为 `warn` 及以上级别，包括代理连接被拒绝、上游超时和无可用节点等。一次请求尝试多个节点时可能记录多条错误，后端正常返回的 HTTP 500 也可能没有对应错误记录。统计请求错误率时应使用 `access.log` 的 `status`，排查重试时再看 `upstream_status`。
- **日志继承**按错误发生时的配置层级判断。代理 location 显式设置 `error_log` 后，不再继承上层错误日志，相关错误通常不会同时写入站点或网关公共日志。网关启动、worker 初始化、Lua 主动探测等问题仍需查看网关公共错误日志或启动输出。
- **升级和采集**时，在已有项目的每个代理 location 中补上该指令，替换项目名。重载前确认项目日志目录存在且 Nginx 能打开文件，将 `logs/<项目名>/error.log` 纳入采集、告警和轮转，保留公共日志采集。
- **敏感信息**需要单独处理。错误日志使用 Nginx 原生格式，不受访问日志的 `log_format` 控制，可能包含带票据的完整 URL。限制读取权限和保留时间，采集时对查询参数脱敏。

## 5. 加载并验证摘流

使用与运行实例一致的二进制、前缀和配置文件。以下假设网关程序为 `/www/server/nginx/sbin/nginx`，已包含 OpenResty 所需模块。按实际安装修改命令和日志路径。配置检查通过后再重载，并检查错误日志和状态页。语法检查无法确认 worker 已成功启动探测。

```sh
prefix=/www/server/nginx
"$prefix/sbin/nginx" -p "$prefix/" -c conf/nginx.conf -t &&
    "$prefix/sbin/nginx" -p "$prefix/" -c conf/nginx.conf -s reload
tail -n 50 "$prefix/logs/error.log"
tail -n 50 "$prefix/logs/order-service/error.log"
curl -fsS http://127.0.0.1:18080/__upstream_health
```

状态页只允许网关本机访问，首行显示处理请求的 worker PID，随后列出各组节点。不要将该端口转发到公网。用已注册的 HTTP 接口核对路径和日志 ID。Realtime 还需在宿主实现握手认证，客户端携带有效凭证并协商 `baize.realtime.v1.json` 或 `baize.realtime.v1.protobuf`，确认返回 101。默认脚手架拒绝业务握手，`/ready` 的 204 只表明监听端口已就绪。

请求业务接口后，普通文本可直接用 `tail` 查看。默认 JSON 格式可配合 `jq` 核对请求 ID、目标组和重试情况。

```sh
tail -n 20 /www/server/nginx/logs/order-service/access.log | jq -c '{msec, hostname, scheme, request_id, log_id, uri, status, request_completion, upstream, upstream_status, request_time}'
```

**主备切换演练**仅在隔离测试环境进行。先确认状态页的 `Primary Peers` 和 `Backup Peers` 均为 UP。逐台摘除主节点并等待状态更新，每一步都发起新请求或新握手。最后一台主节点 DOWN 后，核对访问日志的 `upstream_addr` 是否指向备用节点。恢复一台主节点并等到 UP，确认新流量回到该主节点，再恢复其余节点。核对 WebSocket 日志前先关闭测试连接。

**日常滚动发布**时，确认每组至少有另一台健康节点可接流，逐步执行下表操作，每一步都在网关核对所有相关组中目标节点的 IP 和端口。多台网关需逐台确认。双主单备应逐台发布主节点，每台恢复 UP 后再操作下一台，最后在主节点健康时发布备用节点。

| 在目标节点部署根目录执行 | 直连目标端口 | 网关应观察到 |
| --- | --- | --- |
| `./bin/control status` | 所有 `/health` 返回 200，`/ready` 返回各自成功码 | 各组目标节点均为 UP |
| `./bin/control drain` | `/health` 仍为 200，`/ready` 均为 503 | 目标节点变为 DOWN，其余节点保持 UP |
| 确认摘流并等待在途请求收尾后执行 `./bin/control restart` | 启动成功后 `/health` 为 200，`/ready` 仍为 503 | 目标节点保持 DOWN |
| `./bin/control undrain` | `/ready` 恢复各自成功码 | 目标节点恢复 UP，再发布下一台 |

脚本每 1000 毫秒探测一次，超时 800 毫秒，连续失败或成功两次后切换状态，并发数为 10。若状态不变，先看网关公共错误日志中是否有模块加载或 `failed to spawn` 错误，再按第 1 步核对网络、Host、请求头、状态码及组名。异常时暂停后续节点发布。

正式逐台发布可直接运行 `./bin/deploy_local_node.sh`。它摘流后等待 30 秒，重启并通过本机健康检查后恢复接流，再等待 10 秒。脚本不查询网关状态，重启失败会保留摘流标记。已有 WebSocket 连接可能在重启时断开，客户端需支持重连和恢复订阅。
