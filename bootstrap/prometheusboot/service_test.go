package prometheusboot

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/internal/httpobserve"
	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/prometheus/client_golang/prometheus"
)

func configDir(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "prometheus.yaml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func scrape(t *testing.T, ctx context.Context) string {
	t.Helper()
	reg, ok := FromContext(ctx)
	if !ok {
		t.Fatal("缺少本次启动的注册表")
	}
	w := httptest.NewRecorder()
	reg.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("抓取状态 = %d，响应 = %s", w.Code, w.Body)
	}
	return w.Body.String()
}

func TestConfig(t *testing.T) {
	for _, dir := range []string{configDir(t, "{}"), "../../conf.example"} {
		ctx, err := prepare(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig(dir)
		if err != nil || cfg.Addr != "127.0.0.1:18881" {
			t.Fatalf("%s 默认地址 = %+v, %v", dir, cfg, err)
		}
		if !strings.Contains(scrape(t, ctx), "\ngo_goroutines ") {
			t.Error("默认应导出 Go 运行时指标")
		}
		if observe, err := httpobserve.New(ctx); err != nil || observe == nil {
			t.Fatalf("默认未启用 HTTP 指标：%v", err)
		}
	}
	ctx, err := prepare(t.Context(), configDir(t, "addr: '[::1]:19001'\ngoRuntime: false\nprocess: false\nhttpMetrics: false\nmaxRequestsInFlight: 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if body := scrape(t, ctx); body != "" {
		t.Errorf("关闭内置采集器后仍有样本：%s", body)
	}
	if observe, err := httpobserve.New(ctx); err != nil || observe != nil {
		t.Errorf("关闭 HTTP 指标时仍创建了观察回调或发生错误：%v", err)
	}
	if _, err := prepare(t.Context(), t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("配置缺失时得到 %v", err)
	}
	for _, body := range []string{
		"addr: '127.0.0.1'", "addr: ':0'", "addr: 'localhost:65536'",
		"maxRequestsInFlight: -1", "goRuntime: 'false'", "process: 0", "httpMetrics: no-such-bool", "extra: true",
	} {
		if _, err := prepare(t.Context(), configDir(t, body)); err == nil || !strings.Contains(err.Error(), "prometheus.yaml") {
			t.Errorf("%q 应返回包含配置文件路径的错误，得到 %v", body, err)
		}
	}
}

func TestScrapeConcurrency(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		limit        int
	}{
		{"default", "", 2},
		{"zero", "maxRequestsInFlight: 0", 2},
		{"one", "maxRequestsInFlight: 1", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := configDir(t, "goRuntime: false\nprocess: false\n"+tc.config+"\n")
			synctest.Test(t, func(t *testing.T) {
				ctx, err := prepare(t.Context(), dir)
				if err != nil {
					t.Fatal(err)
				}
				reg, _ := FromContext(ctx)
				hold, release := context.WithCancel(t.Context())
				defer release()
				gauge := prometheus.NewGaugeFunc(prometheus.GaugeOpts{Name: "blocked"}, func() float64 {
					<-hold.Done()
					return 1
				})
				if err := reg.Register(gauge); err != nil {
					t.Fatal(err)
				}

				// 已接纳的抓取均停在采集器内，只有超限的请求可以提前返回。
				results := make(chan int, tc.limit+1)
				for range tc.limit + 1 {
					go func() {
						w := httptest.NewRecorder()
						reg.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
						results <- w.Code
					}()
				}
				synctest.Wait()
				if len(results) != 1 || <-results != http.StatusServiceUnavailable {
					t.Fatal("应仅有一个超限请求返回 503")
				}
				release()
				synctest.Wait()
				if len(results) != tc.limit {
					t.Fatalf("完成抓取的请求数 = %d，期望 %d", len(results), tc.limit)
				}
				for range tc.limit {
					if code := <-results; code != http.StatusOK {
						t.Fatalf("已接纳请求状态 = %d", code)
					}
				}
				if !strings.Contains(scrape(t, ctx), "\nblocked 1\n") {
					t.Error("释放并发名额后未能再次抓取指标")
				}
			})
		})
	}
}

func TestRegistryScope(t *testing.T) {
	if r, ok := FromContext(t.Context()); ok || r != nil {
		t.Fatal("未启用时不应有注册表")
	}
	dir := configDir(t, "goRuntime: false\nprocess: false\n")
	ctx, err := prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	other, err := prepare(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := FromContext(ctx)
	g := prometheus.NewGauge(prometheus.GaugeOpts{Name: "queue_depth"})
	if err := reg.Register(g); err != nil {
		t.Fatal(err)
	}
	g.Set(7)
	if !strings.Contains(scrape(t, ctx), "\nqueue_depth 7\n") || scrape(t, other) != "" {
		t.Fatal("业务指标未按本次启动隔离")
	}
}

func TestServiceLifecycle(t *testing.T) {
	decl := Service()
	if decl.Name != "prometheus" || decl.HealthAddr != nil || decl.BeforePrepare == nil {
		t.Fatalf("监控服务声明错误：%+v", decl)
	}
	path := filepath.Join(t.TempDir(), "app.yaml")
	if err := os.WriteFile(path, []byte("disabledServices: [prometheus]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.Run(t.Context(), path, bootstrap.Plan{Services: []bootstrap.Service{decl}}); !errors.Is(err, apprun.ErrNoServices) {
		t.Fatalf("唯一服务禁用后得到 %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := configDir(t, "addr: "+ln.Addr().String())
	for _, stopFirst := range []bool{true, false} {
		ctx, err := prepare(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		s, err := decl.Build(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		if s.Name != decl.Name {
			t.Fatalf("监控服务名称 = %q，期望 %q", s.Name, decl.Name)
		}
		if stopFirst {
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := s.Run(); err != nil {
				t.Fatalf("提前停收后 Run = %v", err)
			}
		} else {
			var op *net.OpError
			if err := s.Run(); !errors.As(err, &op) || op.Op != "listen" {
				t.Fatalf("端口占用时 Run = %v", err)
			}
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
		}
		wait, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		err = s.Wait(wait)
		cancel()
		s.Cancel()
		if err != nil {
			t.Fatal(err)
		}
	}
}
