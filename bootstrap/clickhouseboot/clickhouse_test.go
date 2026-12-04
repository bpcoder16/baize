package clickhouseboot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/bpcoder16/pixiu/infra/clickhousex"
	"github.com/bpcoder16/pixiu/infra/configx"
	"github.com/bpcoder16/pixiu/lifecycle"
)

func TestInstancesValidateBeforeConnecting(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"events": "{}", "archive": "nodes: [{host: node, protocol: http}]"} {
		if err := os.WriteFile(filepath.Join(dir, "clickhouse."+name+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var stack lifecycle.Stack
	defer stack.Close()
	err := Instances("events", "archive").Init(dir, &stack)
	if err == nil || !strings.Contains(err.Error(), "clickhouse.archive.yaml") || !strings.Contains(err.Error(), "protocol") {
		t.Fatalf("应在建连前指出节点地址上误填的协议: %v", err)
	}
}

func TestFileConfig(t *testing.T) {
	cfg, parseErr := configx.Parse[fileConfig](filepath.Join("..", "..", "conf.example", "clickhouse.default.yaml"))
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	if len(cfg.Nodes) != 1 || cfg.Nodes[0].Host != "127.0.0.1" || cfg.Nodes[0].Port != 9000 {
		t.Fatalf("示例节点配置不符: %+v", cfg.Nodes)
	}
	for _, tt := range []struct {
		name string
		want clickhouse.Protocol
	}{
		{"", clickhouse.Native},
		{"native", clickhouse.Native},
		{"http", clickhouse.HTTP},
	} {
		cfg.Protocol = tt.name
		cfg.TLS = tt.want == clickhouse.HTTP
		got, err := cfg.clientConfig("analytics")
		if err != nil {
			t.Fatal(err)
		}
		if got.Name != "analytics" || got.Protocol != tt.want || got.Database != "default" || got.Username != "default" ||
			got.Pool.MaxOpenConns != 100 || got.InitTimeout != 10*time.Second ||
			got.DialTimeout != 3*time.Second || got.ReadTimeout != 30*time.Second || got.Settings["session_timezone"] != "UTC" {
			t.Fatal("共享连接参数不符")
		}
		if got.ConnOpenStrategy != clickhousex.ConnOpenRoundRobin || got.Compression == nil ||
			got.Compression.Method != clickhouse.CompressionLZ4 || got.Compression.Level != 0 {
			t.Fatalf("示例建连策略或压缩配置不符: %q, %+v", got.ConnOpenStrategy, got.Compression)
		}
		if (got.TLS != nil) != cfg.TLS || (got.TLS != nil && (got.TLS.InsecureSkipVerify || got.TLS.ServerName != "")) {
			t.Fatal("TLS 应使用各节点地址校验证书")
		}
	}
	cfg.Protocol = "htp"
	if _, err := cfg.clientConfig("analytics"); err == nil {
		t.Fatal("应拒绝未知协议")
	}
}

func parseConfig(t *testing.T, body string) (*fileConfig, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "clickhouse.default.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return configx.Parse[fileConfig](path)
}

func TestRejectLegacyKeys(t *testing.T) {
	for key, value := range map[string]string{"master": "{host: primary}", "slaves": "[]"} {
		_, err := parseConfig(t, "nodes: [{host: node}]\n"+key+": "+value)
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("应在解码时拒绝 %s: %v", key, err)
		}
	}
}

func TestNodeOptions(t *testing.T) {
	const body = "nodes: [{host: first}, {host: second, port: 9440}]\ndatabase: db\nusername: user\n"
	for _, strategy := range []clickhousex.ConnOpenStrategy{"", clickhousex.ConnOpenInOrder, clickhousex.ConnOpenRandom} {
		yaml := body
		if strategy != "" {
			yaml += "connOpenStrategy: " + string(strategy)
		}
		cfg, err := parseConfig(t, yaml)
		if err != nil {
			t.Fatal(err)
		}
		got, err := cfg.clientConfig("analytics")
		if err != nil || got.ConnOpenStrategy != strategy || got.Compression != nil || !got.LogSQL {
			t.Fatalf("策略 %q 或默认参数有误: %q, %+v, %v", strategy, got.ConnOpenStrategy, got.Compression, err)
		}
		if len(got.Nodes) != 2 || got.Nodes[0] != (clickhousex.Node{Host: "first"}) ||
			got.Nodes[1] != (clickhousex.Node{Host: "second", Port: 9440}) {
			t.Fatalf("节点顺序或端口有误: %+v", got.Nodes)
		}
	}
	cfg, err := parseConfig(t, body+"connOpenStrategy: unknown")
	if err != nil {
		t.Fatal(err)
	}
	if err := open("", "analytics", cfg); err == nil || !strings.Contains(err.Error(), "strategy") {
		t.Fatalf("应拒绝未知建连策略: %v", err)
	}
}

func TestCompression(t *testing.T) {
	for _, tt := range []struct {
		protocol, compression string
		want                  clickhouse.Compression
	}{
		{"native", "method: none", clickhouse.Compression{Method: clickhouse.CompressionNone}},
		{"native", "method: lz4hc, level: 9", clickhouse.Compression{Method: clickhouse.CompressionLZ4HC, Level: 9}},
		{"native", "method: zstd", clickhouse.Compression{Method: clickhouse.CompressionZSTD}},
		{"http", "method: zstd, level: 3", clickhouse.Compression{Method: clickhouse.CompressionZSTD, Level: 3}},
		{"http", "method: gzip, level: -1", clickhouse.Compression{Method: clickhouse.CompressionGZIP, Level: -1}},
		{"http", "method: deflate, level: 6", clickhouse.Compression{Method: clickhouse.CompressionDeflate, Level: 6}},
		{"http", "method: br, level: 4", clickhouse.Compression{Method: clickhouse.CompressionBrotli, Level: 4}},
	} {
		cfg, err := parseConfig(t, "protocol: "+tt.protocol+"\ncompression: {"+tt.compression+"}")
		if err != nil {
			t.Fatal(err)
		}
		got, err := cfg.clientConfig("analytics")
		if err != nil || got.Compression == nil || *got.Compression != tt.want {
			t.Errorf("%s %s: got %+v, %v", tt.protocol, tt.compression, got.Compression, err)
		}
	}
}

func TestInvalidCompression(t *testing.T) {
	for _, body := range []string{
		"compression: {method: invalid}", "compression: {level: 1}",
		"compression: {method: gzip}", "protocol: http\ncompression: {method: lz4hc}",
		"compression: {method: lz4hc, level: 13}", "compression: {method: lz4, level: 1}",
		"protocol: http\ncompression: {method: gzip, level: 10}",
		"protocol: http\ncompression: {method: br, level: -1}",
	} {
		cfg, err := parseConfig(t, body)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.clientConfig("analytics"); err == nil || !strings.Contains(err.Error(), "compression") {
			t.Errorf("应拒绝 %q: %v", body, err)
		}
	}
}
