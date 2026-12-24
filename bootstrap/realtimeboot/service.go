// Package realtimeboot 装配以 WebSocket 提供服务的命名 Realtime 实例。
package realtimeboot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/internal/drainprobe"
	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/baize/service/realtime"
	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/bpcoder16/pixiu/infra/configx"
	"github.com/bpcoder16/pixiu/infra/httpserver"
	"github.com/bpcoder16/pixiu/infra/websocketx"
)

const (
	healthPath = "/health"
	readyPath  = "/ready"
)

type fileConfig struct {
	HTTP           httpserver.Config `mapstructure:",squash"`
	Path           string            `mapstructure:"path"`
	TrustedProxies []string          `mapstructure:"trustedProxies"`
	proxies        *websocketx.TrustedProxies
}

// Service 声明 realtime:<name>。启用时 Build 读取 realtime.<name>.yaml，再调用工厂。
// 工厂每次返回一个新建、未登记的 Server。业务可通过 realtime.Named(name) 取得它。
// Run 开启独立监听，Stop、Wait 和 Cancel 统一管理 HTTP 请求和已升级的连接。
func Service(name string, newServer func() (*realtime.Server, error)) bootstrap.Service {
	serviceName := constant.ServiceRealtime + ":" + name
	filename := "realtime." + name + ".yaml"
	return bootstrap.Service{
		Name: serviceName,
		HealthAddr: func(dir string) (string, error) {
			configPath := filepath.Join(dir, filename)
			cfg, err := readConfig(configPath)
			if err != nil {
				return "", err
			}
			return cfg.HTTP.Addr, nil
		},
		Build: func(_ context.Context, dir string) (apprun.Service, error) {
			if !bootstrap.ValidNamePart(name) || newServer == nil {
				return apprun.Service{}, fmt.Errorf("realtimeboot: %q requires a valid instance name and server factory", serviceName)
			}
			configPath := filepath.Join(dir, filename)
			cfg, err := readConfig(configPath)
			if err != nil {
				return apprun.Service{}, err
			}
			s := &service{upgradePath: cfg.Path}
			s.http, err = httpserver.New(cfg.HTTP, http.HandlerFunc(s.serveHTTP))
			if err != nil {
				return apprun.Service{}, fmt.Errorf("realtimeboot: create listener from %q: %w", configPath, err)
			}
			s.server, err = newServer()
			if err == nil {
				err = realtime.Register(name, s.server, cfg.proxies)
			}
			if err != nil {
				s.http.Cancel()
				return apprun.Service{}, fmt.Errorf("realtimeboot: build %q: %w", serviceName, err)
			}
			return apprun.Service{
				Name:   serviceName,
				Run:    s.run,
				Stop:   s.stop,
				Wait:   s.wait,
				Cancel: s.cancel,
			}, nil
		},
	}
}

func readConfig(filename string) (*fileConfig, error) {
	cfg, err := configx.Parse[fileConfig](filename)
	if err != nil {
		return nil, err
	}
	if cfg.HTTP.Addr == "" || strings.TrimSpace(cfg.HTTP.Addr) != cfg.HTTP.Addr {
		return nil, fmt.Errorf("realtimeboot: %s requires addr without surrounding whitespace", filename)
	}
	// 升级路径不能占用内置的健康和就绪探针。
	if !strings.HasPrefix(cfg.Path, "/") || path.Clean(cfg.Path) != cfg.Path ||
		strings.ContainsAny(cfg.Path, "{}?#% \t\r\n") ||
		cfg.Path == healthPath || cfg.Path == readyPath {
		return nil, fmt.Errorf("realtimeboot: %s requires a literal absolute path other than %s or %s", filename, healthPath, readyPath)
	}
	// nil 沿用工厂配置，显式空列表或空字符串解码为非 nil 的空切片，关闭代理信任。
	if cfg.TrustedProxies != nil {
		parsed, err := websocketx.ParseTrustedProxies(cfg.TrustedProxies)
		if err != nil {
			return nil, fmt.Errorf("realtimeboot: trustedProxies in %q: %w", filename, err)
		}
		cfg.proxies = &parsed
	}
	return cfg, nil
}

type service struct {
	upgradePath string
	http        *httpserver.Server
	server      *realtime.Server
	started     atomic.Bool
}

func (s *service) serveHTTP(w http.ResponseWriter, r *http.Request) {
	isProbe := r.URL.Path == healthPath || r.URL.Path == readyPath
	if !isProbe && r.URL.Path != s.upgradePath {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !isProbe {
		s.server.ServeHTTP(w, r)
		return
	}

	// 两个探针都检查 Realtime 运行状态，部署摘流只影响就绪探针。
	if !s.server.Ready() || (r.URL.Path == readyPath && !drainprobe.Ready()) {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if r.URL.Path == readyPath {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (s *service) run() error {
	if !s.started.CompareAndSwap(false, true) {
		return apprun.ErrStarted
	}
	done := make(chan error, 1)
	go func() {
		err := s.server.Run()
		_ = s.http.Stop()
		done <- err
	}()
	runErr := s.http.Run()
	_ = s.server.Stop()
	// 监听失败须立即通知外层管理器，由共享的停机期限约束排空。
	if runErr != nil && !errors.Is(runErr, httpserver.ErrClosed) {
		return runErr
	}
	return <-done
}

func (s *service) stop() error {
	return errors.Join(s.server.Stop(), s.http.Stop())
}

func (s *service) wait(ctx context.Context) error {
	httpErr := s.http.Wait(ctx)
	serverErr := s.server.Wait(ctx)
	// 两侧共享同一等待期限。直接返回纯超时，便于 apprun 统一报告，其他错误仍须保留。
	switch {
	case httpErr == nil:
		return serverErr
	case serverErr == nil:
		return httpErr
	case httpErr == context.DeadlineExceeded && serverErr == context.DeadlineExceeded:
		return context.DeadlineExceeded
	default:
		return errors.Join(httpErr, serverErr)
	}
}

func (s *service) cancel() {
	s.server.Cancel()
	s.http.Cancel()
}
