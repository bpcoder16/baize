# OpenResty 反向代理与主动健康检查

滚动发布时，OpenResty 直接请求每个节点、每个对外端口的 `GET /ready`，将摘流节点移出新流量的候选列表。应用的 `bin/control` 用 `/health` 判断本机能否完成启动。网关如果改查 `/health`，就无法识别正在摘流的节点。

| 服务 | 运行中可接流时的 /ready | 运行中摘流后的 /ready | 运行中的 /health |
| --- | --- | --- | --- |
| HTTP Gin | 200 | 503 | 200 |
| Realtime | 204 | 503 | 200 |

## 1. 从项目模板准备网关配置

Baize 生成的网关配置依赖 Qilin 的 `baize-openresty-stack`。先按 Qilin 仓库
`package/baize-openresty-stack/README.md` 部署网关。公共日志格式、WebSocket 映射、
共享内存、健康状态页、Worker 入口、项目清单和 `qilin.baize_ready` 探针由网关统一提供。
Go 应用的构建和启动流程保持独立。

网关在 `/etc/qilin/openresty/conf.d/snippets/` 提供代理片段。每个 HTTP 路由引入
`proxy-http.inc`，每个 WebSocket 路由引入 `proxy-websocket.inc`。两者已包含
`proxy-common.inc`，项目只需配置路由、`proxy_pass` 和日志。

以 `baize new --service http --service realtime:app order-service` 为例，脚手架生成本文和四份网关配置模板。
配置目录与 Qilin 的 `assets/example/openresty/` 一致，站点的默认域名为 `order-service.example.invalid`。
仅启用 HTTP 或 Realtime 时只生成相应的上游组、路由和探测调用。后台项目跳过整个目录。

```text
deploy.example/openresty/
├── README.md
├── conf.d/
│   ├── 10-order-service.conf
│   └── baize/order-service/
│       ├── upstream.conf
│       └── location.conf
└── lua/lib/order-service/
    └── healthcheck.lua
```

首次接入时，将业务项目 `deploy.example/openresty/` 下的 `conf.d/` 和 `lua/` 按原目录结构
复制到目标集群的配置工作区。以下步骤均修改部署侧副本。各集群独立维护域名、节点 IP、
端口、权重和主备关系，业务仓库只保留模板。

`make package` 和 `make package-test` 均不复制模板，也不会发布网关配置。
升级 Baize 不会自动迁移旧目录或刷新项目模板，已有项目的迁移步骤见第 3 节。

### 核对应用和探测清单

```lua
local check = require "qilin.baize_ready"

check("order_service_http", "order-service", 200)
check("order_service_ws_app", "order-service", 204)
```

- 参数依次是 upstream 组名、探测请求的 Host 和唯一成功状态码。公共探针固定请求 `/ready`。
  项目名前缀中的连字符转为下划线，`_ws_` 后保留实例原名。Host 默认取项目名，有域名校验时改为实际允许的值。
- 脚本携带 `PIXIU-Log-Id: gateway-probe`，以兼容 Gin 的 `requireLogID`。Realtime 使用普通 HTTP 探测，无需发起 WebSocket 握手。
- 以各环境的 `conf/app.yaml` 中的 `disabledServices`、`conf/http.yaml` 和 `conf/realtime.<实例名>.yaml` 为准。增删、禁用服务或调整端口、路径后，同步更新探测清单和代理配置。
- 默认监听回环地址。跨机器部署时，将应用的 `addr` 改为网关可达的内网监听地址，用防火墙限制来源。示例使用两台节点，HTTP 端口为 8880，Realtime 端口为 8881，升级路径为 `/ws/app`。多个 Realtime 实例按声明顺序从 8881 递增，跳过 pprof 和 Prometheus 的保留端口 18880、18881，每个实例占用独立的端口和 `/ws/<实例名>` 路径。

### 选择主节点和备用节点

HTTP 和每个 Realtime 实例各有一个独立的 `upstream` 组。每组通过同名的 `zone` 在同一网关的 worker 之间共享节点状态。默认大小为 512 KiB，可满足 64 KiB 系统页下至少 8 页的要求。已有项目请在每组内添加或更新 `zone` 指令，例如 `zone order_service_ws_app 512k;`，保留原有节点、端口和权重。

