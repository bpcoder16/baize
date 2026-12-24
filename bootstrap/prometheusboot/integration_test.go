package prometheusboot_test

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/baize/bootstrap/prometheusboot"
	"github.com/bpcoder16/pixiu/infra/ginx"
	"github.com/bpcoder16/pixiu/lifecycle"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/swaggo/swag"
)

func TestPrometheusPlan(t *testing.T) {
	// 环境、日志和 Swag 注册表均为进程级状态，每个装配组合独立启动。
	mode := os.Getenv("BAIZE_TEST_PROMETHEUS_PLAN")
	if mode == "" {
		for _, mode := range []string{"http-first", "prometheus-first", "http-metrics-off", "disabled"} {
			t.Run(mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPrometheusPlan$")
				cmd.Env = append(os.Environ(), "BAIZE_TEST_PROMETHEUS_PLAN="+mode)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			})
		}
		return
	}
	t.Chdir(t.TempDir())
	swag.Register(swag.Name, &swag.Spec{SwaggerTemplate: `{"swagger":"2.0","paths":{}}`})
	reserve := func() net.Listener {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return ln
	}
	httpPort, metricsPort := reserve(), reserve()
	httpAddr, metricsAddr := httpPort.Addr().String(), metricsPort.Addr().String()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := "env: {appName: shop, runMode: test, timeLocation: UTC, localIP: 127.0.0.1}\nlog: {format: text, hookStd: false}\n"
	if mode == "disabled" {
		app += "disabledServices: [prometheus]\n"
	} else {
		cfg := "addr: " + metricsAddr + "\ngoRuntime: false\nprocess: false\nmaxRequestsInFlight: 1\n"
		if mode == "http-metrics-off" {
			cfg += "httpMetrics: false\n"
		}
		write("prometheus.yaml", cfg)
	}
	write("app.yaml", app)
	write("http.yaml", "addr: "+httpAddr+"\n")
	write("gin.yaml", "requireLogID: true\ndisableAccessLog: true\n")

	api := httpboot.Gin(func(r *gin.Engine) {
		r.GET("/orders/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		r.GET("/panic", func(*gin.Context) { panic("test") })
		r.GET("/committed", func(c *gin.Context) {
			c.String(http.StatusAccepted, "accepted")
			panic("after response")
		})
	})
	services := []bootstrap.Service{api, prometheusboot.Service()}
	if mode == "prometheus-first" {
		services[0], services[1] = services[1], services[0]
	}
	prepared := make(chan struct{})
	plan := bootstrap.Plan{
		Services: services,
		Prepare: []bootstrap.Step{{
			Name: "register-metrics",
			Init: func(ctx context.Context, _ string, _ *lifecycle.Stack) error {
				defer close(prepared)
				reg, ok := prometheusboot.FromContext(ctx)
				if ok != (mode != "disabled") {
					return fmt.Errorf("FromContext 注册表可用性与 %s 不符", mode)
				}
				if !ok {
					return nil
				}
				gauge := prometheus.NewGauge(prometheus.GaugeOpts{Name: "shop_orders"})
				gauge.Set(7)
				return reg.Register(gauge)
			},
		}},
	}
	httpPort.Close()
	metricsPort.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- bootstrap.Run(ctx, "app.yaml", plan) }()
	// Run 在 Prepare 前设置 time.Local，客户端必须等这一步完成后才能读取时间。
	select {
	case <-prepared:
	case err := <-done:
		cancel()
		t.Fatalf("服务在准备阶段结束前退出：%v", err)
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("bootstrap.Run: %v", err)
		}
	}()

	client := &http.Client{Timeout: 2 * time.Second}
	get := func(addr, path string, status int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if addr == httpAddr {
			req.Header.Set(ginx.TraceHeader, "integration-probe")
		}
		// 两个监听器并发启动，只重试尚未建立连接的请求。
		deadline := time.Now().Add(3 * time.Second)
		for {
			resp, err := client.Do(req)
			if err != nil {
				if time.Now().After(deadline) {
					t.Fatal(err)
				}
				time.Sleep(10 * time.Millisecond)
				continue
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != status {
				t.Fatalf("GET %s = %d, %v，期望 %d", req.URL, resp.StatusCode, err, status)
			}
			return string(body)
		}
	}
	get(httpAddr, "/health", http.StatusOK)
	get(httpAddr, "/ready", http.StatusOK)
	if mode == "http-first" || mode == "prometheus-first" {
		body := get(metricsAddr, "/metrics", http.StatusOK)
		if !strings.Contains(body, "\nbaize_http_server_completed_requests_total 0\n") ||
			!strings.Contains(body, "\nbaize_http_server_errors_total 0\n") ||
			!strings.Contains(body, "\nbaize_http_server_recovered_panics_total 0\n") {
			t.Errorf("首个业务请求前未导出进程级 HTTP 计数零值：%s", body)
		}
	}
	get(httpAddr, "/orders/42", http.StatusNoContent)
	get(httpAddr, "/orders/43", http.StatusNoContent)
	get(httpAddr, "/unknown/44", http.StatusNotFound)
	if mode == "disabled" {
		return
	}
	get(httpAddr, "/panic", http.StatusInternalServerError)
	if body := get(httpAddr, "/committed", http.StatusAccepted); body != "accepted" {
		t.Errorf("恢复 panic 后已提交的响应被改写：%q", body)
	}
	get(metricsAddr, "/health", http.StatusNotFound)
	body := get(metricsAddr, "/metrics", http.StatusOK)
	if !strings.Contains(body, "\nshop_orders 7\n") {
		t.Fatalf("未导出 Prepare 注册的指标：%s", body)
	}
	if mode == "http-metrics-off" {
		if strings.Contains(body, "baize_http_server_") {
			t.Errorf("关闭 HTTP 采集后仍导出了请求指标：%s", body)
		}
		return
	}
	for _, sample := range []string{
		`baize_http_server_completed_requests_total 5`,
		`baize_http_server_requests_total{method="GET",route="/orders/:id",status_class="2xx"} 2`,
		`baize_http_server_requests_total{method="GET",route="/committed",status_class="2xx"} 1`,
		`baize_http_server_requests_total{method="GET",route="unmatched",status_class="4xx"} 1`,
		`baize_http_server_request_duration_seconds_count{method="GET",route="/orders/:id"} 2`,
		`baize_http_server_errors_total 1`,
		`baize_http_server_recovered_panics_total 2`,
		`baize_http_server_recovered_panics_by_route_total{method="GET",route="/panic"} 1`,
		`baize_http_server_recovered_panics_by_route_total{method="GET",route="/committed"} 1`,
	} {
		if !strings.Contains(body, "\n"+sample+"\n") {
			t.Errorf("缺少样本 %s，抓取结果：%s", sample, body)
		}
	}
	for _, path := range []string{"/health", "/ready", "/orders/42", "/orders/43", "/unknown/44"} {
		if strings.Contains(body, path) {
			t.Errorf("指标不应包含探针或具体请求路径 %s", path)
		}
	}
}
