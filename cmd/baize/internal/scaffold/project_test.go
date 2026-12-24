package scaffold

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestProject(t *testing.T) {
	for _, tc := range []struct {
		name                string
		resources, services []string
		files               map[string]string
		absent              []string
		sessions            []string
	}{
		{
			name: "default",
			files: map[string]string{
				"go.mod": "module shop\n",
				"main.go": `import (
	"os"

	"shop/bootstrap"

	baize "github.com/bpcoder16/baize/bootstrap"
)`,
				"bootstrap/service.go":  "return nil",
				"bootstrap/resource.go": "return nil",
				"conf.example/app.yaml": `appName: "shop"`,
			},
			absent: []string{
				"internal/cron", "internal/infra", "internal/nats", "internal/http",
				"internal/model", "internal/realtime", "internal/repository",
				"openapi", "errorcode", "conf.example/gin.yaml", "conf.example/http.yaml", "conf.example/pprof.yaml",
				"conf.example/prometheus.yaml", "deploy.example",
			},
		},
		{
			name:     "http only",
			services: []string{"http"},
			files: map[string]string{
				"bootstrap/service.go": `package bootstrap

import (
	"shop/internal/http/router"
	_ "shop/openapi"

	baize "github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/pixiu/infra/ginx"
)

func services() []baize.Service {
	return []baize.Service{
		httpboot.Gin(router.Register,
			ginx.OpenAPIModule{Name: "v1", Title: "V1"},
		),
	}
}`,
				"openapi/v1.go": "@title shop",
				"deploy.example/openresty/conf.d/10-shop.conf":             "server_name shop.example.invalid;",
				"deploy.example/openresty/conf.d/baize/shop/location.conf": "error_log /var/log/openresty/shop.error.log warn;",
				"Makefile":                         "OPENAPI_MODULES ?= v1",
				"conf.example/gin.yaml":            "",
				"conf.example/http.yaml":           `addr: "127.0.0.1:8880"`,
				"internal/model/request/.gitkeep":  "",
				"internal/model/response/.gitkeep": "",
				"internal/http/errorcode/error.go": "package errorcode",
				"internal/http/handler/base.go":    "func returnSuccessJsonWithMessage(ctx *gin.Context, data any, msg string)",
				"internal/http/handler/base_params_validator.go": `if err = ctx.ShouldBind(paramsPtr); err != nil {
		returnErrJson(ctx, errorcode.ErrParams, err.Error())
	}`,
			},
			absent: []string{
				"errorcode", "internal/model/entity", "internal/repository", "internal/infra/httpcall", "conf.example/httpcall.default.yaml",
				"conf.example/prometheus.yaml", "deploy.example/monitoring",
			},
		},
		{
			name:      "httpcall default without service",
			resources: []string{"httpcall"},
			files: map[string]string{
				"bootstrap/resource.go": `httpcallboot.Instances(httpcall.DefaultResourceName)`,
				"bootstrap/service.go":  "return nil",
				"internal/infra/httpcall/client.go": `func DefaultRequest(ctx context.Context) *resty.Request {
	return DefaultClient().Request(ctx)
}`,
				"conf.example/httpcall.default.yaml": `baseURL: "http://127.0.0.1:8080"`,
				"README.md":                          "internal/infra/httpcall/client.go",
			},
			absent: []string{"internal/http", "internal/model", "internal/repository", "conf.example/http.yaml", "conf.example/gin.yaml"},
		},
		{
			name:      "httpcall named instances with HTTP service",
			resources: []string{"httpcall:orders", "httpcall:payment"},
			services:  []string{"http"},
			files: map[string]string{
				"bootstrap/resource.go": `httpcallboot.Instances(
			httpcall.OrdersResourceName,
			httpcall.PaymentResourceName,
		),`,
				"bootstrap/service.go": "httpboot.Gin(",
				"internal/infra/httpcall/client.go": `func OrdersRequest(ctx context.Context) *resty.Request {
	return OrdersClient().Request(ctx)
}`,
				"conf.example/httpcall.orders.yaml":  "propagateLogID: true",
				"conf.example/httpcall.payment.yaml": "logRequests: true",
				"README.md":                          "stderr",
			},
			absent: []string{"conf.example/httpcall.default.yaml", "internal/repository"},
		},
		{
			name:     "cron only",
			services: []string{"cron"},
			files: map[string]string{
				"bootstrap/service.go": `package bootstrap

import (
	cronrouter "shop/internal/cron/router"

	baize "github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/cronboot"
)

func services() []baize.Service {
	return []baize.Service{
		cronboot.Service(cronrouter.Registry),
	}
}`,
				"internal/cron/router/registry.go": "package router",
				"internal/cron/handler/.gitkeep":   "",
				"README.md":                        "在 `internal/cron/handler/` 实现任务处理函数，在 `internal/cron/router/registry.go` 登记",
			},
			absent: []string{"internal/cron/registry.go"},
		},
		{
			name:     "pprof only",
			services: []string{"pprof"},
			files: map[string]string{
				"bootstrap/service.go": `package bootstrap

import (
	baize "github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/pprofboot"
)

func services() []baize.Service {
	return []baize.Service{
		pprofboot.Service(),
	}
}`,
				"conf.example/pprof.yaml": `addr: "127.0.0.1:18880"`,
				"README.md":               "conf/pprof.yaml",
			},
			absent: []string{"internal/pprof", "internal/http", "openapi", "deploy.example", "conf.example/gin.yaml", "conf.example/http.yaml"},
		},
		{
			name:     "prometheus only",
			services: []string{"prometheus"},
			files: map[string]string{
				"bootstrap/service.go": `package bootstrap

import (
	baize "github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/prometheusboot"
)

func services() []baize.Service {
	return []baize.Service{
		prometheusboot.Service(),
	}
}`,
				"conf.example/prometheus.yaml":        `addr: "127.0.0.1:18881"`,
				"README.md":                           "http://127.0.0.1:18881/metrics",
				"deploy.example/monitoring/README.md": "file_sd_configs",
				"deploy.example/monitoring/config/prometheus/scrape.d/targets/baize/shop.prod.yaml": "- targets: []",
			},
			absent: []string{"internal/prometheus", "internal/http", "openapi", "deploy.example/openresty", "conf.example/http.yaml", "conf.example/pprof.yaml"},
		},
		{
			name:      "mysql only",
			resources: []string{"mysql"},
			files: map[string]string{
				"bootstrap/resource.go":           `mysqlboot.Instances(mysql.DefaultResourceName)`,
				"bootstrap/service.go":            "return nil",
				"internal/infra/mysql/db.go":      `const DefaultResourceName = "default"`,
				"conf.example/mysql.default.yaml": "",
				"internal/model/entity/.gitkeep":  "",
			},
			sessions: []string{
				"func MySQLDefaultSessions() *gormx.Sessions",
				"var sessionsForMySQLDefault = gormx.NewSessions(mysql.DefaultMasterDB, mysql.DefaultSlaveDB)",
			},
			absent: []string{
				"internal/infra/redis", "internal/infra/mysql/.gitkeep",
				"internal/model/request", "internal/model/response", "internal/repository/.gitkeep",
				"internal/http", "openapi", "errorcode", "conf.example/gin.yaml", "conf.example/http.yaml",
			},
		},
		{
			name:      "postgresql only",
			resources: []string{"postgresql"},
			files: map[string]string{
				"bootstrap/resource.go":                `postgresqlboot.Instances(postgresql.DefaultResourceName)`,
				"internal/infra/postgresql/db.go":      `postgresqlx.Named(DefaultResourceName).SlaveDB(ctx)`,
				"conf.example/postgresql.default.yaml": "",
				"internal/model/entity/.gitkeep":       "",
			},
			sessions: []string{
				"func PostgreSQLDefaultSessions() *gormx.Sessions",
				"var sessionsForPostgreSQLDefault = gormx.NewSessions(postgresql.DefaultMasterDB, postgresql.DefaultSlaveDB)",
			},
			absent: []string{"internal/infra/mysql", "internal/infra/postgresql/.gitkeep"},
		},
		{
			name:      "sqlite only",
			resources: []string{"sqlite"},
			files: map[string]string{
				"bootstrap/resource.go": `sqliteboot.Instances(sqlite.DefaultResourceName)`,
				"internal/infra/sqlite/db.go": `func DefaultDB(ctx context.Context) *gorm.DB {
	return sqlitex.Named(DefaultResourceName).DB(ctx)
}`,
				"conf.example/sqlite.default.yaml": `dsn: ":memory:"`,
				"internal/model/entity/.gitkeep":   "",
				"Makefile":                         "SERVICE_CGO_ENABLED ?= 1",
			},
			sessions: []string{
				"var sessionsForSQLiteDefault = gormx.NewSingleDBSessions(sqlite.DefaultDB)",
				"func SQLiteDefaultSessions() *gormx.SingleDBSessions",
			},
			absent: []string{"internal/infra/sqlite/client.go"},
		},
		{
			name:      "sqlite multiple instances with mysql",
			resources: []string{"sqlite:cache", "mysql", "sqlite:archive"},
			files: map[string]string{
				"bootstrap/resource.go": `sqliteboot.Instances(
			sqlite.CacheResourceName,
			sqlite.ArchiveResourceName,
		),
		mysqlboot.Instances(mysql.DefaultResourceName),`,
				"internal/infra/sqlite/db.go": `func ArchiveDB(ctx context.Context) *gorm.DB {
	return sqlitex.Named(ArchiveResourceName).DB(ctx)
}`,
				"conf.example/sqlite.cache.yaml":   `dsn: ":memory:"`,
				"conf.example/sqlite.archive.yaml": `dsn: ":memory:"`,
			},
			sessions: []string{
				"func MySQLDefaultSessions() *gormx.Sessions",
				"var sessionsForSQLiteCache = gormx.NewSingleDBSessions(sqlite.CacheDB)",
				"var sessionsForSQLiteArchive = gormx.NewSingleDBSessions(sqlite.ArchiveDB)",
			},
			absent: []string{"internal/infra/sqlite/client.go", "conf.example/sqlite.default.yaml"},
		},
		{
			name:      "clickhouse only",
			resources: []string{"clickhouse"},
			files: map[string]string{
				"bootstrap/resource.go": `clickhouseboot.Instances(clickhouse.DefaultResourceName)`,
				"internal/infra/clickhouse/client.go": `func DefaultClient() *clickhousex.Client {
	return clickhousex.Named(DefaultResourceName)
}

// DefaultDB 返回绑定当前上下文的 default ClickHouse 会话。
func DefaultDB(ctx context.Context) *gorm.DB {
	return DefaultClient().DB(ctx)
}`,
				"conf.example/clickhouse.default.yaml": "nodes:",
				"internal/model/entity/.gitkeep":       "",
			},
			sessions: []string{
				"var sessionsForClickHouseDefault = gormx.NewSingleDBSessions(clickhouse.DefaultDB)",
				"func ClickHouseDefaultSessions() *gormx.SingleDBSessions",
			},
			absent: []string{"internal/infra/clickhouse/db.go"},
		},
		{
			name:      "clickhouse multiple instances with mysql",
			resources: []string{"clickhouse:events", "mysql", "clickhouse:archive"},
			files: map[string]string{
				"bootstrap/resource.go": `clickhouseboot.Instances(
			clickhouse.EventsResourceName,
			clickhouse.ArchiveResourceName,
		),
		mysqlboot.Instances(mysql.DefaultResourceName),`,
				"internal/infra/clickhouse/client.go": `func ArchiveDB(ctx context.Context) *gorm.DB {
	return ArchiveClient().DB(ctx)
}`,
				"conf.example/clickhouse.events.yaml":  "connOpenStrategy:",
				"conf.example/clickhouse.archive.yaml": "nodes:",
			},
			sessions: []string{
				"func MySQLDefaultSessions() *gormx.Sessions",
				"var sessionsForClickHouseEvents = gormx.NewSingleDBSessions(clickhouse.EventsDB)",
				"var sessionsForClickHouseArchive = gormx.NewSingleDBSessions(clickhouse.ArchiveDB)",
			},
			absent: []string{"conf.example/clickhouse.default.yaml", "internal/infra/clickhouse/db.go"},
		},
		{
			name:      "all database types with the same instance name",
			resources: []string{"mysql:events", "clickhouse:events", "sqlite:events", "postgresql:events"},
			sessions: []string{
				"func MySQLEventsSessions() *gormx.Sessions",
				"func ClickHouseEventsSessions() *gormx.SingleDBSessions",
				"func SQLiteEventsSessions() *gormx.SingleDBSessions",
				"func PostgreSQLEventsSessions() *gormx.Sessions",
			},
		},
		{
			name:      "redis only",
			resources: []string{"redis"},
			files: map[string]string{
				"bootstrap/resource.go": `redisboot.Instances(redis.DefaultResourceName)`,
				"internal/infra/redis/client.go": `func DefaultClient() *goredis.Client {
	return redisx.Named(DefaultResourceName).Client()
}`,
				"conf.example/redis.default.yaml": "",
			},
			absent: []string{"internal/infra/redis/.gitkeep", "internal/model", "internal/repository"},
		},
		{
			name:      "redis multiple instances",
			resources: []string{"redis:read-replica", "redis", "redis:read_replica"},
			files: map[string]string{
				"bootstrap/resource.go": `redisboot.Instances(
			redis.ReadReplicaResourceName,
			redis.DefaultResourceName,
			redis.ReadReplica2ResourceName,
		),`,
				"internal/infra/redis/client.go": `func ReadReplica2Client() *goredis.Client {
	return redisx.Named(ReadReplica2ResourceName).Client()
}`,
				"conf.example/redis.read-replica.yaml": "",
				"conf.example/redis.read_replica.yaml": "",
			},
		},
		{
			name:      "OSS default instance",
			resources: []string{"aliyunossx"},
			files: map[string]string{
				"bootstrap/resource.go": `aliyunossboot.Instances(aliyunossx.DefaultResourceName)`,
				"internal/infra/aliyunossx/client.go": `func DefaultClient() *ossx.Client {
	return ossx.Named(DefaultResourceName)
}`,
				"conf.example/aliyunossx.default.yaml": "",
			},
			absent: []string{"internal/model", "internal/repository"},
		},
		{
			name:      "OSS named instances",
			resources: []string{"aliyunossx:assets", "aliyunossx:archive"},
			files: map[string]string{
				"bootstrap/resource.go": `aliyunossboot.Instances(
			aliyunossx.AssetsResourceName,
			aliyunossx.ArchiveResourceName,
		),`,
				"internal/infra/aliyunossx/client.go": `func AssetsClient() *ossx.Client {
	return ossx.Named(AssetsResourceName)
}`,
				"conf.example/aliyunossx.assets.yaml":  "",
				"conf.example/aliyunossx.archive.yaml": "",
			},
			absent: []string{"conf.example/aliyunossx.default.yaml"},
		},
		{
			name:      "STS default instance",
			resources: []string{"aliyunstsx"},
			files: map[string]string{
				"bootstrap/resource.go": `aliyunstsboot.Instances(aliyunstsx.DefaultResourceName)`,
				"internal/infra/aliyunstsx/client.go": `func DefaultClient() *stsx.Client {
	return stsx.Named(DefaultResourceName)
}`,
				"conf.example/aliyunstsx.default.yaml": `region: "cn-hangzhou"`,
			},
			absent: []string{"conf.example/aliyunstsx.oss.yaml", "internal/model", "internal/repository"},
		},
		{
			name:      "STS multiple instances",
			resources: []string{"aliyunstsx", "aliyunstsx:backup"},
			files: map[string]string{
				"bootstrap/resource.go": `aliyunstsboot.Instances(
			aliyunstsx.DefaultResourceName,
			aliyunstsx.BackupResourceName,
		),`,
				"internal/infra/aliyunstsx/client.go": `func BackupClient() *stsx.Client {
	return stsx.Named(BackupResourceName)
}`,
				"conf.example/aliyunstsx.default.yaml": "",
				"conf.example/aliyunstsx.backup.yaml":  "",
			},
		},
		{
			name:      "Aliyun ES default instance",
			resources: []string{"aliyunesx"},
			files: map[string]string{
				"bootstrap/resource.go": `aliyunesboot.Instances(aliyunesx.DefaultResourceName)`,
				"internal/infra/aliyunesx/client.go": `func DefaultClient() *esx.Client {
	return esx.Named(DefaultResourceName)
}`,
				"conf.example/aliyunesx.default.yaml": `instanceID: "es-example"`,
			},
			absent: []string{"conf.example/aliyunesx.search-control.yaml", "internal/model", "internal/repository"},
		},
		{
			name:      "Aliyun ES named instances",
			resources: []string{"aliyunesx:search-control", "aliyunesx:archive"},
			files: map[string]string{
				"bootstrap/resource.go": `aliyunesboot.Instances(
			aliyunesx.SearchControlResourceName,
			aliyunesx.ArchiveResourceName,
		),`,
				"internal/infra/aliyunesx/client.go": `func SearchControlClient() *esx.Client {
	return esx.Named(SearchControlResourceName)
}`,
				"conf.example/aliyunesx.search-control.yaml": "",
				"conf.example/aliyunesx.archive.yaml":        "",
			},
			absent: []string{"conf.example/aliyunesx.default.yaml"},
		},
		{
			name: "user", resources: []string{"mysql:accounts", "redis:accounts", "mysql:archive"},
			services: []string{"http", "pprof", "prometheus", "cron"},
			files: map[string]string{
				"bootstrap/resource.go": `mysqlboot.Instances(
			mysql.AccountsResourceName,
			mysql.ArchiveResourceName,
		),`,
				"conf.example/mysql.archive.yaml": "", "conf.example/redis.accounts.yaml": "",
				"internal/infra/mysql/db.go":     "func AccountsMasterDB",
				"internal/infra/redis/client.go": "func AccountsClient() *goredis.Client",
				"bootstrap/service.go": `import (
	cronrouter "shop/internal/cron/router"
	"shop/internal/http/router"
	_ "shop/openapi"

	baize "github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/cronboot"
	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/baize/bootstrap/pprofboot"
	"github.com/bpcoder16/baize/bootstrap/prometheusboot"
	"github.com/bpcoder16/pixiu/infra/ginx"
)

func services() []baize.Service {
	return []baize.Service{
		httpboot.Gin(router.Register,
			ginx.OpenAPIModule{Name: "v1", Title: "V1"},
		),
		pprofboot.Service(),
		prometheusboot.Service(),
		cronboot.Service(cronrouter.Registry),
	}
}`,
				"internal/http/handler/base.go": `import (
	"net/http"
	"strings"

	"shop/internal/http/errorcode"

	"github.com/gin-gonic/gin"
)`,
				"internal/http/router/http.go": "",
				"conf.example/cron.yaml":       "jobs: []",
			},
			sessions: []string{
				"func MySQLAccountsSessions() *gormx.Sessions",
				"gormx.NewSessions(mysql.AccountsMasterDB, mysql.AccountsSlaveDB)",
				"func MySQLArchiveSessions() *gormx.Sessions",
				"gormx.NewSessions(mysql.ArchiveMasterDB, mysql.ArchiveSlaveDB)",
			},
		},
		{
			name: "mysql identifiers",
			resources: []string{
				"mysql:_default",
				"mysql",
				"mysql:read-replica",
				"mysql:read_replica",
				"mysql:42",
				"mysql:_",
			},
			files: map[string]string{
				"bootstrap/resource.go": `mysqlboot.Instances(
			mysql.Default2ResourceName,
			mysql.DefaultResourceName,
			mysql.ReadReplicaResourceName,
			mysql.ReadReplica2ResourceName,
			mysql.Instance42ResourceName,
			mysql.InstanceResourceName,
		),`,
				"internal/infra/mysql/db.go": `mysqlx.Named(ReadReplica2ResourceName).SlaveDB(ctx)`,
			},
			sessions: []string{
				"func MySQLDefault2Sessions() *gormx.Sessions",
				"func MySQLReadReplica2Sessions() *gormx.Sessions",
				"gormx.NewSessions(mysql.ReadReplica2MasterDB, mysql.ReadReplica2SlaveDB)",
			},
		},
		{
			name:      "mixed GORM resources",
			resources: []string{"postgresql", "mysql", "postgresql:archive", "mysql:archive"},
			files: map[string]string{
				"bootstrap/resource.go": `postgresqlboot.Instances(
			postgresql.DefaultResourceName,
			postgresql.ArchiveResourceName,
		),`,
				"internal/infra/postgresql/db.go":      `postgresqlx.Named(ArchiveResourceName).MasterDB(ctx)`,
				"conf.example/postgresql.archive.yaml": "",
				"conf.example/mysql.archive.yaml":      "",
			},
			sessions: []string{
				"func MySQLDefaultSessions() *gormx.Sessions",
				"func PostgreSQLDefaultSessions() *gormx.Sessions",
				"func MySQLArchiveSessions() *gormx.Sessions",
				"func PostgreSQLArchiveSessions() *gormx.Sessions",
				"var sessionsForMySQLArchive = gormx.NewSessions(mysql.ArchiveMasterDB, mysql.ArchiveSlaveDB)",
				"var sessionsForPostgreSQLArchive = gormx.NewSessions(postgresql.ArchiveMasterDB, postgresql.ArchiveSlaveDB)",
			},
		},
		{
			name:      "nats publisher only",
			resources: []string{"nats"},
			files: map[string]string{
				"bootstrap/resource.go": `natsboot.Instances(nats.DefaultResourceName)`,
				"internal/infra/nats/client.go": `func DefaultClient() *natsx.Client {
	return natsx.Named(DefaultResourceName)
}`,
				"internal/nats/publisher/.gitkeep": "",
				"conf.example/nats.default.yaml":   "",
			},
			absent: []string{
				"internal/nats/router", "internal/nats/consumer", "conf.example/nats-register.default.yaml",
				"internal/infra/nats/.gitkeep", "internal/model", "internal/repository",
			},
		},
		{
			name:      "worker with pprof",
			resources: []string{"nats"},
			services:  []string{"pprof", "nats-consumer:default"},
			files: map[string]string{
				"bootstrap/service.go": `pprofboot.Service(),
		natsboot.ConsumerService(nats.DefaultResourceName, natsrouter.JetStream, natsrouter.Core),`,
				"conf.example/pprof.yaml":                 `addr: "127.0.0.1:18880"`,
				"conf.example/nats-register.default.yaml": "",
				"internal/nats/router/registry.go":        "package router",
				"internal/nats/consumer/.gitkeep":         "",
				"internal/nats/publisher/.gitkeep":        "",
				"internal/infra/nats/client.go":           `const DefaultResourceName = "default"`,
				"README.md":                               "internal/nats/router/registry.go",
			},
			absent: []string{"internal/pprof", "internal/http", "internal/consumer", "openapi", "conf.example/gin.yaml"},
		},
		{
			name:      "nats multiple instances",
			resources: []string{"nats:order-events", "nats:order_events"},
			services:  []string{"nats-consumer:order_events"},
			files: map[string]string{
				"bootstrap/resource.go": `natsboot.Instances(
			nats.OrderEventsResourceName,
			nats.OrderEvents2ResourceName,
		),`,
				"bootstrap/service.go": `ConsumerService(nats.OrderEvents2ResourceName, natsrouter.JetStream, natsrouter.Core)`,
				"internal/infra/nats/client.go": `func OrderEvents2Client() *natsx.Client {
	return natsx.Named(OrderEvents2ResourceName)
}`,
				"conf.example/nats.order-events.yaml":          "",
				"conf.example/nats.order_events.yaml":          "",
				"conf.example/nats-register.order_events.yaml": "",
			},
		},
		{
			name: "realtime", services: []string{"realtime:app", "realtime:admin"},
			files: map[string]string{
				"conf.example/realtime.admin.yaml": "127.0.0.1:8882", "conf.example/realtime.app.yaml": "127.0.0.1:8881",
				"bootstrap/service.go": `realtimeboot.Service(realtimeinfra.AppName, realtime.NewAppServer),
		realtimeboot.Service(realtimeinfra.AdminName, realtime.NewAdminServer),`,
				"internal/infra/realtime/server.go": `func AppServer() (*realtime.Server, bool) {
	return realtime.Lookup(AppName)
}`,
				"internal/realtime/server.go":              "RegisterHandlers: router.AppRegisterHandlers",
				"internal/realtime/router/app.go":          "func AppRegisterHandlers(r *realtime.Router) error",
				"internal/realtime/router/admin.go":        "func AdminRegisterHandlers(r *realtime.Router) error",
				"internal/realtime/handler/.gitkeep":       "",
				"internal/model/realtimeproto/generate.go": "//go:generate sh generate.sh",
				"internal/model/realtimeproto/generate.sh": `protoc --go_out=. --go_opt=paths=source_relative "$@"`,
				"README.md": "go generate ./internal/model/realtimeproto",
			},
		},
		{
			name:     "HTTP and realtime names",
			services: []string{"http", "realtime:api-read", "realtime:api_read", "realtime:tenant_test"},
			files: map[string]string{
				"bootstrap/service.go": `realtimeboot.Service(realtimeinfra.ApiReadName, realtime.NewApiReadServer),
		realtimeboot.Service(realtimeinfra.ApiRead2Name, realtime.NewApiRead2Server),`,
				"conf.example/realtime.api_read.yaml":    "/ws/api_read",
				"conf.example/realtime.tenant_test.yaml": "127.0.0.1:8883",
				"internal/realtime/server.go":            "Authenticate: func(ctx context.Context, request *http.Request, clientIP string)",
				"internal/realtime/router/apiread.go":    "func ApiReadRegisterHandlers",
				"internal/realtime/router/apiread2.go":   "func ApiRead2RegisterHandlers",
				"internal/realtime/router/tenanttest.go": "func TenantTestRegisterHandlers",
			},
		},
		{
			name:      "portable realtime filenames and independent Go identifiers",
			resources: []string{"nats:api-app", "nats:APIApp"},
			services:  []string{"realtime:con", "realtime:COM1", "realtime:api-app", "realtime:APIApp", "realtime:_default", "realtime:default"},
			files: map[string]string{
				"internal/realtime/router/con_handlers.go":  "func ConRegisterHandlers",
				"internal/realtime/router/com1_handlers.go": "func COM1RegisterHandlers",
				"internal/realtime/router/apiapp.go":        "func ApiAppRegisterHandlers",
				"internal/realtime/router/apiapp2.go":       "func APIApp2RegisterHandlers",
				"internal/realtime/router/default2.go":      "func Default2RegisterHandlers",
				"internal/realtime/router/default.go":       "func DefaultRegisterHandlers",
				"internal/infra/nats/client.go":             "func APIAppClient()",
			},
			absent: []string{"internal/realtime/router/con.go", "internal/realtime/router/com1.go"},
		},
		{
			name:      "one Elasticsearch version with multiple instances",
			resources: []string{"elasticsearch-v7", "elasticsearch-v7:archive"},
			files: map[string]string{
				"bootstrap/resource.go": `elasticsearchboot.Instances(v7.Named(
			elasticsearch.V7DefaultResourceName,
			elasticsearch.V7ArchiveResourceName,
		)),`,
			},
		},
		{
			name: "mixed Elasticsearch versions",
			resources: []string{
				"elasticsearch-v7", "elasticsearch-v8", "elasticsearch-v7:default1",
				"elasticsearch-v9:search", "elasticsearch-v7:v7-default",
			},
			files: map[string]string{
				"bootstrap/resource.go": `elasticsearchboot.Instances(
			v7.Named(
				elasticsearch.V7DefaultResourceName,
				elasticsearch.V7Default1ResourceName,
				elasticsearch.V7V7DefaultResourceName,
			),
			v8.Named(elasticsearch.V8DefaultResourceName),
			v9.Named(elasticsearch.V9SearchResourceName),
		),`,
				"internal/infra/elasticsearch/client.go":        `const V7DefaultResourceName = "v7-default"`,
				"conf.example/elasticsearch.v7-v7-default.yaml": "",
				"conf.example/elasticsearch.v8-default.yaml":    "",
				"conf.example/elasticsearch.v7-default.yaml":    "",
				"conf.example/elasticsearch.v7-default1.yaml":   "",
				"conf.example/elasticsearch.v9-search.yaml":     "",
			},
			absent: []string{"conf.example/elasticsearch.default.yaml", "internal/infra/elasticsearch/.gitkeep"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt := Options{Name: "shop", Resources: tc.resources, Services: tc.services}
			p, err := newProject(opt)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err = p.render(dir, "../../../..", "v0.2.15"); err != nil {
				t.Fatal(err)
			}
			for path, want := range tc.files {
				b, err := os.ReadFile(filepath.Join(dir, path))
				if err != nil || !strings.Contains(string(b), want) {
					t.Errorf("%s missing %q: %v", path, want, err)
				}
			}
			if len(tc.sessions) != 0 {
				const file = "internal/repository/sessions.go"
				b, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil {
					t.Fatal(err)
				}
				for _, want := range tc.sessions {
					if !strings.Contains(string(b), want) {
						t.Errorf("%s missing %q", file, want)
					}
				}
			}
			for _, path := range append(tc.absent, "deploy") {
				if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
					t.Errorf("unexpected %s (%v)", path, err)
				}
			}
			placeholder, err := os.ReadFile(filepath.Join(dir, "internal/service/.gitkeep"))
			if err != nil || len(placeholder) != 0 {
				t.Fatalf("expected an empty internal/service/.gitkeep, got %q (%v)", placeholder, err)
			}
		})
	}
}