在 `conf.d/baize/<项目名>/upstream.conf` 中按组配置节点。默认启用两台等权主节点，第三台的 `backup` 行已注释。将示例 IP 和端口替换为实际值，按需选择以下部署方式。

| 部署方式 | 如何修改每个 upstream 组 | 新流量如何分配 |
| --- | --- | --- |
| 双主 | 保留两个 `weight=1`，保持备用行注释 | 两台健康时等权分流，一台摘流后由另一台承接 |
| 双主单备 | 取消 `10.0.0.13` 所在的 `backup` 行注释 | 两台主节点均不可用后，由健康的备用节点接管 |
| 单主单备 | 仅保留一台主节点，启用备用行 | 主节点摘流时由备用节点接管，主节点恢复后新流量回到主节点 |
| 主节点容量不同 | 例如将两台主节点的权重设为 `weight=2` 和 `weight=1` | 两台健康时按约 2∶1 分配新请求或握手，已有连接不迁移 |

例如，HTTP 双主单备启用后的配置如下。

```nginx
upstream order_service_http {
    zone order_service_http 512k;
    server 10.0.0.11:8880 weight=1 max_fails=0;
    server 10.0.0.12:8880 weight=1 max_fails=0;
    server 10.0.0.13:8880 backup max_fails=0;
    keepalive 64;
}
```

Realtime 各组独立切换，使用各实例的监听端口。Lua 会主动探测同组的主备节点，无需为备用节点新增 `check()`。即使备用节点显示 UP，只要还有可用主节点，它通常也不会收到业务流量。`backup` 只影响网关选路，备用进程中的 Cron、NATS 消费者仍可运行。按业务需要在该节点的 `conf/app.yaml` 中通过 `disabledServices` 禁用相应服务。

先让所有节点运行支持探针的版本。从网关容器逐台直连，检查以下命令分别输出 200 和 204，再启用主动检查。启用备用节点时，把它的实际地址也加入检查列表。只检查各节点已启用的端口。

```sh
for ip in 10.0.0.11 10.0.0.12; do
    for port in 8880 8881; do
        docker compose exec -T openresty curl --noproxy '*' --max-time 2 -sS -o /dev/null -w "$ip:$port %{http_code}\n" \
            -H 'Host: order-service' -H 'PIXIU-Log-Id: gateway-probe' "http://$ip:$port/ready"
    done
done
```

## 2. 在网关接入项目

以下路径以 Qilin 网关部署目录为根。也可以在继承 `baize-openresty-stack` 的业务子模板中按相同布局维护 `assets/config/openresty/`。

1. **配置站点**。将部署侧副本 `conf.d/10-order-service.conf` 中的
   `order-service.example.invalid` 替换为实际的小写完整域名，在 Lego 清单
   `config/lego/openresty/domains.conf` 中登记同一域名。每个站点只填一个域名。
   站点在 `server` 块外引入项目的 `upstream.conf`，块内通过 `snippets/https.inc` 按域名加载证书，
   再引入 `location.conf`，其余路径返回 404。
2. **合入项目文件**。按第 1 节替换示例节点。将部署侧副本中的
   `conf.d/10-order-service.conf`、`conf.d/baize/order-service/` 和 `lua/lib/order-service/`
   按原相对路径合入网关的 `config/openresty/`，保留已有项目和公共文件。
   网关自动加载顶层站点文件，避免重复引入。核实网关有 `lua/lib/qilin/baize_ready.lua`。
3. **登记探针**。在网关的 `config/openresty/lua/lib/baize_projects.lua` 中加入项目原名。
   即使有多个端口，每个项目也只列一次。只部署本项目时使用以下清单。

```lua
return { "order-service" }
```

网关的 `lua/handlers/init_worker.lua` 根据清单逐项加载 `<项目名>.healthcheck`。
项目文件放到目录后仍需登记。首次启用时将站点和清单一起发布，按第 5 节验证。

## 3. 新增、变更和迁移

