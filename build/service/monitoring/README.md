# 将应用接入 Qilin 监控

`baize new --service prometheus order-service` 会生成本文和一份 Prometheus 文件发现模板。
业务进程从 `conf/prometheus.yaml` 读取监听设置。各集群在部署侧独立维护实际抓取目标，
每次只发布一个项目在一个环境的清单。

`make package` 和 `make package-test` 均不复制模板，也不会更新监控端。
升级 Baize 不会自动迁移旧目录。已有项目可沿用部署侧的清单，业务仓库只保留模板。

## 1. 确认抓取地址

启动应用后，在应用所在主机验证默认端点。

```sh
curl -fsS http://127.0.0.1:18881/metrics
```

Prometheus 容器中的回环地址通常指向容器自身。跨主机或容器抓取时，将应用的
`addr` 改为监控端可达的内网监听地址，重启应用，并从监控端验证连通性。
仅允许监控端访问此端口，请勿通过公网网关转发。同机多进程应分别配置不同的端口。

## 2. 从项目模板准备目标清单

首次接入时，将业务项目中的模板复制到目标集群的配置工作区，放在 Prometheus 抓取目录外。

```text
deploy.example/monitoring/config/prometheus/scrape.d/targets/baize/order-service.prod.yaml
```

在部署侧将副本命名为 `<项目名>.<环境>.yaml`。模板中的 `targets: []` 不产生抓取请求。
将各进程的实际地址写成 `主机:端口` 或 `[IPv6]:端口`，省略协议和路径。
逐一填写实例，避免使用负载均衡地址。

同一组的所有地址共用 `labels`。以 `order-service.prod.yaml` 为例，两个 API 节点可以放在一组，
由 Prometheus 自动生成的 `instance`（主机和端口）区分。后台进程使用另一组 `role`。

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

### 按节点命名（可选）

**当前 Qilin 预检只接受 `env`、`service`、`role` 三个标签。** 在监控端支持 `node` 前，
请使用上面的分组方式，或省略下面的 `node` 行。

为每个 API 节点指定名称时，用以下两组替换上面的 API 组，避免重复登记。
`node` 只填稳定的节点名，IP 和端口由 `instance` 提供。节点的职责仍由 `role` 表示。

```yaml
- targets: ["10.0.0.11:18881"]
  labels:
    env: "prod"
    service: "order-service"
    role: "api"
    node: "order-service-01"
- targets: ["10.0.0.12:18881"]
  labels:
    env: "prod"
    service: "order-service"
    role: "api"
    node: "order-service-02"
```

## 3. 在监控端预检并发布

Qilin 的 `baize-monitoring` 用于监控 Baize 项目，`baize-monitoring-nats` 还可监控外部 NATS。
两个包的 `baize` 任务都通过 `file_sd_configs` 读取 `/etc/prometheus/scrape.d/targets/baize/*.yaml`，
每 30 秒抓取一次 HTTP `/metrics`。

核对待发布清单各组的 `service`、`env` 和实际地址。在解压后的 **Qilin 监控部署包根目录**
执行只读预检，需 Python 3.9+ 和 PyYAML。将示例路径换成待发布文件的实际路径。

```sh
python3 ./check-baize-targets.py --candidate /path/to/order-service.prod.yaml
```

`--candidate` 要求至少一个目标，模拟替换同名文件，并与其他项目和环境的清单一起检查地址重复。
通过后，按监控包内 `example/baize/README.md` 的步骤备份并串行发布。在
`config/prometheus/scrape.d/targets/baize/` 下创建临时子目录，写完文件后再将它原子移到上一级目录，保留原文件名。
请勿同步整个目录。只更新目标清单无需重启 Prometheus。

## 4. 验证与下线

在 Prometheus 的 Targets 页面核对实例数量、地址和标签。查询
`up{job="baize",service="order-service",env="prod"}`，每个实例应返回 `1`。
返回 `0` 时查看抓取错误，查不到实例时核对文件路径、读取权限和标签。至少成功抓取两次后再查看速率。
扩缩容或节点迁移时，更新部署侧清单，按第 3 节重新预检并发布，无需重新构建业务程序。
停用整个项目时，在监控端移除该项目对应环境的文件。
删除业务仓库中的文件不会自动影响监控端。