func TestRealtimePortBoundaries(t *testing.T) {
	for index, want := range map[int]int{0: 8881, 1: 8882, 9998: 18879, 9999: 18882, 10000: 18883} {
		if got := realtimePort(index); got != want {
			t.Errorf("realtimePort(%d) = %d, want %d", index, got, want)
		}
	}
}

func TestMonitoringTargets(t *testing.T) {
	const targets = "deploy.example/monitoring/config/prometheus/scrape.d/targets/baize"
	shared := t.TempDir()
	// 文件发现目录由多个项目共用，保留原名以区分连字符和下划线。
	for _, name := range []string{"Order_Service-api", "Order-Service-api"} {
		p, err := newProject(Options{Name: name, Services: []string{"prometheus", "http"}})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := p.render(dir, "../../../..", "v1.0.0"); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(dir, targets)
		entries, err := os.ReadDir(src)
		if err != nil {
			t.Fatal(err)
		}
		file := name + ".prod.yaml"
		if len(entries) != 1 || entries[0].Name() != file {
			t.Fatalf("%s 应只生成 %s，得到 %v", name, file, entries)
		}
		if err := os.CopyFS(shared, os.DirFS(src)); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(shared, file))
		if err != nil {
			t.Fatal(err)
		}
		var groups []struct {
			Targets []string
			Labels  map[string]string
		}
		dec := yaml.NewDecoder(bytes.NewReader(data))
		dec.KnownFields(true)
		if err := dec.Decode(&groups); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		want := map[string]string{"env": "prod", "service": name, "role": "default"}
		if len(groups) != 1 || groups[0].Targets == nil || len(groups[0].Targets) != 0 || !maps.Equal(groups[0].Labels, want) {
			t.Errorf("%s 应仅包含一组空目标和标签 %v，得到\n%s", file, want, data)
		}
		if err := dec.Decode(&groups); err != io.EOF {
			t.Errorf("%s 只允许一个 YAML 文档，读取下一份得到 %v", file, err)
		}
		// 去掉示例 YAML 的注释前缀，验证整组复制后仍能解析，节点名随项目渲染。
		var examples strings.Builder
		for line := range strings.Lines(string(data)) {
			if strings.HasPrefix(line, "# - ") || strings.HasPrefix(line, "#   ") {
				examples.WriteString(strings.TrimPrefix(line, "# "))
			}
		}
		dec = yaml.NewDecoder(strings.NewReader(examples.String()))
		dec.KnownFields(true)
		if err := dec.Decode(&groups); err != nil || len(groups) != 3 {
			t.Fatalf("%s 应包含一组多节点和两组独立命名的示例，得到 %v，错误 %v", file, groups, err)
		}
		addrs := []string{"10.0.0.11:18881", "10.0.0.12:18881"}
		want["role"] = "api"
		if !slices.Equal(groups[0].Targets, addrs) || !maps.Equal(groups[0].Labels, want) {
			t.Errorf("%s 多节点示例应共用一组标签，得到 %v", file, groups[0])
		}
		for i, group := range groups[1:] {
			want["node"] = fmt.Sprintf("%s-%02d", name, i+1)
			if !slices.Equal(group.Targets, []string{addrs[i]}) || !maps.Equal(group.Labels, want) {
				t.Errorf("%s 的 %s 应独立使用标签 %v，得到 %v", file, addrs[i], want, group)
			}
		}
		doc, err := os.ReadFile(filepath.Join(dir, "README.md"))
		if err != nil || !strings.Contains(string(doc), targets+"/"+file) || !strings.Contains(string(doc), "httpMetrics") {
			t.Errorf("missing monitoring instructions for %s: %v", name, err)
		}
		guide, err := os.ReadFile(filepath.Join(dir, "deploy.example/monitoring/README.md"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(guide, []byte("order-service")) || bytes.Contains(guide, []byte("[[.Name]]")) {
			t.Errorf("%s 的监控接入说明残留示例项目名或模板变量", name)
		}
		for _, want := range []string{
			targets + "/" + file,
			"`baize-monitoring`",
			"`baize-monitoring-nats`",
			"`node`",
			"`instance`",
			name + "-01",
			"example/baize/README.md",
			fmt.Sprintf(`up{job="baize",service="%s",env="prod"}`, name),
		} {
			if !strings.Contains(string(guide), want) {
				t.Errorf("%s 的监控接入说明缺少 %q", name, want)
			}
		}
	}
}

func TestDiagnosticServicesREADME(t *testing.T) {
	const noServices = "apprun.ErrNoServices"
	const noHealth = "会因缺少健康探针而失败"
	for _, tc := range []struct {
		services []string
		want     string
	}{
		{[]string{"pprof"}, noServices},
		{[]string{"prometheus"}, noServices},
		{[]string{"prometheus", "pprof"}, ""},
		{[]string{"prometheus", "http"}, noHealth},
		{[]string{"realtime:app", "prometheus", "pprof"}, noHealth},
		{[]string{"http", "pprof"}, noHealth},
		{[]string{"pprof", "realtime:app"}, noHealth},
		{[]string{"http", "cron", "pprof"}, noHealth},
		{[]string{"pprof", "cron"}, ""},
		{[]string{"pprof", "nats-consumer:events"}, ""},
		{[]string{"http"}, ""},
		{[]string{"cron"}, ""},
	} {
		t.Run(strings.Join(tc.services, "+"), func(t *testing.T) {
			p, err := newProject(Options{Name: "shop", Resources: []string{"nats:events"}, Services: tc.services})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := p.render(dir, "../../../..", "v1.0.0"); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(dir, "README.md"))
			if err != nil {
				t.Fatal(err)
			}
			doc := string(data)
			if strings.Contains(doc, "conf/pprof.yaml") != slices.Contains(tc.services, "pprof") {
				t.Error("README.md 中的 pprof 配置说明与服务清单不符")
			}
			for _, path := range []string{"conf/prometheus.yaml", "deploy.example/monitoring/README.md"} {
				if strings.Contains(doc, path) != slices.Contains(tc.services, "prometheus") {
					t.Errorf("README.md 中的 %s 与服务清单不符", path)
				}
			}
			for _, notice := range []string{noServices, noHealth} {
				if strings.Contains(doc, notice) != (tc.want == notice) {
					t.Errorf("README.md 中的部署提示 %q 与服务清单不符", notice)
				}
			}
			if tc.want == noHealth && !strings.Contains(doc, "直接运行 `./bin/shop`") {
				t.Error("README.md 缺少直接启动当前项目的命令")
			}
		})
	}
}

