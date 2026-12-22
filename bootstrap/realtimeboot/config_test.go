package realtimeboot

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestReadConfigTrustedProxies(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "realtime.app.yaml")
	for _, tc := range []struct {
		field string
		want  []string
	}{
		{"", nil},
		{"trustedProxies:", nil},
		{"trustedProxies: null", nil},
		{"trustedProxies: ~", nil},
		{"TRUSTEDPROXIES: Null", nil},
		{"trustedProxies: ''", []string{}},
		{"trustedProxies: []", []string{}},
		{"trustedProxies: '10.0.0.0/8,127.0.0.1'", []string{"10.0.0.0/8", "127.0.0.1"}},
	} {
		if err := os.WriteFile(filename, []byte("addr: ':0'\npath: /ws\n"+tc.field+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig(filename)
		if err != nil {
			t.Fatalf("配置 %q 读取失败: %v", tc.field, err)
		}
		if (cfg.proxies == nil) != (tc.want == nil) || !slices.Equal(cfg.TrustedProxies, tc.want) {
			t.Errorf("配置 %q 得到 %#v，覆盖工厂配置 %v，期望 %#v", tc.field, cfg.TrustedProxies, cfg.proxies != nil, tc.want)
		}
	}
}
