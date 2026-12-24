package pprofboot

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/trace"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/bpcoder16/pixiu/infra/httpserver"
	"github.com/bpcoder16/pixiu/infra/pprofx"
)

func configDir(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pprof.yaml"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestDisabledPprof(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.yaml")
	body := "env: {appName: test, runMode: test, timeLocation: UTC}\nlog: {format: text}\ndisabledServices: [pprof]\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	plan := bootstrap.Plan{Services: []bootstrap.Service{Service()}}
	if err := bootstrap.Run(t.Context(), path, plan); !errors.Is(err, apprun.ErrNoServices) {
		t.Fatalf("禁用 pprof 且没有 pprof.yaml 时得到 %v", err)
	}
}

func TestConfig(t *testing.T) {
	decl := Service()
	if decl.Name != "pprof" || decl.HealthAddr != nil {
		t.Fatalf("未使用独立的诊断服务声明: %+v", decl)
	}
	if _, err := decl.Build(t.Context(), t.TempDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("配置文件缺失时得到 %v", err)
	}
	for _, dir := range []string{configDir(t, "{}"), "../../conf.example"} {
		addr, cfg, err := readConfig(dir)
		if err != nil || addr != "127.0.0.1:18880" || cfg != (pprofx.Config{}) {
			t.Fatalf("%s 默认配置 = %s %+v, %v", dir, addr, cfg, err)
		}
	}
	for _, tc := range []struct {
		key  string
		want pprofx.Config
	}{
		{"cpu: false", pprofx.Config{DisableCPU: true}},
		{"heap: false", pprofx.Config{DisableHeap: true}},
		{"allocs: false", pprofx.Config{DisableAllocs: true}},
		{"goroutine: false", pprofx.Config{DisableGoroutine: true}},
		{"trace: true", pprofx.Config{}},
		{"trace: false", pprofx.Config{DisableTrace: true}},
		{"mutex: true", pprofx.Config{EnableMutex: true}},
		{"block: true", pprofx.Config{EnableBlock: true}},
	} {
		addr, cfg, err := readConfig(configDir(t, "addr: '[::1]:6061'\n"+tc.key))
		if err != nil || addr != "[::1]:6061" || cfg != tc.want {
			t.Fatalf("%s 解析为 %s %+v, %v", tc.key, addr, cfg, err)
		}
	}
	for _, body := range []string{
		"addr: ':18880'", "addr: '0.0.0.0:18880'", "addr: '[::]:18880'", "addr: '192.0.2.1:18880'",
		"addr: 'localhost:18880'", "addr: '127.0.0.1:0'", "addr: '127.0.0.1:65536'", "addr: '[::1%eth0]:18880'",
		"addr: '127.0.0.1'", "trace: 'true'", "heap: 1", "unknown: false",
	} {
		if _, err := decl.Build(t.Context(), configDir(t, body)); err == nil || !strings.Contains(err.Error(), "pprof.yaml") {
			t.Errorf("%q 应返回含配置路径的错误，得到 %v", body, err)
		}
	}
}

func TestStopBeforeRunAndListenError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	dir := configDir(t, "addr: "+ln.Addr().String()+"\nmutex: true\n")
	previous := runtime.SetMutexProfileFraction(29)
	defer runtime.SetMutexProfileFraction(previous)
	for _, stopFirst := range []bool{false, true} {
		s, err := Service().Build(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.SetMutexProfileFraction(-1) != 29 {
			t.Fatal("Build 改动进程采样率")
		}
		if stopFirst {
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
			if err := s.Run(); err != nil {
				t.Fatalf("提前停收后 Run 返回 %v", err)
			}
		} else {
			var opErr *net.OpError
			if err := s.Run(); !errors.As(err, &opErr) || opErr.Op != "listen" {
				t.Fatalf("端口占用时 Run 应返回监听错误，得到 %v", err)
			}
			if runtime.SetMutexProfileFraction(-1) != 29 {
				t.Fatal("监听失败后未恢复采样率")
			}
			if err := s.Run(); !errors.Is(err, httpserver.ErrStarted) {
				t.Fatalf("监听失败后重复 Run = %v，期望 ErrStarted", err)
			}
			if runtime.SetMutexProfileFraction(-1) != 29 {
				t.Fatal("重复 Run 改动了采样率")
			}
		}
		s.Cancel()
		if err := s.Wait(t.Context()); err != nil || runtime.SetMutexProfileFraction(-1) != 29 {
			t.Fatalf("退出未正常回收: %v", err)
		}
	}
}

