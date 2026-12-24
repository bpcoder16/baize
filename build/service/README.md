# 单节点滚动发布

Linux amd64 的生产包和测试包都附带 `bin/deploy_local_node.sh`。滚动发布要求至少有一个启用的服务提供健康探针。若没有，请跳过滚动发布脚本，[直接运行二进制文件](#无健康探针的进程)。

在目标节点解包并更新配置后，先按[配置探针](#配置探针)确认健康地址清单非空，再从部署根目录执行以下命令。

```bash
./bin/deploy_local_node.sh
```

## 无健康探针的进程

Cron、NATS 消费者、pprof 和 Prometheus 都不提供 `/health`。如果 `disabledServices` 过滤后只剩这些服务中的一个或多个，程序仍可常驻。可在部署根目录直接启动程序。

```bash
"./bin/$(cat bin/.binary-name)" --conf ./conf/app.yaml
```

使用进程管理器时，将工作目录设为部署根目录，按 `bin/.binary-name` 中的程序名指定 `bin/` 下的可执行文件。

无健康探针时，`--health-targets` 会报告 `no enabled services with health targets` 并以状态码 1 退出。`bin/control start` 无法启动程序。即使进程已在运行，`bin/control status` 也会返回失败。

**不要对这类进程执行 `bin/control restart` 或 `bin/deploy_local_node.sh`。** `restart` 先停止旧进程，再检查健康地址，可能导致旧进程已停、新进程未启动。滚动发布脚本会调用 `restart`，失败后保留摘流标记。

## 交付监控配置

`baize new --service prometheus` 生成 `conf.example/prometheus.yaml` 和 `deploy/monitoring/`。生产包与测试包均携带所有环境的清单。正式交付使用新的空输出目录，发现源目录已移除的旧目标清单时，打包报错并保留原文件。应用启动与滚动发布均不会自动更新监控端。按[监控接入说明](monitoring/README.md)仅向 Qilin 交付本次部署对应的 `<项目名>.<环境>.yaml`，不要覆盖整个目录。

## 配置探针

首次接入请按[OpenResty 反向代理与主动健康检查](openresty/README.md)配置 Qilin 的 `baize-openresty-stack` 并验证摘流和恢复。`baize new` 为 HTTP 或 Realtime 项目生成 `deploy/openresty/`，包含说明和本项目的四份配置。生产包和测试包按原路径复制该目录，目录不存在时跳过。部署前将 `conf.d/10-<项目名>.conf` 中的 `<项目名>.example.invalid` 替换为实际域名并加入 Lego 清单。将站点文件连同 `conf.d/baize/<项目名>/` 和 `lua/lib/<项目名>/` 合入网关的 `config/openresty/`，更新 `lua/lib/baize_projects.lua`。网关独立部署，单节点发布脚本使用固定等待时间，不查询网关状态。

Gin 和每个启用的 Realtime 实例都内置 `/health` 和 `/ready`。**升级时请删除 `conf/gin.yaml` 和 `conf/realtime.<实例名>.yaml` 中的 `drainProbes` 键**，包括值为 `true` 的旧配置。保留该键会触发未知字段错误。宿主自定义路由应避开这两个路径。配置远端 OpenResty 主动探测每个对外端口的 `GET /ready`。可接流时 Gin 返回 200，Realtime 返回 204，摘流时都返回 503。Gin 启用 `requireLogID` 时，网关探测请求也要携带 `PIXIU-Log-Id`。首次使用前应先让线上节点运行支持探针的版本，并确认 OpenResty 已开始探测。

部署主机需要 Bash、curl 和支持 `-s KILL` 的 `timeout` 命令。`control` 使用 `timeout` 将健康地址发现也限制在启动时限内。Baize CLI 读取 `conf/app.yaml`，根据实际启用的服务，从 `http.yaml` 和各 Realtime 实例配置的 `addr` 生成健康地址。可在部署根目录单独查看清单，每行包含服务名和 URL，以制表符分隔。

```bash
"./bin/$(cat bin/.binary-name)" --health-targets
```

## 启动与状态检查

`control start` 从 `bin/.binary-name` 读取程序名，调用程序的 `--health-targets` 取得本机健康地址。如果进程已存在，直接检查该进程。每轮先确认进程存活，再携带 `PIXIU-Log-Id` 依次请求各个 `/health`。第一个失败就结束该轮，隔 1 秒从首个地址重试。同一轮全部返回 HTTP 200 且进程仍存活时，立即返回成功。

脚本内的 `START_LIMIT=900` 同时限定启动总秒数和检查轮数，任一先到就返回失败。读取地址、等待进程出现和健康检查共用截止时间。单个请求最多 2 秒，剩余不足 2 秒时使用剩余时间。地址读取失败或清单为空也会返回失败。`control restart` 先停止旧进程，再执行同一套启动检查，停止阶段单独计时。启动时仅在最终失败后记录最后一次探测错误。`control status` 只做一轮检查，探测失败时立即记录错误。

## 发布顺序

1. 执行 `control drain`，等待 30 秒，给 OpenResty 通过 `/ready` 摘流和在途请求收尾留出时间。
2. 执行 `control restart`，等待本机所有健康地址通过检查。重启失败时脚本返回非零并保留摘流标记。
3. 执行 `control undrain`，等待 10 秒，让 OpenResty 通过 `/ready` 恢复接流。此时脚本返回成功，流水线可以继续下一台。等待期间若收到可捕获的中断信号，脚本会尝试重新写入摘流标记。

发布脚本默认从自身所在的 `bin/` 定位部署根目录。需要指定其他部署目录时，可设置 `SERVICE_DIR`。

## 预发机同步配置

生产包和测试包都提供可执行的 `bin/sync_files.sh`。预发流水线先解压新包，从部署根目录执行 `./bin/sync_files.sh local` 更新本机配置。预发服务重启成功后，再用同一份脚本向正式节点推送配置。

下面的示例假设部署根目录为 `/srv/example`，其中的 `output.tgz` 解压后会生成 `bin/`。请按部署环境替换目录、文件属主和 SSH 主机列表。

```bash
set -e
cd /srv/example
tar -xzf output.tgz

./bin/sync_files.sh local \
    --source /srv/example-config/config \
    --target /srv/example/conf \
    --backup /srv/example-config/backup

# 设置文件属主后重启服务。无健康探针时改用宿主的进程管理器重启。
./bin/control restart

./bin/sync_files.sh remote \
    --source /srv/example-config/config \
    --target /srv/example/conf \
    --hosts deploy@app-01,deploy@app-02
```

传入 `--backup` 时，脚本在本机复制前归档**源目录**，生成 `config.YYYYMMDDHHMMSS.tar.gz`，备份目录最多保留 10 份匹配 `config.*.tar.gz` 的归档。建议每个服务使用独立的备份目录。

两种模式都会覆盖目标目录下的同名文件，并保留目标独有的文件。`remote` 通过 SSH 和 tar 逐台传输，任一主机失败时以非零状态退出。此前已推送的节点保留已写入的配置。正式节点的重启由各自的发布流程执行。