- **新增**。为新项目重复第 2 节，保留已有站点和清单项。例如
  `return { "order-service", "account-service" }`。确保每个 upstream 组名在同一网关上唯一。
  `order-service` 和 `order_service` 的前缀相同，冲突时同步调整组名、`zone`、`proxy_pass` 与探针。
- **更新**。只替换本项目有变化的文件。增减端口需同时核对上游组、路由和探测调用。
  只修改 Lua 也需要重载网关。常规应用发布未更改网关配置时无需重载。
- **停用**。从清单移除项目名，并将对应的顶层站点移出加载范围。确认重载和验收成功后再清理旧文件。
- **升级代理配置**。先升级网关或补齐上述三个片段，再部署新版 `location.conf`。
  旧项目可继续使用原有内联配置。迁移时逐个路由核对自定义请求头、超时和重试策略，
  用相应的协议片段替换已有的同类指令，避免重复配置。
- **旧项目迁移**。先备份原配置。旧版 `deploy/openresty/` 中的实际集群配置移交部署侧管理。
  在临时目录用相同项目名和服务选项运行新版 `baize new`，
  将生成的 `conf.d/10-<项目名>.conf` 与已有站点合并，保留实际域名、节点、端口、权重和自定义路由。
  同一个项目只加载一份站点配置。将原 `conf/baize/<项目名>/` 迁至 `conf.d/baize/<项目名>/`，
  按第 4 节更新日志路径。将 `lua/<项目名>/healthcheck.lua` 迁至 `lua/lib/<项目名>/`，
  参照第 1 节改用公共探针，去掉原有的探测实现和调用中的路径参数。
  将旧公共入口注册的项目名合并到网关清单，停止分发旧的 `conf/baize/http.conf` 和
  `lua/init_worker.lua`，不要覆盖网关的公共文件。

## 4. 核对代理行为和日志