func testServer(t *testing.T) *httpserver.Server {
	t.Helper()
	server, err := httpserver.New(httpserver.Config{Addr: "127.0.0.1:0"}, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	return server
}

func TestLateRunSkipsSampling(t *testing.T) {
	for _, mode := range []string{"Stop", "Cancel"} {
		t.Run(mode, func(t *testing.T) {
			s := newService(testServer(t), func() func() {
				t.Error("停收后不应启动采样")
				return func() {}
			})
			if mode == "Cancel" {
				s.Cancel()
			} else if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			if err := s.Wait(ctx); err != nil {
				t.Fatal(err)
			}
			if err := s.Run(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCancelDuringSamplingStart(t *testing.T) {
	server := testServer(t)
	starting, resume := make(chan struct{}), make(chan struct{})
	cleaning, finish := make(chan struct{}), make(chan struct{})
	releaseStart := sync.OnceFunc(func() { close(resume) })
	releaseCleanup := sync.OnceFunc(func() { close(finish) })
	defer releaseStart()
	defer releaseCleanup()
	s := newService(server, func() func() {
		close(starting)
		<-resume
		return func() {
			close(cleaning)
			<-finish
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ran := make(chan error, 1)
	go func() { ran <- s.Run() }()
	select {
	case <-starting:
	case <-ctx.Done():
		t.Fatal("未进入采样初始化")
	}
	if err := s.Run(); !errors.Is(err, httpserver.ErrStarted) {
		t.Fatalf("重复 Run = %v，期望 ErrStarted", err)
	}

	stopped := make(chan error, 2)
	go func() { stopped <- s.Stop() }()
	go func() {
		s.Cancel()
		stopped <- nil
	}()
	for range 2 {
		select {
		case err := <-stopped:
			if err != nil {
				t.Fatal(err)
			}
		case <-ctx.Done():
			t.Fatal("Stop 或 Cancel 被采样初始化阻塞")
		}
	}
	// HTTP 已关闭，只有采样初始化和清理仍在进行。已取消的 ctx 可直接探测 Wait 是否提前成功。
	if err := server.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	probe, stop := context.WithCancel(ctx)
	stop()
	if err := s.Wait(probe); !errors.Is(err, context.Canceled) {
		t.Errorf("采样初始化未结束时 Wait = %v", err)
	}
	releaseStart()
	select {
	case <-cleaning:
	case <-ctx.Done():
		t.Fatal("停收后未清理采样")
	}
	if err := s.Wait(probe); !errors.Is(err, context.Canceled) {
		t.Errorf("采样清理未结束时 Wait = %v", err)
	}
	releaseCleanup()
	if err := s.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Wait(probe); err != nil {
		t.Fatalf("已完成的 Wait 应返回稳定结果: %v", err)
	}
	select {
	case err := <-ran:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("清理后 Run 未返回")
	}
}

func TestService(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	defer ln.Close()
	// 省略 trace 时应开放端点，直到真正请求采集时才启动跟踪。
	dir := configDir(t, "addr: "+addr+"\nheap: false\nmutex: true\n")
	s, err := Service().Build(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	previous := runtime.SetMutexProfileFraction(31)
	defer runtime.SetMutexProfileFraction(previous)
	done := make(chan error, 1)
	go func() { done <- s.Run() }()
	defer s.Cancel()
	base := "http://" + addr + "/debug/pprof/"
	client := &http.Client{Timeout: 6 * time.Second}
	deadline := time.Now().Add(3 * time.Second)
	for {
		resp, err := client.Get(base)
		if err == nil {
			b, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil || resp.StatusCode != 200 || !strings.Contains(string(b), "/trace") || strings.Contains(string(b), "/heap") {
				t.Fatalf("索引响应 %d %q, %v", resp.StatusCode, b, readErr)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("诊断服务未就绪: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if runtime.SetMutexProfileFraction(-1) != 10 || trace.IsEnabled() {
		t.Fatal("运行期未按配置开启锁采样或提前开启了跟踪")
	}
	t.Run("CPUProfile", func(t *testing.T) {
		// 1 秒采样另有 3 秒写入余量。正常读取时应在 4 秒写入期限前收到完整样本。
		reader := &http.Client{Timeout: 3 * time.Second}
		resp, err := reader.Get(base + "profile?seconds=1")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/octet-stream" {
			t.Fatalf("CPU 采集响应 = %s %v", resp.Status, resp.Header)
		}
		z, err := gzip.NewReader(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		defer z.Close()
		if n, err := io.Copy(io.Discard, z); err != nil || n == 0 {
			t.Fatalf("无效的 CPU 样本，长度 %d，错误 %v", n, err)
		}
	})
	t.Run("SlowTraceReader", func(t *testing.T) {
		conn, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if err := conn.(*net.TCPConn).SetReadBuffer(4096); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(conn, "GET /debug/pprof/trace HTTP/1.1\r\nHost: "+addr+"\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		waitTraceStart(t)
		// 客户端保持连接但不读响应。写满 TCP 缓冲区，验证跟踪不会占用整个服务的 45 秒写入预算。
		message := strings.Repeat("x", 1024)
		for range 4096 {
			trace.Log(t.Context(), "slow-reader", message)
		}
		deadline := time.Now().Add(4 * time.Second)
		for {
			resp, err := client.Get(base + "goroutine?debug=2")
			if err != nil {
				t.Fatal(err)
			}
			b, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil {
				t.Fatal(readErr)
			}
			if resp.StatusCode == http.StatusOK && strings.Contains(string(b), "TestService") {
				break
			}
			if resp.StatusCode != http.StatusTooManyRequests || time.Now().After(deadline) {
				t.Fatalf("慢读跟踪后未取得协程堆栈: %s", resp.Status)
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		resp, err := client.Get(base + "trace?seconds=5")
		if err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	waitTraceStart(t)
	if err := s.Stop(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := s.Wait(ctx); err != nil {
		t.Fatalf("停机未及时中断采集: %v", err)
	}
	if trace.IsEnabled() || runtime.SetMutexProfileFraction(-1) != 31 {
		t.Fatal("Wait 成功后未恢复采样设置")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("退出清理失败: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("Run 未返回")
	}
	<-requestDone
}

func waitTraceStart(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !trace.IsEnabled() {
		if time.Now().After(deadline) {
			t.Fatal("未启动跟踪")
		}
		time.Sleep(time.Millisecond)
	}
}
