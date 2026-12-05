package bootstrap

import (
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/baize/appconfig"
)

func TestPrepareLogConfig(t *testing.T) {
	cfg := appconfig.LogConfig{Format: "json"}
	got, err := prepareLogConfig(cfg, "cards")
	if err != nil || got.Rotate.Every != time.Hour || got.Rotate.MaxFiles != 48 || cfg.Rotate != (appconfig.LogRotateConfig{}) {
		t.Fatalf("default rotation: %+v, %v", got.Rotate, err)
	}
	for _, tc := range []struct {
		cfg   appconfig.LogConfig
		field string
	}{
		{appconfig.LogConfig{}, "log.format"},
		{appconfig.LogConfig{Format: "text", Rotate: appconfig.LogRotateConfig{MaxFiles: 2}}, "log.rotate.maxFiles"},
		{appconfig.LogConfig{Format: "json", Names: []string{"http", "http"}}, "log.names"},
		{appconfig.LogConfig{Format: "json", Names: []string{""}}, "duplicate log file \"info.log\""},
		{appconfig.LogConfig{Format: "json", Names: []string{"http.info", "http.info"}}, "duplicate log file \"http.info.info.log\""},
		{appconfig.LogConfig{Format: "json", Names: []string{"a/b"}}, "log.names"},
	} {
		if _, configErr := prepareLogConfig(tc.cfg, "cards"); configErr == nil || !strings.Contains(configErr.Error(), tc.field) {
			t.Errorf("%s: got %v", tc.field, configErr)
		}
	}
	cfg.Names = []string{"info", "http", "http.info", "http.debug", "http.wf"}
	if _, err := prepareLogConfig(cfg, "cards"); err != nil {
		t.Fatalf("不同 Logger 可包含分流后缀: %v", err)
	}
}