- **HTTP 路由**由脚手架的 `/v1` 路由组决定。默认代理 `/v1/` 下的请求，`proxy_pass` 不附加 URI，原始业务前缀会传给 Gin。业务改用其他前缀时同步修改 location。若还需处理恰好为 `/v1` 的请求，单独配置精确匹配。避免向公网开放后端探针。
- **转发地址**按网关直连客户端配置。HTTP 和每个 WebSocket 路由都用 `$remote_addr` 覆盖 `X-Real-IP` 与 `X-Forwarded-For`，用 `$scheme` 设置 `X-Forwarded-Proto`。升级时检查所有路由，直连场景将旧的 `$proxy_add_x_forwarded_for` 换成 `$remote_addr`。HTTP 在 `conf/gin.yaml`、WebSocket 在各 `conf/realtime.<实例>.yaml` 中分别配置 `trustedProxies`，只填写后端实际看到的可信 OpenResty 来源 IP 或 CIDR。前置 CDN 或负载均衡时，先在网关按可信来源配置真实 IP 和协议。Realtime 用 `Session.ClientIP()` 获取客户端 IP，`Session.RemoteAddr()` 保留直连对端地址和端口。
- **失败切换**使用主动检查，示例 `max_fails=0` 关闭被动失败计数。HTTP 的 `proxy_next_upstream_tries 2` 包含首次尝试。若两台故障主节点尚未被标记为 DOWN，同一请求可能用完两次机会，未能尝试备用节点。双主单备可在评估延迟预算后改为 3，仅对符合重试条件的请求生效。写请求不要开启 `non_idempotent` 重试。WebSocket 握手可能消耗一次性票据，已禁用代理重试。
- **WebSocket 握手**按实例精确匹配路径，保留 Upgrade 和 Origin。网关终止 TLS 或外部端口与后端不同时，在宿主 `internal/realtime/server.go` 的 `Transport.AllowedOrigins` 中显式列出允许的网页来源，例如 `https://app.example.invalid`。默认同源校验依据后端 TLS 状态和 Host，仅设置转发协议头不足以通过校验。读写超时示例为 120 秒，按实际心跳调整。详见 [WebSocket 代理说明](https://nginx.org/en/docs/http/websocket.html)。

### 每个项目一份访问日志

网关的 `conf.d/00-baize.conf` 定义两种格式。默认使用 `baize_access_json`，每行一个 JSON 对象，便于日志平台采集。普通文本格式 `baize_access` 适合直接查看。两种格式记录相同的 22 个字段，均省略查询串、Referer、Cookie 和认证头。

每个项目在 `conf.d/baize/<项目名>/location.conf` 中独立选择格式。HTTP 和全部 Realtime 实例共用该项目的 `/var/log/openresty/<项目名>.access.log`，文件名保留项目名中的连字符。例如 `order-service` 的默认配置如下。

```nginx
access_log /var/log/openresty/order-service.access.log baize_access_json;
# access_log /var/log/openresty/order-service.access.log baize_access;
```

**切换为普通文本**时，在该项目的每个 HTTP 和 WebSocket location 中注释第一行，取消第二行的注释。每个 location 只启用一行，避免同一请求重复写入。其他项目可继续使用 JSON。按第 5 步检查配置并重载。

网关已挂载并轮转 `/var/log/openresty/` 下的日志，接入项目无需新增日志子目录。
旧配置若曾用 `baize_access` 表示 JSON，迁移时应将需要保留 JSON 的路由统一改用 `baize_access_json`。

从 18 个字段升级时，普通文本在原有字段末尾追加四个具名字段。按固定列数解析文本或严格校验 JSON 字段的采集器需要同步更新。切换格式不会转换已有记录。按需轮转旧文件，并同步调整采集规则。重载前已建立的 WebSocket 可能在断开时仍按旧格式写入，切换期间应兼容两种格式。

#### 同一请求的两种日志示例

默认 JSON 格式如下，实际写入时每条记录占一行。

```json
{"time":"2026-12-10T11:30:00+08:00","msec":1796873400.123,"hostname":"gateway-01","request_id":"a8f37d21","log_id":"a8f37d21","remote_addr":"192.0.2.10","host":"order.example.invalid","scheme":"https","method":"GET","uri":"/v1/orders","protocol":"HTTP/1.1","status":200,"request_completion":"OK","request_length":180,"body_bytes_sent":512,"request_time":0.035,"upstream":"order_service_http","upstream_addr":"10.0.0.11:8880","upstream_status":"200","upstream_connect_time":"0.001","upstream_header_time":"0.032","upstream_response_time":"0.033"}
```

普通文本中的方括号依次表示请求总字节数和响应正文字节数。

```text
2026-12-10T11:30:00+08:00 - 0.035 - 200 - order.example.invalid - GET /v1/orders HTTP/1.1 - [180/512] - order_service_http - 10.0.0.11:8880 - 200 - 0.001 - 0.032 - 0.033 - 192.0.2.10 - request_id=a8f37d21 - log_id=a8f37d21 - msec=1796873400.123 - hostname=gateway-01 - scheme=https - request_completion=OK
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

每个 HTTP 和 WebSocket 代理 location 都包含下面的指令。同一项目的所有实例共用 `/var/log/openresty/<项目名>.error.log`，目录与访问日志相同。切换访问日志格式时保留此行。

```nginx
error_log /var/log/openresty/order-service.error.log warn;
```

- **记录范围**为 `warn` 及以上级别，包括代理连接被拒绝、上游超时和无可用节点等。一次请求尝试多个节点时可能记录多条错误，后端正常返回的 HTTP 500 也可能没有对应错误记录。统计请求错误率时应使用项目访问日志的 `status`，排查重试时再看 `upstream_status`。
- **日志继承**按错误发生时的配置层级判断。代理 location 显式设置 `error_log` 后，不再继承上层错误日志，相关错误通常不会同时写入站点或网关公共日志。网关启动、worker 初始化、Lua 主动探测等问题仍需查看网关公共错误日志或启动输出。
- **升级和采集**时，在已有项目的每个代理 location 中补上该指令，替换项目名。确认网关能写入日志目录，将 `/var/log/openresty/<项目名>.error.log` 纳入采集、告警和轮转，保留公共日志采集。
- **敏感信息**需要单独处理。错误日志使用 Nginx 原生格式，不受访问日志的 `log_format` 控制，可能包含带票据的完整 URL。限制读取权限和保留时间，采集时对查询参数脱敏。

## 5. 加载并验证摘流

在网关的 Compose 目录执行以下命令。先备份当前可用的配置和 Lua 文件，校验通过后再重载。
语法检查无法确认 Worker 已成功启动探测。

```sh
docker compose exec -T openresty openresty -t -c /usr/local/openresty/nginx/conf/nginx.conf &&
    docker compose exec -T openresty openresty -s reload -c /usr/local/openresty/nginx/conf/nginx.conf
docker compose exec -T openresty tail -n 50 /var/log/openresty/error.log
docker compose exec -T openresty tail -n 50 /var/log/openresty/order-service.error.log
docker compose exec -T openresty curl -fsS http://127.0.0.1:18080/__upstream_health
```

状态页只允许网关容器内访问，不记录访问日志，同端口的其他路径返回 404。不要将该端口转发到公网。读取报告失败时返回 503，详情见网关公共错误日志。读取成功时返回 200，首行显示处理请求的 worker PID，随后列出各组节点。节点摘流时的 `DOWN` 和未注册探测时的 `NO checkers` 会保留在报告中。发现缺组或 `NO checkers` 时暂停发布并检查注册和探测日志。

用已注册的 HTTP 接口核对路径和日志 ID。Realtime 还需在宿主实现握手认证，客户端携带有效凭证并协商 `baize.realtime.v1.json` 或 `baize.realtime.v1.protobuf`，确认返回 101。默认脚手架拒绝业务握手，`/ready` 的 204 只表明监听端口已就绪。

请求业务接口后，普通文本可直接用 `tail` 查看。默认 JSON 格式可配合 `jq` 核对请求 ID、目标组和重试情况。

```sh
docker compose exec -T openresty tail -n 20 /var/log/openresty/order-service.access.log | jq -c '{msec, hostname, scheme, request_id, log_id, uri, status, request_completion, upstream, upstream_status, request_time}'
```

**主备切换演练**仅在隔离测试环境进行。先确认状态页的 `Primary Peers` 和 `Backup Peers` 均为 UP。逐台摘除主节点并等待状态更新，每一步都发起新请求或新握手。最后一台主节点 DOWN 后，核对访问日志的 `upstream_addr` 是否指向备用节点。恢复一台主节点并等到 UP，确认新流量回到该主节点，再恢复其余节点。核对 WebSocket 日志前先关闭测试连接。

**日常滚动发布**时，确认每组至少有另一台健康节点可接流，逐步执行下表操作，每一步都在网关核对所有相关组中目标节点的 IP 和端口。多台网关需逐台确认。双主单备应逐台发布主节点，每台恢复 UP 后再操作下一台，最后在主节点健康时发布备用节点。

| 在目标节点部署根目录执行 | 直连目标端口 | 网关应观察到 |
| --- | --- | --- |
| `./bin/control status` | 所有 `/health` 返回 200，`/ready` 返回各自成功码 | 各组目标节点均为 UP |
| `./bin/control drain` | `/health` 仍为 200，`/ready` 均为 503 | 目标节点变为 DOWN，其余节点保持 UP |
| 确认摘流并等待在途请求收尾后执行 `./bin/control restart` | 启动成功后 `/health` 为 200，`/ready` 仍为 503 | 目标节点保持 DOWN |
| `./bin/control undrain` | `/ready` 恢复各自成功码 | 目标节点恢复 UP，再发布下一台 |

网关公共探针默认每 1000 毫秒探测一次，超时 800 毫秒，连续失败或成功两次后切换状态，并发数为 10。若状态不变，先看网关公共错误日志中是否有模块加载或 `failed to spawn` 错误，再按第 1 步核对网络、Host、请求头、状态码及组名。异常时暂停后续节点发布。

正式逐台发布可直接运行 `./bin/deploy_local_node.sh`。它摘流后等待 30 秒，重启并通过本机健康检查后恢复接流，再等待 10 秒。脚本不查询网关状态，重启失败会保留摘流标记。已有 WebSocket 连接可能在重启时断开，客户端需支持重连和恢复订阅。