func TestOpenRestyHealthcheck(t *testing.T) {
	for _, tc := range []struct {
		name     string
		services []string
		checks   []string
	}{
		{"empty", nil, nil},
		{"background", []string{"cron", "nats-consumer:events"}, nil},
		{"http", []string{"http"}, []string{`check("order_service_http", "order-service", 200)`}},
		{"realtime", []string{"realtime:app"}, []string{`check("order_service_ws_app", "order-service", 204)`}},
		{"mixed", []string{"realtime:foo-bar", "http", "pprof", "prometheus", "cron", "realtime:foo_bar"}, []string{
			`check("order_service_http", "order-service", 200)`,
			`check("order_service_ws_foo-bar", "order-service", 204)`,
			`check("order_service_ws_foo_bar", "order-service", 204)`,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := newProject(Options{Name: "order-service", Resources: []string{"nats:events"}, Services: tc.services})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := p.render(dir, "../../../..", "v1.0.0"); err != nil {
				t.Fatal(err)
			}
			read := func(name string) string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				return string(b)
			}
			if strings.Contains(read("README.md"), "deploy.example/openresty/README.md") != (len(tc.checks) > 0) {
				t.Error("unexpected OpenResty documentation link")
			}
			if len(tc.checks) == 0 {
				if _, err := os.Stat(filepath.Join(dir, "deploy.example/openresty")); !os.IsNotExist(err) {
					t.Errorf("unexpected deploy.example/openresty (%v)", err)
				}
				return
			}
			// 只生成本站点及其依赖的模板，不包含网关公共入口或项目清单。
			root := filepath.Join(dir, "deploy.example/openresty")
			var files []string
			err = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
				if err != nil || entry.IsDir() {
					return err
				}
				rel, err := filepath.Rel(root, path)
				if err != nil {
					return err
				}
				files = append(files, filepath.ToSlash(rel))
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			wantFiles := []string{
				"README.md",
				"conf.d/10-order-service.conf",
				"conf.d/baize/order-service/location.conf",
				"conf.d/baize/order-service/upstream.conf",
				"lua/lib/order-service/healthcheck.lua",
			}
			if !slices.Equal(files, wantFiles) {
				t.Fatalf("unexpected OpenResty files: %v", files)
			}
			site := read("deploy.example/openresty/conf.d/10-order-service.conf")
			outer, server, found := strings.Cut(site, "server {")
			if !found || !strings.Contains(outer, "include /etc/qilin/openresty/conf.d/baize/order-service/upstream.conf;") ||
				!strings.Contains(server, "server_name order-service.example.invalid;") ||
				!strings.Contains(server, "include /etc/qilin/openresty/conf.d/snippets/https.inc;") ||
				!strings.Contains(server, "include /etc/qilin/openresty/conf.d/baize/order-service/location.conf;") ||
				!strings.Contains(server, "location / {\n        return 404;\n    }") {
				t.Errorf("unexpected OpenResty site:\n%s", site)
			}
			lua := read("deploy.example/openresty/lua/lib/order-service/healthcheck.lua")
			if !strings.Contains(lua, `local check = require "qilin.baize_ready"`) ||
				strings.Contains(lua, "spawn_checker") || strings.Contains(lua, "resty.upstream.healthcheck") ||
				strings.Count(lua, "\ncheck(") != len(tc.checks) || !strings.Contains(lua, strings.Join(tc.checks, "\n")) {
				t.Errorf("unexpected checks:\n%s", lua)
			}
			doc := read("deploy.example/openresty/README.md")
			if !strings.Contains(doc, "baize-openresty-stack") || !strings.Contains(doc, "lua/lib/baize_projects.lua") ||
				!strings.Contains(read("README.md"), "baize-openresty-stack") {
				t.Error("missing Qilin gateway or probe registration instructions")
			}
			upstreams := read("deploy.example/openresty/conf.d/baize/order-service/upstream.conf")
			locations := read("deploy.example/openresty/conf.d/baize/order-service/location.conf")
			for _, location := range strings.Split(locations, "\nlocation ")[1:] {
				route, _, _ := strings.Cut(location, " {")
				snippet := "proxy-http.inc"
				if strings.HasPrefix(route, "= /ws/") {
					snippet = "proxy-websocket.inc"
				}
				if strings.Count(location, "include ") != 1 || !strings.Contains(location, "include /etc/qilin/openresty/conf.d/snippets/"+snippet+";") {
					t.Errorf("expected only %s in location %s", snippet, route)
				}
				if strings.Count(location, "error_log ") != 1 || !strings.Contains(location, "\n    error_log /var/log/openresty/order-service.error.log warn;") {
					t.Errorf("expected one project error log in location %s", route)
				}
			}
			var active, optional int
			for _, line := range strings.Split(locations, "\n") {
				line = strings.TrimSpace(line)
				switch {
				case line == "access_log /var/log/openresty/order-service.access.log baize_access_json;":
					active++
				case line == "# access_log /var/log/openresty/order-service.access.log baize_access;":
					optional++
				case strings.HasPrefix(line, "access_log "):
					t.Errorf("unexpected active access log: %s", line)
				case strings.HasPrefix(line, "proxy_") && !strings.HasPrefix(line, "proxy_pass "):
					t.Errorf("proxy policy must come from the gateway: %s", line)
				}
			}
			if active != len(tc.checks) || optional != len(tc.checks) {
				t.Error("each proxy location must enable JSON and offer text as a commented alternative")
			}
			if strings.Count(upstreams, "\nupstream ") != len(tc.checks) || strings.Count(locations, "\nlocation ") != len(tc.checks) {
				t.Error("each probe needs one upstream and one location")
			}
			port := 8881
			for _, service := range tc.services {
				group, route, listen := "order_service_http", "/v1/", 8880
				if name, ok := strings.CutPrefix(service, "realtime:"); ok {
					group, route, listen = "order_service_ws_"+name, "= /ws/"+name, port
					port++
					instance := read("conf.example/realtime." + name + ".yaml")
					if !strings.Contains(instance, "\ntrustedProxies: []") {
						t.Errorf("%s must default to untrusted proxies", service)
					}
					if !strings.Contains(instance, fmt.Sprintf("127.0.0.1:%d", listen)) {
						t.Errorf("unexpected port for %s", service)
					}
				} else if service != "http" {
					continue
				}
				_, rest, found := strings.Cut(upstreams, "upstream "+group+" {")
				block, _, closed := strings.Cut(rest, "}")
				if !found || !closed || !strings.Contains(locations, "location "+route+" {\n    proxy_pass http://"+group+";") {
					t.Errorf("incorrect proxy mapping for %s", service)
				}
				if strings.Count(block, "\n    zone ") != 1 || !strings.Contains(block, "\n    zone "+group+" 512k;") {
					t.Errorf("%s must have one matching 512k zone", group)
				}
				for _, ip := range []string{"10.0.0.11", "10.0.0.12"} {
					if !strings.Contains(block, fmt.Sprintf("server %s:%d weight=1 max_fails=0;", ip, listen)) {
						t.Errorf("%s missing primary %s:%d", group, ip, listen)
					}
				}
				backup := fmt.Sprintf("# server 10.0.0.13:%d backup max_fails=0;", listen)
				if !strings.Contains(block, backup) || strings.Count(block, "\n    server ") != 2 {
					t.Errorf("%s must have two active primaries and a commented backup", group)
				}
				if strings.Contains(block, "keepalive 64;") != (service == "http") {
					t.Errorf("unexpected keepalive configuration for %s", group)
				}
			}
		})
	}
}

