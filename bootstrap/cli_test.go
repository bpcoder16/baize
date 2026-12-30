package bootstrap_test

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/baize/bootstrap/realtimeboot"
	"github.com/bpcoder16/baize/service/realtime"
	"github.com/bpcoder16/pixiu/lifecycle"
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
	originalArgs, originalStderr := os.Args, os.Stderr
	t.Cleanup(func() { os.Args, os.Stderr = originalArgs, originalStderr })
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.yaml")

	for _, tc := range []struct {
		args        []string
		want        int
		checkStderr bool
	}{
		{[]string{"-h"}, 0, false},
		{[]string{"--conf", missing}, 1, true},
		{[]string{"-c", missing}, 1, true},
		{[]string{"-unknown"}, 2, false},
	} {
		os.Args = append([]string{"demo"}, tc.args...)
		var stderr *os.File
		if tc.checkStderr {
			var err error
			stderr, err = os.CreateTemp(dir, "stderr")
			if err != nil {
				t.Fatal(err)
			}
			os.Stderr = stderr
		}
		got := bootstrap.RunCLI(bootstrap.Plan{})
		os.Stderr = originalStderr
		if got != tc.want {
			t.Errorf("RunCLI(%v) = %d, want %d", tc.args, got, tc.want)
		}
		if stderr != nil {
			if err := stderr.Close(); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(stderr.Name())
			if err != nil {
				t.Fatal(err)
			}
			if info.Size() == 0 {
				t.Errorf("RunCLI(%v) 未将配置错误写入 stderr", tc.args)
			}
		}
	}
}

func TestRunCLIResourceCloseTimeout(t *testing.T) {
	// RunCLI 初始化进程环境并接管信号，在子进程中单独捕获 stderr。
	if os.Getenv("BAIZE_CLI_CLOSE_TIMEOUT") == "" {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestRunCLIResourceCloseTimeout$")
		cmd.Env = append(os.Environ(), "BAIZE_CLI_CLOSE_TIMEOUT=1")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if out, err := cmd.Output(); err != nil {
			t.Fatalf("%v\n%s%s", err, out, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("资源回收超时后仍写入 stderr: %s", stderr.String())
		}
		return
	}

	t.Chdir(t.TempDir())
	const config = "env: {appName: test, runMode: debug, timeLocation: UTC, localIP: 127.0.0.1}\nlog: {format: text, hookStd: false}\nresourceCloseTimeout: 25ms\n"
	if err := os.WriteFile("app.yaml", []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	os.Args = []string{"demo", "-c", "app.yaml"}
	release := make(chan struct{})
	defer close(release)
	step := bootstrap.Resource{
		Name: "slow-close",
		Init: func(_ string, stack *lifecycle.Stack) error {
			return stack.Register(func() error {
				<-release
				return nil
			})
		},
	}
	if code := bootstrap.RunCLI(bootstrap.Plan{Resources: []bootstrap.Resource{step}}); code != 1 {
		t.Fatalf("资源回收超时后退出码 = %d，期望 1", code)
	}
}
