package prometheusboot

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/baize/bootstrap/internal/httpobserve"
	"github.com/prometheus/client_golang/prometheus"
)

func TestHTTPMetrics(t *testing.T) {
	ctx, err := prepare(t.Context(), configDir(t, "goRuntime: false\nprocess: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	observe, err := httpobserve.New(ctx)
	if err != nil || observe == nil {
		t.Fatalf("创建观察回调失败：%v", err)
	}
	// 首次业务请求前就要有可抓取的零值，按路由统计的序列仍按需创建。
	initial := scrape(t, ctx)
	for _, name := range []string{"baize_http_server_recovered_panics_total", "baize_http_server_errors_total"} {
		if !strings.Contains(initial, "\n"+name+" 0\n") {
			t.Errorf("缺少 %s 的初始零值", name)
		}
	}
	if strings.Contains(initial, "route=") {
		t.Error("未收到请求时不应创建路由时序")
	}
	result := httpobserve.Result{
		Method:   "GET",
		Route:    "/orders/:id",
		Status:   200,
		Duration: 800 * time.Millisecond,
	}
	observe(result)
	// 响应已提交后发生 panic 时，保留实际响应类别，单独累计 panic。
	result.Panicked = true
	observe(result)
	observe(httpobserve.Result{
		Method:  "UNBOUNDED-METHOD",
		Route:   "unmatched",
		Status:  0,
		Aborted: true,
	})

	body := scrape(t, ctx)
	for _, want := range []string{
		`baize_http_server_requests_total{method="GET",route="/orders/:id",status_class="2xx"} 2`,
		`baize_http_server_requests_total{method="OTHER",route="unmatched",status_class="aborted"} 1`,
		`baize_http_server_recovered_panics_total 1`,
		`baize_http_server_recovered_panics_by_route_total{method="GET",route="/orders/:id"} 1`,
		`baize_http_server_errors_total 0`,
		`baize_http_server_request_duration_seconds_bucket{method="GET",route="/orders/:id",le="0.8"} 2`,
		`baize_http_server_request_duration_seconds_count{method="GET",route="/orders/:id"} 2`,
	} {
		if !strings.Contains(body, "\n"+want+"\n") {
			t.Errorf("未找到样本 %q，抓取结果：%s", want, body)
		}
	}
	if strings.Contains(body, "UNBOUNDED-METHOD") {
		t.Error("未知方法不能直接用作标签")
	}

	// 只按实际 5xx 计数，普通服务错误不应计入 panic。
	for _, code := range []int{499, 500, 599, 600} {
		observe(httpobserve.Result{Method: "POST", Route: "/orders", Status: code})
	}
	body = scrape(t, ctx)
	if !strings.Contains(body, "\nbaize_http_server_errors_total 2\n") ||
		!strings.Contains(body, "\nbaize_http_server_recovered_panics_total 1\n") {
		t.Fatalf("5xx 和 panic 汇总计数错误：%s", body)
	}
}

func TestHTTPHistogramSuffixConflict(t *testing.T) {
	// Histogram 派生名在 Gather 时才参与冲突检查，业务必须避开整个 baize_ 前缀。
	for _, suffix := range []string{"_bucket", "_sum", "_count"} {
		t.Run(suffix, func(t *testing.T) {
			ctx, err := prepare(t.Context(), configDir(t, "goRuntime: false\nprocess: false\n"))
			if err != nil {
				t.Fatal(err)
			}
			reg, _ := FromContext(ctx)
			gauge := prometheus.NewGauge(prometheus.GaugeOpts{
				Name: "baize_http_server_request_duration_seconds" + suffix,
			})
			if err := reg.Register(gauge); err != nil {
				t.Fatal(err)
			}
			observe, err := httpobserve.New(ctx)
			if err != nil {
				t.Fatal(err)
			}
			scrape(t, ctx)
			observe(httpobserve.Result{Method: "GET", Route: "/orders", Status: 200})
			w := httptest.NewRecorder()
			reg.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("指标名冲突时返回 %d，期望 500", w.Code)
			}
		})
	}
}

func TestHTTPRegistrationConflict(t *testing.T) {
	ctx, err := prepare(t.Context(), configDir(t, "{}"))
	if err != nil {
		t.Fatal(err)
	}
	// 没有 HTTP 服务时，不应预先占用 HTTP 指标名。真正装配时才校验冲突。
	reg, _ := FromContext(ctx)
	if err := reg.Register(prometheus.NewCounter(prometheus.CounterOpts{Name: "baize_http_server_requests_total"})); err != nil {
		t.Fatal(err)
	}
	if _, err := httpobserve.New(ctx); err == nil {
		t.Fatal("重复定义 HTTP 指标应使装配失败")
	}
}
