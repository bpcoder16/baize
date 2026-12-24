package prometheusboot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/internal/httpobserve"
	"github.com/bpcoder16/baize/bootstrap/internal/httpservice"
	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/pixiu/httpobs"
	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/bpcoder16/pixiu/infra/env"
	"github.com/bpcoder16/pixiu/infra/httpserver"
	"github.com/bpcoder16/pixiu/infra/prometheusx"
)

type stateKey struct{}

type state struct {
	addr     string
	registry *prometheusx.Registry
}

// Service 声明进程唯一的 Prometheus 服务。启用时从入口配置同目录读取 prometheus.yaml。
// 独立监听 GET /metrics，不参与部署健康探测。
func Service() bootstrap.Service {
	return bootstrap.Service{
		Name: constant.ServicePrometheus,
		BeforePrepare: func(ctx context.Context) (context.Context, error) {
			return prepare(ctx, env.ConfigDirPath())
		},
		Build: build,
	}
}

// FromContext 从本次启动的 Prepare 或 Build 上下文借用注册表。未启用时返回 nil, false。
// 业务应在装配时注册采集器，运行时直接使用指标对象。
func FromContext(ctx context.Context) (*prometheusx.Registry, bool) {
	s, ok := ctx.Value(stateKey{}).(*state)
	if !ok {
		return nil, false
	}
	return s.registry, true
}

func prepare(ctx context.Context, dir string) (context.Context, error) {
	cfg, err := readConfig(dir)
	if err != nil {
		return nil, err
	}
	reg, err := prometheusx.New(prometheusx.Config{
		DisableGoRuntime:    cfg.GoRuntime != nil && !*cfg.GoRuntime,
		DisableProcess:      cfg.Process != nil && !*cfg.Process,
		MaxRequestsInFlight: cfg.MaxRequestsInFlight,
	})
	if err != nil {
		return nil, fmt.Errorf("prometheusboot: %q: %w", filepath.Join(dir, "prometheus.yaml"), err)
	}

	// 所有启用服务的 BeforePrepare 均先于 Prepare 和 Build，HTTP 接入不依赖声明顺序。
	ctx = context.WithValue(ctx, stateKey{}, &state{addr: cfg.Addr, registry: reg})
	if cfg.HTTPMetrics == nil || *cfg.HTTPMetrics {
		ctx = httpobserve.WithFactory(ctx, func() (httpobs.Observer, error) {
			return registerHTTP(reg)
		})
	}
	return ctx, nil
}

func build(ctx context.Context, _ string) (apprun.Service, error) {
	s, ok := ctx.Value(stateKey{}).(*state)
	if !ok {
		return apprun.Service{}, errors.New("prometheusboot: missing prepared registry")
	}
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", s.registry.Handler())
	server, err := httpserver.New(httpserver.Config{Addr: s.addr}, mux)
	if err != nil {
		return apprun.Service{}, fmt.Errorf("prometheusboot: create metrics server: %w", err)
	}
	return httpservice.Service(constant.ServicePrometheus, server), nil
}
