package prometheusboot_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/baize/bootstrap/prometheusboot"
	"github.com/bpcoder16/pixiu/infra/env"
	"github.com/bpcoder16/pixiu/infra/ginx"
	"github.com/bpcoder16/pixiu/logit"
	"github.com/gin-gonic/gin"
	"github.com/swaggo/swag"
)

// BenchmarkHTTPGin 通过实际装配的 Gin 引擎发请求，包含中间件和响应记录器开销，
// 排除网络传输、日志落盘和首次创建指标序列的开销。
func BenchmarkHTTPGin(b *testing.B) {
	dir := b.TempDir()
	if err := env.Init(env.Config{
		AppName:       "bench",
		RunMode:       env.RunModeRelease,
		TimeLocation:  "UTC",
		ConfigDirPath: dir,
		LocalIP:       "127.0.0.1",
	}); err != nil {
		b.Fatal(err)
	}
	swag.Register(swag.Name, &swag.Spec{SwaggerTemplate: `{"swagger":"2.0","paths":{}}`})
	previous, mode := logit.Default(), gin.Mode()
	logger := logit.MustNew(
		logit.OptMinLevel(logit.InfoLevel),
		logit.OptWriter(logit.NewWriter(io.Discard)),
	)
	logit.SetDefault(logger)
	b.Cleanup(func() {
		gin.SetMode(mode)
		logit.SetDefault(previous)
		_ = logit.Close(logger)
	})
	if err := os.WriteFile(filepath.Join(dir, "http.yaml"), []byte("addr: 127.0.0.1:0\n"), 0600); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prometheus.yaml"), []byte("goRuntime: false\nprocess: false\n"), 0600); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		logs    bool
		metrics bool
	}{
		{name: "Disabled"},
		{name: "Metrics", metrics: true},
		{name: "AccessLog", logs: true},
		{name: "AccessLogAndMetrics", logs: true, metrics: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			cfg := fmt.Sprintf("disableAccessLog: %t\n", !tc.logs)
			if err := os.WriteFile(filepath.Join(dir, "gin.yaml"), []byte(cfg), 0600); err != nil {
				b.Fatal(err)
			}
			ctx := b.Context()
			if tc.metrics {
				var err error
				ctx, err = prometheusboot.Service().BeforePrepare(ctx)
				if err != nil {
					b.Fatal(err)
				}
			}
			var engine *gin.Engine
			decl := httpboot.Gin(func(r *gin.Engine) {
				engine = r
				r.GET("/orders/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
			})
			service, err := decl.Build(ctx, dir)
			if err != nil {
				b.Fatal(err)
			}
			b.Cleanup(service.Cancel)
			req := httptest.NewRequest(http.MethodGet, "/orders/42", nil)
			req.Header.Set(ginx.TraceHeader, "benchmark")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != http.StatusNoContent {
				b.Fatalf("预热响应状态 = %d", w.Code)
			}
			b.ReportAllocs()
			for b.Loop() {
				engine.ServeHTTP(httptest.NewRecorder(), req)
			}
		})
	}
}
