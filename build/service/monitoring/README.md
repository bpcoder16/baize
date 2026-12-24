# 将 [[.Name]] 接入 Qilin 监控

`baize-monitoring` 和 `baize-monitoring-nats` 共用 `baize` 抓取任务。
项目只保存模板，`make package` 和 `make package-test` 均不发布监控清单。

## 1. 确认指标端点

应用默认监听 `127.0.0.1:18881`。在应用主机上验证默认端点。

```sh
curl -fsS http://127.0.0.1:18881/metrics
```

跨主机或容器抓取时，将 `conf/prometheus.yaml` 的 `addr` 改为监控端可达的内网地址，
重启应用并从监控端验证连通性。仅允许监控端访问。同机不同进程使用不同端口。

## 2. 填写项目清单

首次接入时，将以下模板复制到部署侧的工作目录。每个集群独立维护实际地址。

```text
deploy.example/monitoring/config/prometheus/scrape.d/targets/baize/[[.Name]].prod.yaml
```

- 将默认的 `targets: []` 换成实际进程地址，如 `10.0.0.11:18881`。不要填写负载均衡地址。
- 保留 `service: "[[.Name]]"`。测试环境另建 `[[.Name]].test.yaml`，将每组的 `env` 改为 `test`。
- 每个进程只登记一次。混合部署可用 `role: "default"`，独立部署时按角色分组。
- 同一组可以填写多个地址，Prometheus 用 `instance` 区分。若要命名节点，按模板示例拆组，
  为每个地址设置稳定的 `node`，如 `[[.Name]]-01`。其他组可以省略 `node`。

## 3. 发布和验收

按 Qilin 监控包内 `example/baize/README.md` 备份旧清单，
将填好地址的单份清单原子发布到 `config/prometheus/scrape.d/targets/baize/`。
`file_sd_configs` 自动发现变更，无需重启 Prometheus。扩缩容只更新部署侧清单。

在 Prometheus Targets 核对生产实例数量、地址和标签，再查询本项目的抓取状态。

```promql
up{job="baize",service="[[.Name]]",env="prod"}
```

每个预期实例都应返回 `1`。返回 `0` 时查看抓取错误，缺少实例时按随包说明排查清单。
默认每 30 秒抓取一次，至少成功抓取两次后再查看速率。
