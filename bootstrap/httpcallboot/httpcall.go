// Package httpcallboot 按实例名装配普通或多节点 HTTP 下游客户端。
// 将 httpcallboot.Instances("orders") 加入 bootstrap.Plan.Resources，
// 在入口配置同目录提供 httpcall.orders.yaml，业务通过 httpcall.Named("orders") 借用客户端。
package httpcallboot

import (
	"errors"
	"net/http"
	"time"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/pixiu/infra/httpcall"
	"github.com/go-resty/resty/v2"
)

// Instances 声明由白泽创建、退出时统一停止探测并释放空闲连接的 HTTP 客户端。
func Instances(names ...string) bootstrap.Resource {
	return bootstrap.NamedInstances(constant.ResourceHTTPCall, names, open, httpcall.CloseAll)
}

type fileConfig struct {
	BaseURL        string                  `mapstructure:"baseURL"`
	Cluster        *httpcall.ClusterConfig `mapstructure:"cluster"`
	Timeout        *time.Duration          `mapstructure:"timeout"`
	LogRequests    *bool                   `mapstructure:"logRequests"`
	LogDetails     bool                    `mapstructure:"logDetails"`
	PropagateLogID *bool                   `mapstructure:"propagateLogID"`
	Pool           *poolConfig             `mapstructure:"pool"`
}

// 省略的字段沿用 Resty 的 Transport 设置，显式零值按 net/http 的语义生效。
type poolConfig struct {
	MaxIdleConns        *int           `mapstructure:"maxIdleConns"`
	MaxIdleConnsPerHost *int           `mapstructure:"maxIdleConnsPerHost"`
	MaxConnsPerHost     *int           `mapstructure:"maxConnsPerHost"`
	IdleConnTimeout     *time.Duration `mapstructure:"idleConnTimeout"`
}

func (cfg *fileConfig) validate() error {
	if cfg.BaseURL != "" && cfg.Cluster != nil {
		return errors.New("httpcall: baseURL and cluster cannot be configured together")
	}
	if cfg.Timeout != nil && *cfg.Timeout < 0 {
		return errors.New("httpcall: negative timeout")
	}
	if p := cfg.Pool; p != nil {
		if p.MaxIdleConns != nil && *p.MaxIdleConns < 0 ||
			p.MaxIdleConnsPerHost != nil && *p.MaxIdleConnsPerHost < 0 ||
			p.MaxConnsPerHost != nil && *p.MaxConnsPerHost < 0 ||
			p.IdleConnTimeout != nil && *p.IdleConnTimeout < 0 {
			return errors.New("httpcall: negative pool setting")
		}
	}
	return nil
}

func open(_, name string, cfg *fileConfig) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	opts := []httpcall.Option{
		httpcall.OptLogRequests(cfg.LogRequests == nil || *cfg.LogRequests),
		httpcall.OptLogDetails(cfg.LogDetails),
		httpcall.OptPropagateLogID(cfg.PropagateLogID == nil || *cfg.PropagateLogID),
		httpcall.OptResty(cfg.configure),
	}
	if cfg.BaseURL != "" {
		opts = append(opts, httpcall.OptBaseURL(cfg.BaseURL))
	}
	if cfg.Cluster != nil {
		opts = append(opts, httpcall.OptCluster(*cfg.Cluster))
	}
	_, err := httpcall.NewNamed(name, opts...)
	return err
}

func (cfg *fileConfig) configure(r *resty.Client) {
	if cfg.Timeout != nil {
		r.SetTimeout(*cfg.Timeout)
	}
	p := cfg.Pool
	if p == nil {
		return
	}
	tr := r.GetClient().Transport.(*http.Transport).Clone()
	if p.MaxIdleConns != nil {
		tr.MaxIdleConns = *p.MaxIdleConns
	}
	if p.MaxIdleConnsPerHost != nil {
		tr.MaxIdleConnsPerHost = *p.MaxIdleConnsPerHost
	}
	if p.MaxConnsPerHost != nil {
		tr.MaxConnsPerHost = *p.MaxConnsPerHost
	}
	if p.IdleConnTimeout != nil {
		tr.IdleConnTimeout = *p.IdleConnTimeout
	}
	r.SetTransport(tr)
}
