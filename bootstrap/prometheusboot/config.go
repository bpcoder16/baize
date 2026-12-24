package prometheusboot

import (
	"fmt"
	"net"
	"path/filepath"
	"strconv"

	"github.com/bpcoder16/pixiu/infra/configx"
)

// 指针开关区分省略和显式关闭，三个采集项默认开启。
type fileConfig struct {
	Addr                string `mapstructure:"addr"`
	MaxRequestsInFlight int    `mapstructure:"maxRequestsInFlight"`
	GoRuntime           *bool  `mapstructure:"goRuntime"`
	Process             *bool  `mapstructure:"process"`
	HTTPMetrics         *bool  `mapstructure:"httpMetrics"`
}

func readConfig(dir string) (*fileConfig, error) {
	path := filepath.Join(dir, "prometheus.yaml")
	cfg, err := configx.Parse[fileConfig](path)
	if err != nil {
		return nil, err
	}
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:18881"
	}
	// 抓取端按固定地址发现进程，不能使用临时端口。地址解析及实际绑定留给 Run。
	_, port, err := net.SplitHostPort(cfg.Addr)
	if err != nil {
		return nil, fmt.Errorf("prometheusboot: %q addr: %w", path, err)
	}
	if n, parseErr := strconv.ParseUint(port, 10, 16); parseErr != nil || n == 0 {
		return nil, fmt.Errorf("prometheusboot: %q addr %q requires a nonzero port", path, cfg.Addr)
	}
	return cfg, nil
}
