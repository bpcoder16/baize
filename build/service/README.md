# 单节点滚动发布

Linux amd64 的生产包和测试包都附带 `bin/deploy_local_node.sh`。在目标节点解包并更新配置后，从部署根目录执行以下命令。

```bash
./bin/deploy_local_node.sh
```

## 配置探针

Gin 和每个启用的 Realtime 实例都内置 `/health` 和 `/ready`。**升级时请删除 `conf/gin.yaml` 和 `conf/realtime.<实例名>.yaml` 中的 `drainProbes` 键**，包括值为 `true` 的旧配置。保留该键会触发未知字段错误。宿主自定义路由应避开这两个路径。配置远端 OpenResty 主动探测每个对外端口的 `GET /ready`。可接流时 Gin 返回 200，Realtime 返回 204，摘流时都返回 503。Gin 启用 `requireLogID` 时，网关探测请求也要携带 `PIXIU-Log-Id`。首次使用前应先让线上节点运行支持探针的版本，并确认 OpenResty 已开始探测。

部署主机需要 Bash、curl 和支持 `-s KILL` 的 `timeout` 命令。`control` 使用 `timeout` 将健康地址发现也限制在启动时限内。Baize CLI 读取 `conf/app.yaml`，根据实际启用的服务，从 `http.yaml` 和各 Realtime 实例配置的 `addr` 生成健康地址。可在部署根目录单独查看清单，每行包含服务名和 URL，以制表符分隔。

```bash
"./bin/$(cat bin/.binary-name)" --health-targets
```

## 启动与状态检查

`control start` 从 `bin/.binary-name` 读取程序名，调用程序的 `--health-targets` 取得本机健康地址。如果进程已存在，直接检查该进程。每轮先确认进程存活，再携带 `PIXIU-Log-Id` 依次请求各个 `/health`。第一个失败就结束该轮，隔 1 秒从首个地址重试。同一轮全部返回 HTTP 200 且进程仍存活时，立即返回成功。

脚本内的 `START_LIMIT=900` 同时限定启动总秒数和检查轮数，任一先到就返回失败。读取地址、等待进程出现和健康检查共用截止时间。单个请求最多 2 秒，剩余不足 2 秒时使用剩余时间。地址读取失败或清单为空也会返回失败。`control restart` 先停止旧进程，再执行同一套启动检查，停止阶段单独计时。`control status` 只做一轮检查。

## 发布顺序

1. 执行 `control drain`，等待 30 秒，给 OpenResty 通过 `/ready` 摘流和在途请求收尾留出时间。
2. 执行 `control restart`，等待本机所有健康地址通过检查。重启失败时脚本返回非零并保留摘流标记。
3. 执行 `control undrain`，等待 10 秒，让 OpenResty 通过 `/ready` 恢复接流。此时脚本返回成功，流水线可以继续下一台。等待期间若收到可捕获的中断信号，脚本会尝试重新写入摘流标记。

发布脚本默认从自身所在的 `bin/` 定位部署根目录。需要指定其他部署目录时，可设置 `SERVICE_DIR`。
