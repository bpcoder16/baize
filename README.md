<p align="center">
  <img src="assets/baize-logo.png" width="160" alt="白泽 Baize 吉祥物">
</p>

<h1 align="center">白泽 · Baize</h1>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.3%2B-00ADD8?logo=go&logoColor=white" alt="Go 1.27.3+"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue.svg" alt="Apache License 2.0"></a>
</p>

**Baize 是基于 Pixiu 的 Go 业务复用库。** 如果你的多个应用都需要验证请求身份、确认文件上传，或在数据库事务提交后可靠地发送消息，可以直接接入对应的业务包。Baize 也提供统一的启动入口，让 HTTP 服务、定时任务和消息消费者共用一套配置、日志和停机流程。

Pixiu 提供数据库连接、WebSocket、NATS 等基础组件。Baize 在这些组件上实现业务流程，应用负责自己的路由、权限规则和部署配置。Baize 的 Go 业务代码通过 Pixiu 的 `infra/httpcall` 发送 HTTP 请求。唯一例外是 `oss.MD5FromURL`，它通过 `http.DefaultClient` 流式下载文件并计算摘要，不写调用日志。[Pixiu 项目](https://github.com/bpcoder16/pixiu)

## 可以用它做什么

| 需求 | Baize 提供的能力 | 从这里开始 |
| --- | --- | --- |
| 搭建 Go 服务 | 按清单初始化资源，运行 Gin HTTP、Cron、NATS 消费者或 WebSocket 服务，退出时排空请求并回收资源 | [快速开始](#快速开始) |
| 接入 HTTP 认证 | 应用提供令牌校验函数，Gin 路由选择必须登录或允许游客访问，下游从请求上下文读取身份 | [认证契约](httpauth/doc.go) · [Gin 用法](middleware/ginauth/doc.go) |
| 服务间 AppID 鉴权 | Go 调用方签名、Python 接入示例、服务端验签和 Redis 防重放，Gin 路由声明权限 | [接入说明](service/appauth/README.md) · [服务端配置模板](conf.example/baize.appauth.yaml) |
| 让客户端直传文件 | 按场景签发阿里云 OSS 临时凭据，核对对象、批量确认记录并生成访问地址，也支持服务端直接上传 | [OSS 接入指南](docs/oss-upload-integration.md) |
| 生成可转发的页面链接 | 用类型化请求生成加密链接，由宿主的 Gin 路由分发到对应 handler。在分享配置中按编号填写 Base64 密钥，保留旧密钥和页面版本可持续打开历史链接 | [分享接入与双向兼容](docs/share-design.md) · [轮换配置示例](conf.example/baize.share.yaml) |
| 可靠地发送业务事件 | 在写业务数据的同一事务中登记 Outbox 消息，提交后投递至 NATS JetStream，由 Cron 补偿待发任务 | [事务发件箱](#事务发件箱) |
| 向在线客户端推送 | 通过 WebSocket 按用户、设备或 Topic 推送，按 `scene/action` 路由请求，支持 JSON 和 Protobuf | [会话与推送示例](service/realtime/doc.go) |
| 避免多个任务同时处理同一资源 | 使用单节点 Redis 的固定租期锁，支持等待获取、单次尝试和一次获取多个键 | [锁的使用约定](service/lockx/doc.go) · [Redis 实现](service/lockx/redislock/doc.go) |

也可单独使用业务编号、时间格式化和姓名脱敏工具。例如 `display.MaskName("张三")` 返回 `张*`。业务编号带时间和随机尾号，需要唯一性时应在存储层设置唯一约束。[业务编号](bizid/doc.go) · [展示工具](display/doc.go)

## 快速开始

### 用脚手架创建服务

发布包含 `cmd/baize` 的标签后，以下命令可用于安装和更新 CLI。将 `@latest` 换成具体标签可复现同一模板。

```sh
go install github.com/bpcoder16/baize/cmd/baize@latest
baize version
baize new --service http order-service
cd order-service
cp -R conf.example conf
go run .
```

`baize new` 需要本机安装 Git 并设置提交者的姓名和邮箱。生成完成后会在新目录初始化 `main` 分支，提交 `初始化完成 Baize 骨架代码`。初始提交失败时，CLI 会返回 Git 错误并清理暂存目录。若上级目录有 `go.work`，可在新项目目录执行 `go work use .` 将其加入工作区，或用 `export GOWORK=off` 独立运行。

项目名同时用作目录名和 Go 模块名。资源和服务按选项生成，省略两类选项时只创建基础骨架。上面的命令显式启用了 Gin HTTP，可通过 `/health` 和 `/ready` 检查启动状态。生成的 Makefile 复用 Baize 打包规则。运行 `make openapi` 后用 `go run -tags=with_openapi .` 启动，即可打开 `/docs/v1`。

```sh
# 一次性任务，仅接入默认 MySQL 实例
baize new --resource mysql db-task

# 分析任务，接入两个 ClickHouse 实例
baize new --resource clickhouse:events --resource clickhouse:archive analytics

# 使用默认 SQLite 内存库的一次性任务
baize new --resource sqlite local-task

# 一次性任务，使用默认和 orders 两个 HTTP 下游客户端
baize new --resource httpcall --resource httpcall:orders sync-task

# HTTP 服务，连接同名的 MySQL 和 Redis
baize new --resource mysql:accounts --resource redis:accounts --service http user-service

# 一个进程提供 HTTP 服务和定时任务，两个库在同一个 MySQL 资源步骤中登记
baize new --resource mysql:orders --resource mysql:archive --service http --service cron shop

# 为 HTTP 服务添加独立的本机诊断端口
baize new --service http --service pprof api-service

# HTTP 服务和两个 WebSocket 实例共用一个进程监控端口
baize new --service http --service realtime:app --service realtime:chat --service prometheus chat-service

# 独立 NATS 消费进程
baize new --resource nats:events --service nats-consumer:events event-worker
```

- `--resource 类型[:实例]` 可以重复，默认实例名为 `default`。支持 MySQL、PostgreSQL、ClickHouse、SQLite、HTTP 下游客户端、Redis、NATS、Elasticsearch 7/8/9 以及阿里云 OSS、STS 和 Elasticsearch 管理端。具体拼写见 `baize new --help`。每个实例生成一份 YAML，启动前填写实际配置。
- `--service` 显式给出进程内的完整服务清单，支持 `http`、`cron`、`pprof`、`prometheus`、`nats-consumer:<实例>`、`realtime:<实例>`。消费者需要显式选择同名 NATS 资源。纯后台进程可直接运行二进制，使用部署包的 `bin/control` 需要启用提供健康探针的 HTTP 或 Realtime 服务。
- `--service pprof` 可单独使用，也可与其他服务组合。每个项目只能指定一次，不接受实例名。脚手架在 `bootstrap/service.go` 中装配 `pprofboot.Service()`，并复制 `conf.example/pprof.yaml`。诊断端点由组件直接提供，无需生成 `internal/pprof/` 目录或注册业务路由。默认监听地址和采集开关见[运行时诊断](#运行时诊断)。
- `--service prometheus` 生成监控服务声明、`conf.example/prometheus.yaml` 和 `deploy.example/monitoring/` 下的目标清单模板。可单独使用，每个项目只能指定一次，不接受实例名。详见 [Prometheus 监控](#prometheus-监控)。
- 模板默认监听本机。HTTP 使用 `8880`，Realtime 按声明顺序从 `8881`、`8882` 依次分配，保留 `18880` 给 pprof、`18881` 给 Prometheus。增减诊断或监控服务不影响业务端口。已有项目显式填写的地址保持有效，省略 HTTP 的 `addr` 时监听 `:8880`，请同步检查网关和探针配置。
- 选择 `http` 或 `realtime:<实例>` 时，脚手架按 Qilin 的 `baize-openresty-stack` 布局在 `deploy.example/openresty/` 生成站点、上游节点、路由和健康检查模板。首次接入时将模板复制到部署侧，按集群配置实际域名和节点。接入与旧项目迁移见[OpenResty 反向代理与主动健康检查](build/service/openresty/README.md)。
- 选择 MySQL、PostgreSQL、ClickHouse 或 SQLite 时，脚手架生成 `internal/model/entity/` 和 `internal/repository/sessions.go`。每个实例的会话入口都带数据库类型前缀。MySQL 和 PostgreSQL 通过 `*gormx.Sessions` 区分主从，例如 `repository.MySQLOrdersSessions().MasterDB(ctx)`。ClickHouse 和 SQLite 通过 `*gormx.SingleDBSessions` 统一读写，例如 `repository.ClickHouseEventsSessions().DB(ctx)` 和 `repository.SQLiteDefaultSessions().DB(ctx)`。
- 选择 `--service http` 时生成 `internal/model/request/` 和 `internal/model/response/`。空叶子目录会写入 `.gitkeep`，便于 Git 保留目录结构。生成后在 `bootstrap/resource.go`、`bootstrap/service.go` 分别追加自定义的 `bootstrap.Resource`、`bootstrap.Service`。
- `--resource httpcall` 可独立于 `--service http` 使用。脚手架生成 `internal/infra/httpcall/client.go` 和每个实例的 `conf.example/httpcall.<实例名>.yaml`。使用 `httpcall.DefaultRequest(ctx)` 创建默认实例的请求，选择 `httpcall:orders` 后可调用 `httpcall.OrdersRequest(ctx).Get("/orders")`。通过 `httpcall.DefaultClient()` 或 `httpcall.OrdersClient()` 借用共享客户端。地址模式和重试设置见[HTTP 下游客户端](#http-下游客户端)。
- 选择 ClickHouse 时生成 `internal/infra/clickhouse/client.go`。使用 `clickhouse.DefaultDB(ctx)` 读写默认实例，使用 `clickhouse.EventsDB(ctx)` 读写 `clickhouse:events`。通过 `clickhouse.DefaultClient()` 或 `clickhouse.EventsClient()` 获取共享客户端，跨批写入时调用客户端的 `CreateInBatches(ctx, rows, size)`。
- 选择 SQLite 时生成 `internal/infra/sqlite/db.go`。默认实例使用 `sqlite.DefaultDB(ctx)`，`sqlite:cache` 使用 `sqlite.CacheDB(ctx)`。示例使用内存库，持久化时将 `dsn` 改为文件路径。生成的 Makefile 默认启用 CGO，需要 C 编译器，跨平台打包时需配置目标平台的 `CC`。
- 选择 Redis 时生成 `internal/infra/redis/client.go`，启动清单引用该包中的资源名常量。默认实例通过 `redis.DefaultClient()` 访问，命名实例如 `redis:cache` 通过 `redis.CacheClient()` 访问。
- 选择 NATS 时生成 `internal/infra/nats/client.go`。默认实例通过 `nats.DefaultClient()` 访问，命名实例如 `nats:events` 通过 `nats.EventsClient()` 访问。启动清单和消费服务引用该包中的资源名常量。
- 选择 Elasticsearch 时生成 `internal/infra/elasticsearch/client.go`，默认实例通过 `elasticsearch.V7DefaultClient()`、`elasticsearch.V8DefaultClient()` 或 `elasticsearch.V9DefaultClient()` 访问。启动清单按主版本合并登记。注册名固定为 `<版本>-<实例名>`，配置文件固定为 `elasticsearch.<版本>-<实例名>.yaml`，例如 `elasticsearch-v7:default` 使用 `elasticsearch.v7-default.yaml`。
- 选择 `aliyunossx` 时生成 `internal/infra/aliyunossx/client.go`。默认实例通过 `aliyunossx.DefaultClient()` 访问，命名实例如 `aliyunossx:assets` 通过 `aliyunossx.AssetsClient()` 访问。每个实例在 `aliyunossx.<实例名>.yaml` 中配置自己的 Bucket。
- 选择 `aliyunstsx` 时生成 `internal/infra/aliyunstsx/client.go` 和每个实例对应的 `aliyunstsx.<实例名>.yaml`。默认实例通过 `aliyunstsx.DefaultClient()` 访问，命名实例如 `aliyunstsx:backup` 通过 `aliyunstsx.BackupClient()` 访问。
- 选择 `aliyunesx` 时生成 `internal/infra/aliyunesx/client.go` 和每个实例对应的 `aliyunesx.<实例名>.yaml`。默认实例通过 `aliyunesx.DefaultClient()` 访问，命名实例如 `aliyunesx:search-control` 通过 `aliyunesx.SearchControlClient()` 访问。
- CLI 只创建新目录。生成工程的 `go.mod` 使用与当前 CLI 相同的 Baize 模块版本，并运行 `go mod tidy`。已有工程通过自己的 `go.mod` 升级。创建项目所用的 CLI 需通过带版本或提交后缀的 `go install` 安装，例如上面的 `@latest`。

修改脚手架后，在仓库根目录运行 `bash cmd/baize/smoke_test.sh`。脚本使用 Git、tar 和 zip 将当前源码打成临时 Go 模块，构建对应版本的 CLI，再生成混合服务工程、编译并检查 Linux amd64 部署包中的业务程序。

### 手动创建 HTTP 服务

下面用 Go 1.27.3 或更高版本启动一个返回 `hello` 的 HTTP 服务，无需数据库或云账号。示例固定使用 `v0.1.4`。接入本页的 HTTP 认证功能时，请选用包含 `httpauth` 的后续标签或提交。

**1. 创建项目并复制监听配置。** 在终端执行以下命令。模板来自安装的模块，默认监听 `127.0.0.1:8880`。

```sh
mkdir hello-baize
cd hello-baize
go mod init example.com/hello
go get github.com/bpcoder16/baize/bootstrap/httpboot@v0.1.4
mkdir conf
baize_dir=$(go list -m -f '{{.Dir}}' github.com/bpcoder16/baize)
cp "$baize_dir/conf.example/gin.yaml" "$baize_dir/conf.example/http.yaml" conf/
```

**2. 创建 `conf/app.yaml`。** 本例用 `httpboot.Gin` 启动业务路由。[完整配置模板](conf.example/app.yaml)

```yaml
env:
  appName: "hello"
  runMode: "release"
  timeLocation: "Asia/Shanghai"
log:
  format: "json"
  hookStd: false
```

**3. 创建 `main.go` 并启动服务。**

```go
package main

import (
	"net/http"
	"os"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/gin-gonic/gin"
)

func routes(r *gin.Engine) {
	r.GET("/hello", func(c *gin.Context) {
		c.String(http.StatusOK, "hello\n")
	})
}

func main() {
	os.Exit(bootstrap.RunCLI(bootstrap.Plan{
		Services: []bootstrap.Service{httpboot.Gin(routes)},
	}))
}
```

运行 `go run .`，在另一个终端执行 `curl http://127.0.0.1:8880/hello`，应收到 `hello`。按 Ctrl+C 结束服务。默认入口配置是 `./conf/app.yaml`，也可用 `go run . --conf /path/to/app.yaml` 指定。

### HTTP 服务的构建与部署模板

使用支持 `with_openapi` 的 Baize 和 Pixiu 版本。把样例 Makefile 复制到宿主根目录，设置 `BINARY_NAME` 和 `OPENAPI_MODULES`。宿主通过 Go 模块定位共享规则和脚本，使用已发布的模块或本地 `go.work` 均可。[样例 Makefile](build/service/Makefile) · [共享规则](build/service/service.mk)

```sh
baize_dir=$(go list -f '{{.Dir}}' github.com/bpcoder16/baize)
cp -n "$baize_dir/build/service/Makefile" ./Makefile
```

在 Linux 或 macOS 的业务仓库根目录执行 GNU Make。构建使用 Go、GNU Make 和系统自带的 Shell、awk 等 Unix 工具。模板交叉编译服务，将 Baize 自带的 `control` 和 Linux amd64 版 `supervise` 安装到包内的 `bin/`，并将宿主的 `conf.example/` 整个目录原样复制到生产包和测试包。部署时在 `conf/app.yaml` 设置 `env.runMode`。控制脚本从 `bin/.binary-name` 读取程序名，使用程序列出的本机 `/health` 地址判断启动是否成功。

| 命令 | 结果 |
| --- | --- |
| `make package`（默认） | 直接输出 Linux amd64 生产包到 `output/` |
| `make package-test` | 先生成文档，再使用 `with_openapi` 输出测试包到 `output-test/` |
| `make openapi` | 仅生成文档到宿主的 `openapi/` |

`deploy.example/` 只存放网关和监控接入模板。生产包与测试包均不复制该目录或旧版 `deploy/`。升级 Baize 不会自动迁移已有项目。若原先从业务包读取配置，请改由部署侧独立维护，并使用新的空输出目录打包，避免带入旧文件。

也可以单独运行各阶段。`make check-release` 检查生产编译依赖中是否含有 Swag。`make build-release` 先执行这项检查，再编译生产程序。
`make build-test` 先执行 `openapi`，再编译带文档的程序。两个编译目标分别将程序写入对应输出目录的 `bin/`，控制程序和示例配置在组包阶段安装。

单独编译默认面向 `linux/amd64`。`build-release` 和 `build-test` 都可以通过 `GOOS`、`GOARCH` 选择目标平台。为各平台指定独立的输出目录可以保留每次编译的程序。

```sh
make build-release GOOS=linux GOARCH=arm64 OUTDIR=output-linux-arm64
make build-test GOOS=darwin GOARCH=arm64 TEST_OUTDIR=output-test-darwin-arm64
```

完整部署包依赖 Linux amd64 版 `supervise`，`package` 和 `package-test` 只接受 `linux/amd64`。

在服务装配中匿名导入宿主的 `openapi` 包，向 `httpboot.Gin` 传入同名模块。每个模块在 `openapi/<模块名>.go` 声明元信息，接口注释带 `@x-module-<模块名> true`。模板调用官方 Swag v1.16.6，给生成的 `*_docs.go` 加上 `with_openapi`。带标签的服务在所有运行模式提供文档，生产包剔除 Swag、接口描述和页面资源。

默认生成 Go 描述，并扫描文件中的独立接口注释块。多模块项目可在样例 Makefile 的 `include` 前设置 `OPENAPI_MODULES := app web admin`。命令行的 `SWAG_FLAGS` 可以覆盖整组默认参数。额外导出 JSON 和 YAML 时，可运行 `make openapi SWAG_FLAGS='--outputTypes go,json,yaml --parseFuncBody'`。

部署包输出目录可用 `OUTDIR` 和 `TEST_OUTDIR` 覆盖。两个输出目录必须非空、互不重合，也不能指向项目根目录或其上级。打包只覆盖本次同名文件。程序改名或示例配置移除后，旧文件在已有输出目录中保留。正式交付时给相应目标指定新的空目录，仅分发成功构建的内容。

`openapi/.baize-openapi.list` 每行记录一个生成文件名。所有模块都生成成功、且输出名称与手写文件无冲突后，才更新文档。移除模块或格式时只清理旧清单里对应的文件。显式设置 `OPENAPI_MODULES=` 会清空已登记的文档。旧工作区升级时，将 `.baize-openapi.json` 的 `Files` 数组逐项写入新清单，每行一个文件名，核对后移除旧清单。

同一工作区一次生成一套文档。`make openapi` 和 `make package-test` 共用暂存目录 `openapi/.baize-openapi.tmp`，并发的第二次生成会报错。若进程被强制终止，确认生成进程已经退出后可删除残留的暂存目录再重试。

两个部署包都附带 `bin/deploy_local_node.sh`，供流水线逐台摘流、重启和恢复节点。该脚本要求程序的 `--health-targets` 能列出至少一个健康地址。对于[无健康探针的进程](build/service/README.md#无健康探针的进程)，请跳过该脚本，直接运行二进制文件。

确认健康地址后，在目标节点无参数执行该脚本。脚本摘流等待 30 秒，执行 `control restart`，成功后恢复接流并等待 10 秒。`control start` 和 `restart` 要求进程存活且同一轮所有 `/health` 返回 HTTP 200。[单节点滚动发布与调用示例](build/service/README.md)

生产包和测试包都附带 `bin/sync_files.sh`。预发流水线先解包，再从部署根目录运行 `./bin/sync_files.sh local`。预发服务重启成功后，运行 `./bin/sync_files.sh remote` 推送正式节点配置。[配置同步示例](build/service/README.md#预发机同步配置)

修改模板后，在 Baize 根目录执行 `bash build/service/openapi_test.sh`、`bash build/service/package_test.sh`、`bash build/service/control_test.sh`、`bash build/service/deploy_local_node_test.sh` 和 `bash build/service/sync_files_test.sh`，分别验证文档生成、打包、进程管理、滚动发布和配置同步行为。

## 把组件接入自己的应用

`bootstrap.Plan` 描述一个进程要使用哪些组件。上面的 HTTP 服务只用到了 `Services`。需要数据库或业务组件时，可以按启动顺序补上前两个阶段。

| 阶段 | 放什么 | 例子 |
| --- | --- | --- |
| `Resources` | 进程共享的客户端，按声明顺序打开 | `mysqlboot.Instances("orders")` 读取 `mysql.orders.yaml`，业务通过 Pixiu 的 `mysqlx.Named("orders")` 借用连接 |
| `Prepare` | 依赖客户端的准备工作 | 迁移表结构，装配上传服务，或向 Cron 登记 Outbox 补偿任务 |
| `Services` | 需要持续运行的服务 | `httpboot.Gin(routes)`、`cronboot.Service(registry)`、`natsboot.ConsumerService(name, js, core)` |

启动代码从 `bootstrap/` 导入所需的装配包，业务代码按需调用 `service/oss`、`service/outbox` 等包。查找某项功能的数据结构和持久化实现时，分别看 `model/` 和 `repository/` 下的同名目录。

资源配置和服务配置都放在入口配置文件的同一目录。同类资源有多个实例时，在一次 `Instances("orders", "audit")` 调用中声明，每个实例各有一份配置。命令行程序用 `bootstrap.RunCLI(plan)`，已有 `context.Context` 的程序可直接调用 `bootstrap.Run(ctx, path, plan)`。

每个进程只启动一份清单。`env.Init` 成功后，即使后续装配失败，退出清理也不会重置进程环境、`time.Local` 或所有命名注册表。需要重新装配时请启动新进程。锁执行器和 Realtime 服务的名称在进程内保留，停止服务或关闭后端后不要再通过这些名称发起业务调用。

一次性任务可以只声明 `Resources` 和 `Prepare`，执行完成后自动退出。常驻服务收到停机信号时，先停收并排空，再逆序关闭资源，最后关闭日志。服务排空和资源关闭各有独立时限，默认各 30 秒。[应用配置](appconfig/doc.go) · [启动清单](bootstrap/plan.go)

在 [app.yaml](conf.example/app.yaml) 的 `disabledServices` 中填写服务类型可停用该类型的全部服务。填写 `类型:实例名` 只停用完整名称匹配的实例，例如 `nats-consumer:orders`。

**停用内置 HTTP、Cron、pprof 或 Prometheus 服务时，分别填写 `http`、`cron`、`pprof` 或 `prometheus`。** 这四个服务没有实例名。附加 `:default` 能通过格式校验，但不会停用对应的内置服务，也不会因未匹配而报错。

### 配置与适配器

| 组件 | 配置与接入 |
| --- | --- |
| 数据库 | [MySQL](conf.example/mysql.default.yaml) · [PostgreSQL](conf.example/postgresql.default.yaml) · [ClickHouse](conf.example/clickhouse.default.yaml) · [SQLite](conf.example/sqlite.default.yaml)。SQLite 使用 CGO 驱动，构建时需要 C 编译器。 |
| HTTP 下游客户端 | `httpcallboot.Instances("orders", "inventory")` 按名装配普通或多节点客户端。每个实例独享连接池和节点健康状态。[HTTP 下游配置](conf.example/httpcall.default.yaml) |
| 迁表与种子数据 | MySQL 和 PostgreSQL 均可在 `Prepare` 阶段执行迁移。每次部署由一个进程开启迁移。使用种子数据时，指定范围内的行数与预期不符会触发该范围的删除与重新导入。[MySQL 迁移](conf.example/mysql-migrate.default.yaml) · [PostgreSQL 迁移](conf.example/postgresql-migrate.default.yaml) |
| Redis 与业务锁 | `redisboot.PrepareLock(name, redisName, cfg)` 借用已声明的 Redis 实例。用于锁的连接须配置 `maxRetries: -1`，业务通过 `lockx.Named(name)` 取得执行器。[Redis 配置](conf.example/redis.default.yaml) |
| NATS 与 JetStream | 一个命名连接可用于 Core 和 JetStream 发布。需要消费时，每个实例声明一个消费服务，在订阅配置中按名称绑定 Handler。[连接配置](conf.example/nats.default.yaml) · [订阅配置](conf.example/nats-register.default.yaml) |
| 滚动发布探针 | Gin 和各 Realtime 实例内置 `GET /health` 和 `GET /ready`。升级时请从 `gin.yaml` 和 `realtime.<实例>.yaml` 删除旧键 `drainProbes`，保留该键会导致配置校验失败。从部署根目录启动时，`bin/control drain` 写入 `status/<程序名>/drain`，`undrain` 清除标记。Gin 的 `/health` 返回 200。Realtime 的 `/health` 在 WebSocket 服务运行时返回 200，尚未运行或已停收时返回 503。可接流时，两端的 `/ready` 分别返回 200、204。摘流或标记检查失败时，两端的 `/ready` 均返回 503。`requireLogID` 启用时 Gin 探针须携带 `PIXIU-Log-Id`。 |
| WebSocket 客户端 IP | 在各 `realtime.<实例>.yaml` 的 `trustedProxies` 中填写服务实际看到的可信代理 IP 或 CIDR，与 `gin.yaml` 独立。`Build` 在发布实例前设置可信代理，同一 Server 的所有入口共用该配置。直接调用 `realtime.Register(name, server, nil)` 时沿用原配置，第三个参数传入 `&proxies` 可完整覆盖。省略 `trustedProxies`、只写 `trustedProxies:` 或填 `null` 时沿用工厂的 `Transport.TrustedProxies`，默认不信任任何代理。显式列表完整覆盖工厂配置，`[]` 和空字符串 `""` 都会关闭代理信任。独立监听和直接挂载均将客户端 IP 传给 `Authenticate(ctx, request, clientIP)`，旧回调须增加第三个参数。`ClientInfo` 新增内部字段，原来按位置赋值的结构体字面量须改用字段名。调用方和前置中间件不得改写 HTTP Server 填写的 `Request.RemoteAddr`，该地址用于判断代理是否可信。`Session.ClientIP()` 与 `Revalidate(ctx, info)` 中的 `info.ClientIP()` 返回同一握手地址，`Session.RemoteAddr()` 保留直连地址和端口。 |
| HTTP、Cron 与 WebSocket | HTTP 监听和 Gin 中间件分别配置。服务间接口可在 `gin.yaml` 中设置 `requireLogID: true`，强制调用方传入 `PIXIU-Log-Id`。Cron 支持固定间隔、Cron 表达式和随机间隔，Realtime 使用独立监听地址。[HTTP](conf.example/http.yaml) · [Gin](conf.example/gin.yaml) · [Cron](conf.example/cron.yaml) · [Realtime](conf.example/realtime.app.yaml) |
| Go 运行时诊断 | `pprofboot.Service()` 在独立回环端口提供进程级诊断，纯 Cron 和 NATS 进程也可使用。[pprof 配置](conf.example/pprof.yaml) |
| Prometheus 监控 | `prometheusboot.Service()` 独立提供 `GET /metrics`，支持 Go 运行时、进程、HTTP 和业务指标。[Prometheus 配置](conf.example/prometheus.yaml) |
| Elasticsearch | 按集群主版本导入 `bootstrap/elasticsearchboot/v7`、`v8` 或 `v9`，启动时校验版本。[连接配置](conf.example/elasticsearch.default.yaml) |
| 阿里云 | 按需声明对象存储、临时凭据或 Elasticsearch 管理端客户端。每个 OSS 实例绑定一个 Bucket。[OSS](conf.example/aliyunossx.default.yaml) · [STS](conf.example/aliyunstsx.oss.yaml) · [ES 管理端](conf.example/aliyunesx.search-control.yaml) |

ClickHouse 通过 `clickhouseboot.Instances("analytics")` 声明命名实例，在 `clickhouse.analytics.yaml` 的 `nodes` 中列出可处理相同读写请求的节点。每个实例共用一个连接池，`connOpenStrategy` 只影响新建连接时的节点选择，`compression` 可按协议配置压缩算法和等级。需要读写分离时，分别声明读、写实例，由业务选择。

通过 `client := clickhousex.Named("analytics")` 借用客户端，使用 `client.DB(ctx)` 读写。跨批写入使用 `confirmed, err := client.CreateInBatches(ctx, rows, size)`，每批单独提交。直接用 GORM 拆批可能只写入最后一批。出错时，`confirmed` 只统计已确认提交的行数，重试前需核实出错批次是否已写入。

### 运行时诊断

新建项目时显式选择 `--service pprof` 即可接入诊断服务，例如 `baize new --service pprof diagnostics`。已有项目可导入 `github.com/bpcoder16/baize/bootstrap/pprofboot`，在 `Plan.Services` 中声明一次 `pprofboot.Service()`，并将 [pprof.yaml](conf.example/pprof.yaml) 复制到入口配置同目录。

`addr` 默认 `127.0.0.1:18880`，只接受回环 IP 和非零端口。同机各进程须分配不同端口，监听失败会触发统一停机。诊断端口不提供健康探针，样本可能包含内部堆栈，请勿经业务网关转发。

`pprof.yaml` 默认开放 `cpu`、`heap`、`allocs`、`goroutine` 和 `trace`。采集前已取消的请求会跳过。CPU 采样和执行跟踪按请求启动，取消请求会提前结束计时。关闭端点不会改变 Go 的堆采样率。

| 诊断端点 | 默认采集时长 | 可请求时长 | 写入期限（从采集前开始计算） |
|---|---|---|---|
| CPU `profile` | 30 秒 | 1～30 秒 | 请求时长加 3 秒，最长 33 秒 |
| 执行跟踪 `trace` | 1 秒 | 1～5 秒 | 请求时长加 1 秒，最长 6 秒 |

CPU 停采后需要生成、压缩并写出样本，Trace 只需写完最后一批数据。预留时间不会延长采集。例如，`profile?seconds=10` 采样 10 秒，写入期限为 13 秒。服务保留 45 秒的整体写入超时。传输超时后请丢弃不完整的文件并重新采集。

排查协程堆积时优先用 `go tool pprof` 查看默认二进制快照。需要逐个查看协程堆栈时再用 `goroutine?debug=2`。该模式会暂停业务协程，缓冲区扩容时可能多次暂停并增加临时内存开销。Go 1.27 会截断超过 64 MiB 的输出。

开关修改后须重启。旧配置若显式写有 `trace: false`，升级后仍会关闭跟踪端点。删除该项或改为 `trace: true` 即可启用。

在服务所在主机运行以下命令。每次只执行一项采集，并发采集返回 429。

```bash
curl -fsS http://127.0.0.1:18880/debug/pprof/
go tool pprof 'http://127.0.0.1:18880/debug/pprof/profile?seconds=10'
go tool pprof http://127.0.0.1:18880/debug/pprof/heap
go tool pprof http://127.0.0.1:18880/debug/pprof/goroutine
curl -fsS -o trace.out 'http://127.0.0.1:18880/debug/pprof/trace?seconds=3'
go tool trace trace.out
```

只有 `mutex` 和 `block` 默认关闭。两者启用后持续采样，前者平均每 10 次锁竞争采一次，后者按 1 毫秒阻塞时间采样。排查时按需设为 `true` 并重启，排查后恢复配置并重启。

与 HTTP、Cron 一样，`pprof` 可以单独声明。若 `disabledServices` 过滤后仅剩 `pprof`，进程仍可常驻，但 `bin/control start` 会因缺少健康地址而失败。此时请[直接运行二进制文件](build/service/README.md#无健康探针的进程)。已声明的服务全部禁用时，启动返回 `apprun.ErrNoServices` 并跳过资源初始化。

在 `app.yaml` 设置 `disabledServices: [pprof]` 可跳过内置诊断服务的配置读取和构造。带实例名的规则只匹配完整服务名，`pprof:default` 不会停用名为 `pprof` 的内置服务。

### Prometheus 监控

新项目可用以下命令启用监控。

```sh
baize new --service http --service prometheus order-service
cd order-service
cp -R conf.example conf
go run .
```

已有项目导入 `github.com/bpcoder16/baize/bootstrap/prometheusboot`，在 `Plan.Services` 中加入一次 `prometheusboot.Service()`，将 [prometheus.yaml](conf.example/prometheus.yaml) 复制到入口配置同目录。启动后在另一终端执行 `curl -fsS http://127.0.0.1:18881/metrics`。指标端口不提供健康探针，也无需挂载到业务路由。

| 配置 | 默认值 | 作用 |
| --- | --- | --- |
| `addr` | `127.0.0.1:18881` | 独立监听地址，端口须非零。同机多进程需分配不同端口。 |
| `maxRequestsInFlight` | `2` | 同时处理的抓取请求上限，超过时返回 503。填 0 使用默认值，负值无效。 |
| `goRuntime` | `true` | 导出 Go 运行时指标。 |
| `process` | `true` | 导出当前进程指标，具体可用项取决于平台与权限。 |
| `httpMetrics` | `true` | 仅在启用 Gin HTTP 时注册请求指标，与访问日志开关相互独立。 |

同时启用 HTTP 和 Prometheus 时，声明顺序不限。关闭 `httpMetrics` 或禁用 HTTP 时，以下指标均不注册。

| 指标 | 应用侧标签 | 统计内容 |
| --- | --- | --- |
| `baize_http_server_completed_requests_total` | 无 | 进程观测到的已完成请求总数，初始为 0 |
| `baize_http_server_errors_total` | 无 | 进程返回 5xx 的请求总数，初始为 0 |
| `baize_http_server_recovered_panics_total` | 无 | 进程恢复的 panic 总数，初始为 0 |
| `baize_http_server_requests_total` | `method`、`route`、`status_class` | 各状态类别的请求数 |
| `baize_http_server_request_duration_seconds` | `method`、`route` | 请求耗时直方图，单位为秒 |
| `baize_http_server_recovered_panics_by_route_total` | `method`、`route` | 按路由定位已恢复的 panic |

每个被观察的请求结束时计一次，包括中断和恢复了 panic 的请求。探针、内置 OpenAPI 文档和成功 Hijack 的请求跳过统计。

服务级 QPS 和 5xx 占比使用进程级计数，避免遗漏新路由在首次抓取前的请求。切换查询前，确认统计范围内所有启用 HTTP 采集的实例都已导出 `baize_http_server_completed_requests_total`。

按环境和服务汇总最近 5 分钟的平均 QPS。

```promql
sum by (env, service) (rate(baize_http_server_completed_requests_total{job="baize"}[5m]))
```

计算最近 5 分钟的 5xx 占比。与 Qilin 面板一样，先按全部标签双向匹配两项速率，再分别按环境和项目求和。
滚动升级期间，只有两个计数器都能计算速率的实例参与统计。无配对样本或请求速率为零时留空。

```promql
sum by (env, service) (
  rate(baize_http_server_errors_total{job="baize"}[5m])
  and rate(baize_http_server_completed_requests_total{job="baize"}[5m])
)
/
(
  sum by (env, service) (
    rate(baize_http_server_completed_requests_total{job="baize"}[5m])
    and rate(baize_http_server_errors_total{job="baize"}[5m])
  ) > 0
)
```

首次抓取前的增量无法从采样还原。首次抓取到零值后，`increase(baize_http_server_recovered_panics_total[5m]) > 0` 可识别窗口内的首次增长。恢复 panic 后返回 500 时，5xx 和 panic 各计一次。若已提交 2xx 响应，仍计一次 panic，不计入 5xx。不能将两者相加作为错误请求总数。

路由明细按需创建。路由用模板（如 `/orders/:id`），未匹配请求归入 `unmatched`，非常用方法归入 `OTHER`。`status_class` 取值为 `1xx` 到 `5xx`、`aborted` 或 `unknown`。

业务可在 `Plan.Prepare` 或服务的 `Build` 中用 [prometheusboot.FromContext(ctx)](bootstrap/prometheusboot/doc.go) 取得本次启动的独立注册表。配置 `disabledServices: [prometheus]` 后跳过配置读取和注册表创建，业务应在返回 `ok == false` 时跳过注册。

业务指标使用自己的前缀。保留 `go_`、`process_`、`baize_` 及其派生名，避免直方图首次产生样本后才发生冲突。自定义采集器应并发安全，直接读取内存快照，远程统计由后台任务更新。取消请求无法中止正在执行的采集。性能回归可运行 `go test -run '^$' -bench '^BenchmarkHTTP' -benchmem ./bootstrap/prometheusboot`。

脚手架生成 `deploy.example/monitoring/config/prometheus/scrape.d/targets/baize/<项目名>.prod.yaml`，默认 `targets: []`。首次接入时将模板复制到部署侧，按环境维护 `<项目名>.<环境>.yaml`。扩缩容时直接更新对应集群的清单，无需重新构建业务程序。

Qilin 的 `baize-monitoring` 和 `baize-monitoring-nats` 共用 `baize` 抓取任务。脚手架会将[监控接入说明模板](build/service/monitoring/README.md)中的 `[[.Name]]` 替换为项目原名。按生成的 `deploy.example/monitoring/README.md` 准备清单，再按 Qilin 随包说明备份、发布和验收。

### HTTP 下游客户端

从 `github.com/bpcoder16/baize/bootstrap/httpcallboot` 导入装配包，将 `httpcallboot.Instances("orders")` 加入 `Plan.Resources`。把[配置示例](conf.example/httpcall.default.yaml)复制为入口配置同目录下的 `httpcall.orders.yaml`。业务从 Pixiu 的 `infra/httpcall` 借用客户端，每次调用创建新请求。白泽在服务排空后统一停止健康探测并释放空闲连接。

```go
resp, err := httpcall.Named("orders").Request(ctx).
    SetPathParam("id", id).Get("/orders/{id}")
if err != nil {
    return err
}
if !resp.IsSuccess() {
    return fmt.Errorf("orders: HTTP %d", resp.StatusCode())
}
```

- `baseURL` 非空时不能同时配置 `cluster`，否则启动报错。配置任一项后，请求只能使用相对路径。显式设置的 `Host` 必须与选中目标的主机名和端口一致（忽略大小写）。客户端直接返回重定向响应，不自动跟随跳转。两者均未设置时，请传入完整的 HTTP(S) URL，可自定义 `Host`，重定向沿用客户端默认策略。集群模式按请求轮询 `cluster.baseURLs` 中的节点。
- 多节点请求最多切换一次。符合条件的传输故障可触发节点摘除和恢复探测。收到 HTTP 502、503、504 时，Pixiu 仅在 `err == nil` 且允许重试时切换节点。若同时发生响应处理错误，直接返回本次响应和错误。这三种状态码均不触发节点摘除。非幂等写入建议使用独立实例，设置 `cluster.disableRetry: true`。不要额外设置 Resty 重试。
- `timeout` 默认限制每次尝试为 60 秒，整个调用的时限由请求 context 控制。白泽默认透传已有的 `PIXIU-Log-Id`，可用 `propagateLogID: false` 关闭。
- HTTPS 默认通过 TLS 协商 HTTP/2 或 HTTP/1.1，明文 HTTP 默认使用 HTTP/1.1。每个实例独享连接池，`pool.maxConnsPerHost` 限制每个目标的物理连接总数，包括拨号中、使用中和空闲连接。设为 `1` 时，HTTP/1.1 的后续请求需要等待连接可用，HTTP/2 可在同一连接上并发处理多个请求。
- Pixiu v1.0.6 仅在详细日志中记录 `downstream_details.response_proto`。升级到包含协议摘要功能的 Pixiu 版本后，普通日志也使用该字段。它记录最后一次尝试的实际响应协议（如 `HTTP/1.1`、`HTTP/2.0`），该次未收到响应时为空字符串。
- `logDetails` 默认关闭。开启后，调用日志会记录未脱敏的签名头和可读取的请求、响应正文，生产环境建议保持关闭。设置 `logRequests: false` 可关闭 Pixiu 的调用摘要和详情。Resty 的诊断日志仍可能写入 `stderr`，包含完整 URL 和查询参数。请勿在查询参数中传递密钥或令牌。
- 需要[出站 AppID 签名](service/appauth/README.md#go)时，在对应实例的 `appSign` 下填写 `appID` 和 `appSecret`。省略 `appSign`、只写 `appSign:` 或写成 `appSign: null` 均不签名。配置 `appSign: {}` 或凭证不完整会导致启动失败。启用签名必须配置 `baseURL` 或 `cluster`。业务使用相对路径，由客户端设置四个签名头，切换节点时重新签名。集群探测不带签名，可用 TCP 或无需验签的健康检查路径。

### SQLite

通过 `sqliteboot.Instances("default")` 声明实例，使用 `sqlitex.Named("default").DB(ctx)` 获取会话。脚手架提供的 `sqlite.DefaultDB(ctx)` 对应名为 `default` 的实例。连接池默认只有一条连接，事务回调内应继续使用传入的 `tx`，重新从连接池取连接可能一直等到超时。

- 示例中的 `:memory:` 是**私有内存库**，仅允许一条连接。需要多条连接共享数据时，可使用 `file:cache?mode=memory&cache=shared` 并调大 `pool.maxOpenConns`。最后一条连接关闭时数据会消失，取消事务或事务超时也可能导致连接被丢弃。
- 需要保留数据时，参考 [SQLite 配置示例](conf.example/sqlite.default.yaml) 切换到**文件库**。相对路径从进程工作目录解析，宿主需在资源初始化前创建父目录。建表或迁移可安排在 `Plan.Prepare` 阶段。
- 驱动**等待写锁**时可能晚于请求的截止时间返回，请结合请求时限设置 `busyTimeout`。设为 `0s` 会沿用 DSN 或驱动设置。要关闭等待，可同时设置 `busyTimeout: "0s"` 和 `dsn: "file:./data/app.db?_timeout=0"`。

### 事务发件箱

例如，创建订单后需要发布 `orders.created`。在写入订单的同一个数据库事务中调用 `outbox.EnqueueJetStreamTx`，事务回滚时消息也一起回滚。只在最外层事务提交成功后主动发送，或直接交给 Cron 补偿。[事务内登记与提交后发送示例](service/outbox/doc.go)

- 需要等待投递结果时使用 `outbox.SendJetStream`，由宿主在关闭数据库和 NATS 前等待调用结束。
- `outbox.SendAsyncJetStream` 每次调用都会启动独立的 goroutine 并立即返回。加锁、发布和回写共用一个 5 秒超时的 context。停机时不会等待发送完成，仍处于 `pending` 的任务由后续 Cron 补偿。
- 限制异步入口的调用并发无法限制后台同时发送的任务数。需要严格控制主动发送并发时，宿主可用固定数量的 worker 同步调用 `outbox.SendJetStream`，也可省略主动发送，仅使用 Cron 补偿。
- 发布已获确认但数据库回写失败时，补偿可能再次发布。消费端应按稳定的业务事件标识做幂等处理。

下面的清单使用名为 `orders` 的 MySQL 实例和名为 `events` 的 NATS 实例，每 10 秒补偿一次。接入前配置好目标 Stream，在入口配置同目录准备 `mysql.orders.yaml`、`mysql-migrate.orders.yaml`、`nats.events.yaml` 和 `cron.yaml`。首次建表时在一个进程启用迁移。即使 `cron.yaml` 中的 `jobs` 为空，Outbox 在准备阶段登记的任务仍会运行。[装配参数](bootstrap/outboxboot/prepare.go)

```go
plan := bootstrap.Plan{
	Resources: []bootstrap.Resource{
		mysqlboot.Instances("orders"),
		natsboot.Instances("events"),
	},
	Prepare: []bootstrap.Step{
		outboxboot.PrepareJetStream(outboxboot.JetStreamConfig{
			Backend:         constant.MySQL,
			DatabaseName:    "orders",
			ResourceNames:   []string{"events"},
			CronTaskEvery:   10 * time.Second,
			CronTaskTimeout: time.Minute,
		}),
	},
	Services: []bootstrap.Service{cronboot.Service(nil)},
}
```

**一张 Outbox 表可以向多个 JetStream Stream 投递，同一 Stream 的 Outbox 消息必须来自同一张表。** Baize 使用表内任务 ID 作为 `Nats-Msg-Id`，同一个 Stream 下的不同 Subject 共用去重窗口。两张表生成相同 ID 时，后一条业务消息可能被当作重复消息确认。[JetStream 发布约定](service/outbox/nats/doc.go)

`ResourceNames` 中的 NATS 实例名不要重复填写，首项为默认发布目标。启动时会按声明顺序逐项探测。使用同一张表的副本应配置相同的发布目标。下线目标前，先停止向它登记消息，等该目标的待发任务清空后再移除。

### OSS 上传

需要应用内的文件上传时，使用 `ossboot.Prepare` 装配数据库、OSS 和 STS 客户端。应用校验用户身份及记录归属，`CreateToken` 按场景签发上传凭据。客户端直传后调用 `Confirm`，服务先从主库检查整批记录，再按每批最多 8 个并发核对 OSS 对象，全部成功后才在事务内更新。需要写入后立即生成访问地址时，可使用 `DisplayURLMapOnMaster` 或 `OriginURLMapOnMaster`。[场景配置](conf.example/baize.oss.yaml) · [从授权到确认的完整流程](docs/oss-upload-integration.md)

## 开发与许可证

在仓库根目录运行 `go build ./...` 构建，分别运行 `go test ./...` 和 `go test -tags=with_openapi ./...` 验证两种构建。需要在真实服务上验证时，将 `BAIZE_OUTBOX_MYSQL_DSN`、`BAIZE_OUTBOX_POSTGRESQL_DSN` 或 `BAIZE_REDIS_TEST_ADDR` 指向对应的测试实例。

Baize 使用 Apache License 2.0。[许可证全文](LICENSE)
