package bootstrap_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/baize/bootstrap/realtimeboot"
	"github.com/bpcoder16/baize/service/realtime"
)

func TestExampleHealthAddresses(t *testing.T) {
	for _, tc := range []struct {
		service bootstrap.Service
		want    string
	}{
		{httpboot.Gin(nil), "127.0.0.1:8880"},
		{realtimeboot.Service("app", nil), "127.0.0.1:8881"},
	} {
		addr, err := tc.service.HealthAddr("../conf.example")
		if err != nil || addr != tc.want {
			t.Errorf("%s 示例监听地址 = %q, %v，期望 %q", tc.service.Name, addr, err, tc.want)
		}
	}
}

func TestHealthTargetsCLI(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	factory := func() (*realtime.Server, error) {
		t.Fatal("探针发现不应构造服务")
		return nil, nil
	}
	plan := bootstrap.Plan{Services: []bootstrap.Service{
		httpboot.Gin(nil), realtimeboot.Service("app", factory),
		realtimeboot.Service("chat", factory), realtimeboot.Service("off", factory),
	}}
	write("gin.yaml", "requireLogID: true\n")
	write("http.yaml", "{}\n")
	write("realtime.app.yaml", "addr: '[::]:8881'\npath: /app\n")
	write("realtime.chat.yaml", "addr: '10.0.0.5:8882'\npath: /chat\n")
	write("realtime.stale.yaml", "invalid: true\n")
	write("app.yaml", "disabledServices: ['realtime:off']\n")
	args, stdout := os.Args, os.Stdout
	t.Cleanup(func() { os.Args, os.Stdout = args, stdout })
	os.Args = []string{"demo", "--health-targets", "--conf", filepath.Join(dir, "app.yaml")}
	check := func(code int, want string) {
		t.Helper()
		f, err := os.CreateTemp(dir, "output")
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = f
		got := bootstrap.RunCLI(plan)
		os.Stdout = stdout
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(f.Name())
		if err != nil || code != got || string(b) != want {
			t.Fatalf("exit=%d output=%q read=%v, want %d %q", got, b, err, code, want)
		}
	}
	check(0, "http\thttp://127.0.0.1:8880/health\nrealtime:app\thttp://[::1]:8881/health\nrealtime:chat\thttp://10.0.0.5:8882/health\n")
	write("realtime.chat.yaml", "addr: '127.0.0.1:8880'\npath: /chat\n")
	check(1, "")
	write("realtime.chat.yaml", "addr: ':8882'\npath: /chat\ndrainProbes: true\n")
	check(1, "")
	write("app.yaml", "disabledServices: [realtime]\n")
	write("http.yaml", "addr: '0.0.0.0:9000'\n")
	check(0, "http\thttp://127.0.0.1:9000/health\n")
	write("gin.yaml", "drainProbes: true\n")
	check(1, "")
	write("app.yaml", "disabledServices: [http, realtime]\n")
	check(1, "")
}

func TestRunCLIExitCodes(t *testing.T) {
	originalArgs := os.Args
	t.Cleanup(func() { os.Args = originalArgs })
	missing := filepath.Join(t.TempDir(), "missing.yaml")

	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"-h"}, 0},
		{[]string{"--conf", missing}, 1},
		{[]string{"-c", missing}, 1},
		{[]string{"-unknown"}, 2},
	} {
		os.Args = append([]string{"demo"}, tc.args...)
		if got := bootstrap.RunCLI(bootstrap.Plan{}); got != tc.want {
			t.Errorf("RunCLI(%v) = %d, want %d", tc.args, got, tc.want)
		}
	}
}
