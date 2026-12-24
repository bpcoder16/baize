package prometheusboot

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/bpcoder16/baize/bootstrap/internal/httpobserve"
	"github.com/bpcoder16/pixiu/httpobs"
	"github.com/bpcoder16/pixiu/infra/ginx"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
)

func prepareHTTPMetrics(t *testing.T) (context.Context, httpobs.Observer) {
	t.Helper()
	ctx, err := prepare(t.Context(), configDir(t, "goRuntime: false\nprocess: false\n"))
	if err != nil {
		t.Fatal(err)
	}
	observe, err := httpobserve.New(ctx)
	if err != nil || observe == nil {
		t.Fatalf("创建观察回调失败：%v", err)
	}
	return ctx, observe
}

func TestHTTPMetrics(t *testing.T) {
	ctx, observe := prepareHTTPMetrics(t)
	// 首次业务请求前就要有可抓取的零值，按路由统计的序列仍按需创建。
	initial := scrape(t, ctx)
	for _, name := range []string{
		"baize_http_server_completed_requests_total",
		"baize_http_server_errors_total",
		"baize_http_server_recovered_panics_total",
	} {
		if !strings.Contains(initial, "\n"+name+" 0\n") {
			t.Errorf("缺少 %s 的初始零值", name)
		}
	}
	if strings.Contains(initial, "route=") {
		t.Error("未收到请求时不应创建路由时序")
	}
	result := httpobs.RequestResult{
		Method:   "GET",
		Route:    "/orders/:id",
		Status:   200,
		ClientIP: "192.0.2.10",
		Duration: 800 * time.Millisecond,
	}
	observe(t.Context(), result)
	// 响应已提交后发生 panic 时，保留实际响应类别，单独累计 panic。
	result.Panicked = true
	observe(t.Context(), result)
	observe(t.Context(), httpobs.RequestResult{
		Method:  "UNBOUNDED-METHOD",
		Route:   "unmatched",
		Status:  0,
		Aborted: true,
	})

	body := scrape(t, ctx)
	for _, want := range []string{
		`baize_http_server_completed_requests_total 3`,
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
	if strings.Contains(body, result.ClientIP) {
		t.Error("请求结果中的客户端 IP 不应出现在指标中")
	}

	// 只按实际 5xx 计数，普通服务错误不应计入 panic。
	for _, code := range []int{499, 500, 599, 600} {
		observe(t.Context(), httpobs.RequestResult{Method: "POST", Route: "/orders", Status: code})
	}
	body = scrape(t, ctx)
	if !strings.Contains(body, "\nbaize_http_server_completed_requests_total 7\n") ||
		!strings.Contains(body, "\nbaize_http_server_errors_total 2\n") ||
		!strings.Contains(body, "\nbaize_http_server_recovered_panics_total 1\n") {
		t.Fatalf("HTTP 请求、5xx 和 panic 汇总计数错误：%s", body)
	}
}

func TestMethodLabelDoesNotRetainRequestLine(t *testing.T) {
	// 模拟 HTTP/1 解析出的请求方法。直接检查标签是否仍引用请求行，避免依赖 GC 时机和堆大小。
	suffix := " /orders?q=" + strings.Repeat("x", 4096) + " HTTP/1.1"
	for _, method := range []string{
		http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
		http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace,
	} {
		line := method + suffix
		label := methodLabel(line[:len(method)])
		if label != method {
			t.Errorf("方法 %q 的标签为 %q", method, label)
		}
		if unsafe.StringData(label) == unsafe.StringData(line) {
			t.Errorf("方法标签 %q 仍引用完整请求行", method)
		}
	}
}

func TestHTTPDurationBuckets(t *testing.T) {
	ctx, observe := prepareHTTPMetrics(t)
	boundsMS := []int{5, 10, 25, 50, 100, 250, 500, 800, 1000, 2500, 5000, 10000}
	result := httpobs.RequestResult{Method: http.MethodGet, Route: "/orders/:id", Status: http.StatusOK}
	for _, ms := range boundsMS {
		result.Duration = time.Duration(ms) * time.Millisecond
		observe(ctx, result)
		result.Duration += time.Nanosecond
		observe(ctx, result)
	}

	body := scrape(t, ctx)
	const bucket = `baize_http_server_request_duration_seconds_bucket{method="GET",route="/orders/:id",le=`
	if got, want := strings.Count(body, bucket), len(boundsMS)+1; got != want {
		t.Errorf("含 +Inf 的桶数 = %d，期望 %d", got, want)
	}
	// 累计桶包含此前每组的两个请求，当前组只包含恰好等于上界的请求。
	for i, ms := range boundsMS {
		want := fmt.Sprintf(`%s"%g"} %d`, bucket, float64(ms)/1000, 2*i+1)
		if !strings.Contains(body, "\n"+want+"\n") {
			t.Errorf("%dms 边界缺少样本 %q", ms, want)
		}
	}
	if want := fmt.Sprintf(`%s"+Inf"} %d`, bucket, 2*len(boundsMS)); !strings.Contains(body, "\n"+want+"\n") {
		t.Errorf("缺少样本 %q", want)
	}
}

func TestHTTPAbort(t *testing.T) {
	ctx, observe := prepareHTTPMetrics(t)
	router, err := ginx.New(ginx.Config{
		DisableAccessLog: true,
		Observe:          observe,
	})
	if err != nil {
		t.Fatal(err)
	}
	router.GET("/abort", func(*gin.Context) { panic(http.ErrAbortHandler) })
	router.GET("/committed", func(c *gin.Context) {
		c.String(http.StatusServiceUnavailable, "busy")
		panic(http.ErrAbortHandler)
	})
	for _, path := range []string{"/abort", "/committed"} {
		// 在 net/http 接管中断前核对透传的异常，避免真实断连触发客户端重试。
		func() {
			defer func() {
				if got := recover(); got != http.ErrAbortHandler {
					t.Fatalf("%s 未透传 http.ErrAbortHandler，得到 %v", path, got)
				}
			}()
			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
		}()
	}
	body := scrape(t, ctx)
	for _, want := range []string{
		`baize_http_server_completed_requests_total 2`,
		`baize_http_server_requests_total{method="GET",route="/abort",status_class="aborted"} 1`,
		`baize_http_server_requests_total{method="GET",route="/committed",status_class="5xx"} 1`,
		`baize_http_server_errors_total 1`,
		`baize_http_server_recovered_panics_total 0`,
	} {
		if !strings.Contains(body, "\n"+want+"\n") {
			t.Errorf("中断请求缺少样本 %q，抓取结果：%s", want, body)
		}
	}
}

func TestHTTPObserveWhileScraping(t *testing.T) {
	ctx, observe := prepareHTTPMetrics(t)
	const workers, perWorker = 8, 500
	result := httpobs.RequestResult{
		Method:   http.MethodGet,
		Route:    "/orders/:id",
		Status:   http.StatusInternalServerError,
		Panicked: true,
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			<-start
			for range perWorker {
				observe(ctx, result)
			}
		})
	}
	close(start)
	// 各采集器独立读取，写入期间只检查抓取成功，写入完成后再比对总数。
	for range 10 {
		scrape(t, ctx)
	}
	wg.Wait()
	body := scrape(t, ctx)
	for _, name := range []string{
		"baize_http_server_completed_requests_total",
		"baize_http_server_errors_total",
		"baize_http_server_recovered_panics_total",
		`baize_http_server_requests_total{method="GET",route="/orders/:id",status_class="5xx"}`,
		`baize_http_server_request_duration_seconds_count{method="GET",route="/orders/:id"}`,
		`baize_http_server_recovered_panics_by_route_total{method="GET",route="/orders/:id"}`,
	} {
		if !strings.Contains(body, fmt.Sprintf("\n%s %d\n", name, workers*perWorker)) {
			t.Errorf("并发统计 %s 的计数错误：%s", name, body)
		}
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
			observe(t.Context(), httpobs.RequestResult{Method: "GET", Route: "/orders", Status: 200})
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
	if strings.Contains(scrape(t, ctx), "baize_http_server_") {
		t.Fatal("未装配 HTTP 服务时不应注册 HTTP 指标")
	}
	reg, _ := FromContext(ctx)
	if err := reg.Register(prometheus.NewCounter(prometheus.CounterOpts{Name: "baize_http_server_requests_total"})); err != nil {
		t.Fatal(err)
	}
	if _, err := httpobserve.New(ctx); err == nil {
		t.Fatal("重复定义 HTTP 指标应使装配失败")
	}
}
