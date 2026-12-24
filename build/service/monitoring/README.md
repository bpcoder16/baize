# 将应用接入 Qilin 监控

`baize new --service prometheus order-service` 会生成本文和一个 Prometheus 文件发现清单。
业务进程从 `conf/prometheus.yaml` 读取监控设置。监控端单独接收
`<项目名>.<环境>.yaml`，每次只交付一个项目在一个环境的目标。

## 1. 确认抓取地址

启动应用后，在应用所在主机验证默认端点。

```sh
curl -fsS http://127.0.0.1:18881/metrics
```

Prometheus 容器中的回环地址通常指向容器自身。跨主机或容器抓取时，将应用的
`addr` 改为监控端可达的内网监听地址，重启应用，并从监控端验证连通性。
仅允许监控端访问此端口，请勿通过公网网关转发。同机多进程应分别配置不同的端口。

## 2. 按项目和环境维护目标

项目文件位于 `config/prometheus/scrape.d/targets/baize/<项目名>.<环境>.yaml`。
默认的 `targets: []` 不产生抓取请求。将每个进程的实际地址写成 `主机:端口`，
省略协议和路径。逐一填写实例，避免使用负载均衡地址。

以 `order-service.prod.yaml` 为例，同一角色的实例放在同一组。需要区分职责时再拆分角色。

```yaml
- targets: ["10.0.0.11:18881", "10.0.0.12:18881"]
  labels:
    env: "prod"
    service: "order-service"
    role: "api"
- targets: ["10.0.0.13:18881"]
  labels:
    env: "prod"
    service: "order-service"
    role: "worker"
```

`service` 保留项目原名。一个进程同时运行 HTTP、Realtime 和 Cron 时只登记一次，
单一角色可沿用 `default`。增加环境时另建文件，例如 `order-service.test.yaml`，
将其中每组的 `env` 改为 `test`，并换成测试节点的地址。

## 3. 选择交付文件

`make package` 和 `make package-test` 原样复制 `deploy/monitoring/` 下的所有环境。
构建类型只决定程序的构建方式。正式交付请使用新的空目录，且只从成功构建的产物中取文件。

```sh
out=$(mktemp -d) && make package OUTDIR="$out"
```

复用输出目录时，若目标目录内存在源目录已删除的 `*.yaml` 清单，打包会报错并保留旧文件。
此时请为生产包指定新的 `OUTDIR`，为测试包指定新的 `TEST_OUTDIR`。

例如部署订单服务的生产节点，只取下列文件，核对每组的 `service`、`env` 和实际地址。

```text
deploy/monitoring/config/prometheus/scrape.d/targets/baize/order-service.prod.yaml
```

## 4. 部署并验证

接入前，确认 Qilin 监控包已提供统一的 `baize` 抓取任务，使用 HTTP 请求 `/metrics`，
并通过 `file_sd_configs` 读取 `/etc/prometheus/scrape.d/targets/baize/*.yaml`。
缺少该任务时，单独复制目标清单不会启动抓取。

将选中的文件交付到监控部署包的 `config/prometheus/scrape.d/targets/baize/`。
请勿同步整个目录或用空模板覆盖已有目标。保留其他项目和环境的清单。
更新时先在同一目录写入 `.tmp` 文件，写完再重命名为目标文件。新增项目复用同一抓取任务。

在 Prometheus 的 Targets 页面核对实例数量和标签。查询
`up{job="baize",service="order-service",env="prod"}`，每个可正常抓取的实例应返回 `1`。
实例下线时从清单移除对应地址并重新交付。停用整个项目时，在监控端移除该项目对应环境的文件。
删除业务仓库中的文件不会自动影响监控端。
