package prometheusboot

import (
	"context"
	"fmt"
	"net/http"

	"github.com/bpcoder16/pixiu/httpobs"
	"github.com/bpcoder16/pixiu/infra/prometheusx"
	"github.com/prometheus/client_golang/prometheus"
)

func registerHTTP(reg *prometheusx.Registry) (httpobs.Observer, error) {
	requests := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "baize_http_server_requests_total",
		Help: "Total number of completed HTTP requests by status class.",
	}, []string{"method", "route", "status_class"})
	// 直方图只按方法和路由聚合，避免为每类状态码复制整组桶。
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: "baize_http_server_request_duration_seconds",
		Help: "HTTP request duration in seconds.",
		// Baize 各实例统一分桶，便于 Qilin 跨实例聚合。5ms 用于区分快请求，
		// Qilin 的慢请求面板依赖 le="0.8" 计算严格超过 800ms 的比例。
		Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 0.8, 1, 2.5, 5, 10},
	}, []string{"method", "route"})
	// 进程级计数从零开始导出。按需创建的路由序列在首次抓取时可能已经非零，
	// 汇总这些序列的增速会低估服务 QPS 和计算 5xx 占比时的分母。
	completed := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "baize_http_server_completed_requests_total",
		Help: "Total number of HTTP requests observed by this process.",
	})
	serverErrors := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "baize_http_server_errors_total",
		Help: "Total number of HTTP requests with a 5xx response.",
	})
	panics := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "baize_http_server_recovered_panics_total",
		Help: "Total number of HTTP request panics caught by recovery.",
	})
	panicsByRoute := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "baize_http_server_recovered_panics_by_route_total",
		Help: "HTTP request panics caught by recovery, by method and route.",
	}, []string{"method", "route"})
	for _, collector := range []prometheus.Collector{requests, duration, completed, serverErrors, panics, panicsByRoute} {
		if err := reg.Register(collector); err != nil {
			return nil, fmt.Errorf("prometheusboot: register HTTP metrics: %w", err)
		}
	}
	return func(_ context.Context, result httpobs.RequestResult) {
		completed.Inc()
		method := methodLabel(result.Method)
		class := statusClass(result)
		requests.WithLabelValues(method, result.Route, class).Inc()
		duration.WithLabelValues(method, result.Route).Observe(result.Duration.Seconds())
		// panic 可能发生在响应已提交之后，按实际状态与恢复结果分别累计。
		if class == "5xx" {
			serverErrors.Inc()
		}
		if result.Panicked {
			panics.Inc()
			panicsByRoute.WithLabelValues(method, result.Route).Inc()
		}
	}, nil
}

// 方法标签只用固定常量，既限制时序数量，也避免通过 HTTP/1 的方法子串长期持有整条请求行。
func methodLabel(method string) string {
	switch method {
	case http.MethodGet:
		return http.MethodGet
	case http.MethodHead:
		return http.MethodHead
	case http.MethodPost:
		return http.MethodPost
	case http.MethodPut:
		return http.MethodPut
	case http.MethodPatch:
		return http.MethodPatch
	case http.MethodDelete:
		return http.MethodDelete
	case http.MethodConnect:
		return http.MethodConnect
	case http.MethodOptions:
		return http.MethodOptions
	case http.MethodTrace:
		return http.MethodTrace
	default:
		return "OTHER"
	}
}

func statusClass(result httpobs.RequestResult) string {
	// 只有中断前尚未写出响应时才没有 HTTP 状态码。
	if result.Status == 0 && result.Aborted {
		return "aborted"
	}
	if result.Status < 100 || result.Status >= 600 {
		return "unknown"
	}
	return [...]string{"", "1xx", "2xx", "3xx", "4xx", "5xx"}[result.Status/100]
}
