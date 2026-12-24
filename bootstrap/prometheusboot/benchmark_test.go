package prometheusboot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bpcoder16/pixiu/httpobs"
	"github.com/bpcoder16/pixiu/infra/prometheusx"
)

// 预热每条路由，分别衡量稳定流量下的请求统计和只含 HTTP 指标的抓取成本。
func benchmarkHTTP(b *testing.B, routes int) (httpobs.Observer, []httpobs.RequestResult, http.Handler) {
	b.Helper()
	reg, err := prometheusx.New(prometheusx.Config{DisableGoRuntime: true, DisableProcess: true})
	if err != nil {
		b.Fatal(err)
	}
	observe, err := registerHTTP(reg)
	if err != nil {
		b.Fatal(err)
	}
	results := make([]httpobs.RequestResult, routes)
	for i := range results {
		results[i] = httpobs.RequestResult{
			Method:   http.MethodGet,
			Route:    fmt.Sprintf("/v1/orders/%d/:id", i),
			Status:   http.StatusOK,
			Duration: 20 * time.Millisecond,
		}
		observe(b.Context(), results[i])
	}
	return observe, results, reg.Handler()
}

func BenchmarkHTTPObserve(b *testing.B) {
	for _, routes := range []int{1, 100} {
		b.Run(fmt.Sprintf("serial/%d", routes), func(b *testing.B) {
			observe, results, _ := benchmarkHTTP(b, routes)
			ctx := b.Context()
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				observe(ctx, results[i%routes])
				i++
			}
		})
		b.Run(fmt.Sprintf("parallel/%d", routes), func(b *testing.B) {
			observe, results, _ := benchmarkHTTP(b, routes)
			ctx := b.Context()
			b.ReportAllocs()
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				i := 0
				for pb.Next() {
					observe(ctx, results[i%routes])
					i++
				}
			})
		})
	}
}

func BenchmarkHTTPScrape(b *testing.B) {
	for _, tc := range []struct {
		name     string
		routes   int
		encoding string
	}{
		{"10", 10, ""},
		{"100", 100, ""},
		{"1000", 1000, ""},
		{"gzip/1000", 1000, "gzip"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			_, _, handler := benchmarkHTTP(b, tc.routes)
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			if tc.encoding != "" {
				req.Header.Set("Accept-Encoding", tc.encoding)
			}
			b.ReportAllocs()
			for b.Loop() {
				// 丢弃响应正文，保留完整的采集与编码，并校验压缩协商结果。
				w := &httptest.ResponseRecorder{}
				handler.ServeHTTP(w, req)
				if w.Code != http.StatusOK {
					b.Fatalf("抓取状态 = %d", w.Code)
				}
				if got := w.Header().Get("Content-Encoding"); got != tc.encoding {
					b.Fatalf("Content-Encoding = %q，期望 %q", got, tc.encoding)
				}
			}
		})
	}
}
