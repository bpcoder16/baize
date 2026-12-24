// Package httpobserve 在服务装配期间传递 HTTP 观察回调，避免两个可选服务相互引入 Gin 和 Prometheus。
package httpobserve

import (
	"context"

	"github.com/bpcoder16/pixiu/httpobs"
)

type factoryKey struct{}

// WithFactory 延迟到 HTTP 服务构造时再注册指标，避免后台进程占用 HTTP 指标名。
func WithFactory(ctx context.Context, factory func() (httpobs.Observer, error)) context.Context {
	return context.WithValue(ctx, factoryKey{}, factory)
}

// New 在未启用观察时返回 nil 回调。
func New(ctx context.Context) (httpobs.Observer, error) {
	factory, _ := ctx.Value(factoryKey{}).(func() (httpobs.Observer, error))
	if factory == nil {
		return nil, nil
	}
	return factory()
}
