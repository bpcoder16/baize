// Package clickhouseboot 按实例名装配 ClickHouse 多节点连接池。
// 将 clickhouseboot.Instances("default") 加入 bootstrap.Plan.Resources，
// 在入口配置同目录提供 clickhouse.default.yaml，业务通过 clickhousex.Named("default") 借用客户端。
package clickhouseboot

import (
	"crypto/tls"
	"fmt"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/pixiu/infra/clickhousex"
)

// Instances 声明由白泽在启动时创建、退出时统一关闭的 ClickHouse 实例。
func Instances(names ...string) bootstrap.Resource {
	return bootstrap.NamedInstances(constant.ResourceClickHouse, names, open, clickhousex.CloseAll)
}

func open(_, name string, cfg *fileConfig) error {
	clientCfg, err := cfg.clientConfig(name)
	if err != nil {
		return err
	}
	_, err = clickhousex.NewNamed(clientCfg)
	return err
}

type fileConfig struct {
	Nodes            []clickhousex.Node           `mapstructure:"nodes"`
	ConnOpenStrategy clickhousex.ConnOpenStrategy `mapstructure:"connOpenStrategy"`
	Compression      *compressionConfig           `mapstructure:"compression"`
	Database         string                       `mapstructure:"database"`
	Username         string                       `mapstructure:"username"`
	Password         string                       `mapstructure:"password"`
	Protocol         string                       `mapstructure:"protocol"`
	TLS              bool                         `mapstructure:"tls"`
	Settings         clickhouse.Settings          `mapstructure:"settings"`
	InitTimeout      time.Duration                `mapstructure:"initTimeout"`
	DialTimeout      time.Duration                `mapstructure:"dialTimeout"`
	ReadTimeout      time.Duration                `mapstructure:"readTimeout"`
	Pool             clickhousex.Pool             `mapstructure:"pool"`
	SlowThreshold    time.Duration                `mapstructure:"slowThreshold"`
	LogSQL           *bool                        `mapstructure:"logSQL"`
	InterpolateSQL   bool                         `mapstructure:"interpolateSQL"`
}

type compressionConfig struct {
	Method string `mapstructure:"method"`
	Level  int    `mapstructure:"level"`
}

func (cfg *compressionConfig) options(protocol clickhouse.Protocol) (*clickhouse.Compression, error) {
	if cfg == nil {
		return nil, nil
	}
	// 驱动对部分不支持的组合会静默忽略压缩，启动时提前指出配置错误。
	var method clickhouse.CompressionMethod
	minLevel, maxLevel := 0, 0
	switch cfg.Method {
	case "none":
		method = clickhouse.CompressionNone
	case "lz4":
		method = clickhouse.CompressionLZ4
	case "zstd":
		method = clickhouse.CompressionZSTD
		maxLevel = 22
	case "lz4hc":
		if protocol != clickhouse.Native {
			return nil, fmt.Errorf("ClickHouse compression %q requires native protocol", cfg.Method)
		}
		method, maxLevel = clickhouse.CompressionLZ4HC, 12
	case "gzip", "deflate", "br":
		if protocol != clickhouse.HTTP {
			return nil, fmt.Errorf("ClickHouse compression %q requires http protocol", cfg.Method)
		}
		switch cfg.Method {
		case "gzip":
			method, minLevel, maxLevel = clickhouse.CompressionGZIP, -2, 9
		case "deflate":
			method, minLevel, maxLevel = clickhouse.CompressionDeflate, -2, 9
		case "br":
			method, maxLevel = clickhouse.CompressionBrotli, 11
		}
	default:
		return nil, fmt.Errorf("invalid ClickHouse compression method %q", cfg.Method)
	}
	if cfg.Level < minLevel || cfg.Level > maxLevel {
		return nil, fmt.Errorf("invalid ClickHouse compression level %d for %s (expected %d..%d)", cfg.Level, cfg.Method, minLevel, maxLevel)
	}
	return &clickhouse.Compression{Method: method, Level: cfg.Level}, nil
}

func (cfg *fileConfig) clientConfig(name string) (clickhousex.Config, error) {
	var protocol clickhouse.Protocol
	switch cfg.Protocol {
	case "", "native":
		protocol = clickhouse.Native
	case "http":
		protocol = clickhouse.HTTP
	default:
		return clickhousex.Config{}, fmt.Errorf("invalid ClickHouse protocol %q (expected native or http)", cfg.Protocol)
	}
	compression, err := cfg.Compression.options(protocol)
	if err != nil {
		return clickhousex.Config{}, err
	}
	var tlsConfig *tls.Config
	if cfg.TLS {
		// 由驱动使用实际连接的节点地址校验证书。
		tlsConfig = &tls.Config{}
	}
	return clickhousex.Config{
		Name:             name,
		Nodes:            cfg.Nodes,
		ConnOpenStrategy: cfg.ConnOpenStrategy,
		Compression:      compression,
		InitTimeout:      cfg.InitTimeout,
		Database:         cfg.Database,
		Username:         cfg.Username,
		Password:         cfg.Password,
		Protocol:         protocol,
		TLS:              tlsConfig,
		DialTimeout:      cfg.DialTimeout,
		ReadTimeout:      cfg.ReadTimeout,
		Settings:         cfg.Settings,
		Pool:             cfg.Pool,
		SlowThreshold:    cfg.SlowThreshold,
		LogSQL:           cfg.LogSQL == nil || *cfg.LogSQL,
		InterpolateSQL:   cfg.InterpolateSQL,
	}, nil
}