func TestElasticsearchDefaultClient(t *testing.T) {
	for _, version := range []string{"v7", "v8", "v9"} {
		t.Run(version, func(t *testing.T) {
			p, err := newProject(Options{Name: "shop", Resources: []string{"elasticsearch-" + version}})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := p.render(dir, "../../../..", "v0.2.15"); err != nil {
				t.Fatal(err)
			}
			prefix := strings.ToUpper(version) + "Default"
			for file, want := range map[string]string{
				"bootstrap/resource.go":                                   "elasticsearchboot.Instances(" + version + ".Named(elasticsearch." + prefix + "ResourceName))",
				"conf.example/elasticsearch." + version + "-default.yaml": "",
				"internal/infra/elasticsearch/client.go":                  "func " + prefix + "Client() *elasticsearchx.Client {\n\treturn elasticsearchx.Named(" + prefix + "ResourceName)\n}",
			} {
				data, err := os.ReadFile(filepath.Join(dir, file))
				if err != nil || !strings.Contains(string(data), want) {
					t.Errorf("%s missing %q: %v", file, want, err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, "conf.example/elasticsearch.default.yaml")); !os.IsNotExist(err) {
				t.Errorf("unexpected unversioned Elasticsearch config (%v)", err)
			}
		})
	}
}

func TestInvalidSelection(t *testing.T) {
	for _, o := range []Options{
		{Name: "app", Resources: []string{"sqlite", "sqlite:default"}},
		{Name: "app", Resources: []string{"httpcall", "httpcall:default"}},
		{Name: "../escape"}, {Name: "control"}, {Name: "bad path"},
		{Name: "Control"}, {Name: "SUPERVISE"}, {Name: "vendor"}, {Name: "go"}, {Name: "toolchain"},
		{Name: "all"}, {Name: "std"}, {Name: "cmd"},
		{Name: "app", Resources: []string{"unknown"}}, {Name: "app", Resources: []string{"mysql:a/b"}},
		{Name: "app", Resources: []string{"redis", "redis:default"}}, {Name: "app", Services: []string{"cron:a"}},
		{Name: "app", Services: []string{"pprof:default"}}, {Name: "app", Services: []string{"pprof", "pprof"}},
		{Name: "app", Services: []string{"prometheus:default"}}, {Name: "app", Services: []string{"prometheus", "prometheus"}},
		{Name: "app", Resources: []string{"elasticsearch-v7", "elasticsearch-v7:DEFAULT"}},
		{Name: "app", Services: []string{"http", "http"}}, {Name: "app", Services: []string{"nats-consumer:orders"}, Resources: []string{"nats:other"}},
	} {
		if _, err := newProject(o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
}

func TestCreateFailureLeavesDestinationIntact(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	opt := Options{Name: "worker"}
	if err := Create(t.Context(), dir, "v0.0.0", opt); err == nil {
		t.Fatal("expected module download failure")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial project after error: %v %v", entries, err)
	}
	if err := os.Mkdir(filepath.Join(dir, opt.Name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := Create(t.Context(), dir, "v0.0.0", opt); err == nil || !strings.Contains(err.Error(), "目标已存在") {
		t.Fatalf("existing directory: %v", err)
	}
}
