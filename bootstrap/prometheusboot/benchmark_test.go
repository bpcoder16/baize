package prometheusboot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bpcoder16/baize/bootstrap/internal/httpobserve"
	"github.com/bpcoder16/pixiu/infra/prometheusx"
)

// 预热每条路由，分别衡量稳定流量下的请求统计和只含 HTTP 指标的抓取成本。
func benchmarkHTTP(b *testing.B, routes int) (httpobserve.Observer, []httpobserve.Result, http.Handler) {
	b.Helper()
	reg, err := prometheusx.New(prometheusx.Config{DisableGoRuntime: true, DisableProcess: true})
	if err != nil {
		b.Fatal(err)
	}
	observe, err := registerHTTP(reg)
	if err != nil {
		b.Fatal(err)
	}
	results := make([]httpobserve.Result, routes)
	for i := range results {
		results[i] = httpobserve.Result{
			Method:   http.MethodGet,
			Route:    fmt.Sprintf("/v1/orders/%d/:id", i),
			Status:   http.StatusOK,
			Duration: 20 * time.Millisecond,
		}
		observe(results[i])
	}
	return observe, results, reg.Handler()
}

func BenchmarkHTTPObserve(b *testing.B) {
	for _, routes := range []int{1, 100} {
		b.Run(fmt.Sprintf("serial/%d", routes), func(b *testing.B) {
			observe, results, _ := benchmarkHTTP(b, routes)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				observe(results[i%routes])
				i++
			}
		})
		b.Run(fmt.Sprintf("parallel/%d", routes), func(b *testing.B) {
			observe, results, _ := benchmarkHTTP(b, routes)
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					observe(results[i%routes])
					i++
				}
			})
		})
	}
}

func BenchmarkHTTPScrape(b *testing.B) {
	for _, routes := range []int{10, 100, 1000} {
		b.Run(fmt.Sprint(routes), func(b *testing.B) {
			_, _, handler := benchmarkHTTP(b, routes)
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			b.ReportAllocs()
			for b.Loop() {
				// 丢弃响应正文，保留完整的采集、编码和状态码检查。
				w := &httptest.ResponseRecorder{}
				handler.ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					b.Fatalf("抓取状态 = %d", w.Code)
				}
			}
		})
	}
}
