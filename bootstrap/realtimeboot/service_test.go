package realtimeboot_test

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/bpcoder16/baize/bootstrap"
	"github.com/bpcoder16/baize/bootstrap/realtimeboot"
	"github.com/bpcoder16/baize/service/realtime"
	"github.com/bpcoder16/pixiu/infra/apprun"
	"github.com/bpcoder16/pixiu/infra/websocketx"
	"github.com/gorilla/websocket"
)

func newServer() (*realtime.Server, error) {
	return realtime.NewServer(realtime.Config{
		Authenticate: func(context.Context, *http.Request, string) (realtime.ClientInfo, error) {
			return realtime.ClientInfo{}, nil
		},
		RegisterHandlers: func(*realtime.Router) error { return nil },
	})
}

func writeConfig(t *testing.T, dir, filename, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestDisabled(t *testing.T) {
	for _, rule := range []string{"realtime", "realtime:app"} {
		dir := t.TempDir()
		writeConfig(t, dir, "app.yaml", "disabledServices: ['"+rule+"']\n")
		plan := bootstrap.Plan{Services: []bootstrap.Service{realtimeboot.Service("app", nil)}}
		err := bootstrap.Run(t.Context(), filepath.Join(dir, "app.yaml"), plan)
		if !errors.Is(err, apprun.ErrNoServices) {
			t.Fatalf("禁用 %s 时得到 %v", rule, err)
		}
	}
}

func TestBuildValidation(t *testing.T) {
	dir := t.TempDir()
	decl := realtimeboot.Service("app", func() (*realtime.Server, error) {
		t.Fatal("无效配置执行了工厂")
		return nil, nil
	})
	if _, err := decl.Build(t.Context(), dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, body := range []string{
		"path: /ws/app",
		"addr: ':0'\npath: /health",
		"addr: ':0'\npath: /ready",
		"addr: ':0'\npath: ws",
		"addr: ':0'\npath: /x/../a",
		"addr: ':0'\npath: /ws\nunknown: true",
		"addr: ':0'\npath: /ws\ntrustedProxies: []\nunknown: null",
		"addr: ':0'\npath: /ws\nunknown: []",
		// 长 s 与普通 s 在 EqualFold 下相同，但不能让两个键按 map 遍历顺序覆盖彼此。
		"addr: ':0'\npath: /ws\ntrustedProxies: []\ntru\u017ftedProxies: ['127.0.0.1']",
		"addr: ':0'\npath: /ws\nmaxHeaderBytes: -1",
	} {
		writeConfig(t, dir, "realtime.app.yaml", body)
		if _, err := decl.Build(t.Context(), dir); err == nil {
			t.Fatalf("接受了配置 %q", body)
		}
	}
	writeConfig(t, dir, "realtime.app.yaml", "addr: ':0'\npath: /ws/app")
	for _, service := range []bootstrap.Service{
		realtimeboot.Service("../x", newServer),
		realtimeboot.Service("app", nil),
		realtimeboot.Service("app", func() (*realtime.Server, error) { return nil, nil }),
	} {
		if _, err := service.Build(t.Context(), dir); err == nil {
			t.Fatalf("接受了无效声明 %s", service.Name)
		}
	}
}

func TestInvalidTrustedProxies(t *testing.T) {
	dir := t.TempDir()
	for _, field := range []string{
		"trustedProxies: '   '", "trustedProxies: ['']", "trustedProxies: [null]",
		"trustedProxies: [123]", "trustedProxies: {}", "trustedProxies: ['127.0.0.1/33']",
	} {
		t.Run(field, func(t *testing.T) {
			decl := realtimeboot.Service("app", func() (*realtime.Server, error) {
				t.Fatal("无效的 trustedProxies 不应执行工厂")
				return nil, nil
			})
			writeConfig(t, dir, "realtime.app.yaml", "addr: ':0'\npath: /ws\n"+field+"\n")
			_, healthErr := decl.HealthAddr(dir)
			_, buildErr := decl.Build(t.Context(), dir)
			for _, err := range []error{healthErr, buildErr} {
				if err == nil || !strings.Contains(err.Error(), "trustedProxies") || !strings.Contains(err.Error(), "realtime.app.yaml") {
					t.Errorf("配置 %q 应返回包含字段名和文件名的错误，得到 %v", field, err)
				}
			}
		})
	}
}

func TestListenFailureAndEarlyStop(t *testing.T) {
	listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
	if listenErr != nil {
		t.Fatal(listenErr)
	}
	defer listener.Close()
	for _, early := range []bool{false, true} {
		dir := t.TempDir()
		name := uuid.New().String()
		writeConfig(t, dir, "realtime."+name+".yaml", "addr: '"+listener.Addr().String()+"'\npath: /ws/app")
		s, buildErr := realtimeboot.Service(name, newServer).Build(t.Context(), dir)
		if buildErr != nil {
			t.Fatal(buildErr)
		}
		t.Cleanup(s.Cancel)
		if realtime.Named(name).Ready() {
			t.Fatal("Build 提前就绪")
		}
		if early {
			if err := s.Stop(); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() { done <- s.Run() }()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		select {
		case err := <-done:
			if early != (err == nil) {
				t.Fatalf("提前停收 %v, Run 返回 %v", early, err)
			}
		case <-ctx.Done():
			t.Fatal("Run 未退出")
		}
		if err := s.Stop(); err != nil {
			t.Fatal(err)
		}
		if err := s.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		cancel()
	}
}

func reserveAddr(t *testing.T) string {
	t.Helper()
	reserve, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := reserve.Addr().String()
	if closeErr := reserve.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	return addr
}

func dialApp(t *testing.T, ctx context.Context, addr string, header http.Header) *websocket.Conn {
	t.Helper()
	dialer := websocket.Dialer{Subprotocols: []string{realtime.SubprotocolJSON}}
	for {
		c, _, err := dialer.DialContext(ctx, "ws://"+addr+"/ws/app", header)
		if err == nil {
			return c
		}
		if ctx.Err() != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestTrustedProxies(t *testing.T) {
	for _, tc := range []struct {
		name, config, wantIP string
		transport            []string
	}{
		{"default", "", "127.0.0.1", nil},
		{"inherit", "", "192.0.2.42", []string{"127.0.0.1"}},
		{"empty", "trustedProxies: []", "127.0.0.1", []string{"127.0.0.1"}},
		{"replace", "trustedProxies: ['10.0.0.0/8']", "127.0.0.1", []string{"127.0.0.1"}},
		{"trusted", "trustedProxies: ['127.0.0.1/32']", "192.0.2.42", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			name := uuid.New().String()
			addr := reserveAddr(t)
			writeConfig(t, dir, "realtime."+name+".yaml", "addr: '"+addr+"'\npath: /ws/app\n"+tc.config)
			s, err := realtimeboot.Service(name, func() (*realtime.Server, error) {
				return realtime.NewServer(realtime.Config{
					Transport: websocketx.Config{TrustedProxies: tc.transport},
					Authenticate: func(_ context.Context, _ *http.Request, clientIP string) (realtime.ClientInfo, error) {
						if clientIP != tc.wantIP {
							t.Errorf("Authenticate 收到 %q，期望 %q", clientIP, tc.wantIP)
						}
						return realtime.ClientInfo{}, nil
					},
					RegisterHandlers: func(*realtime.Router) error { return nil },
				})
			}).Build(t.Context(), dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Cancel)
			go s.Run()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			c := dialApp(t, ctx, addr, http.Header{"X-Forwarded-For": {"192.0.2.42"}})
			defer c.Close()
		})
	}
}

func TestTrustedProxiesOnNamedServer(t *testing.T) {
	const wantIP = "192.0.2.42"
	dir := t.TempDir()
	name := uuid.New().String()
	const base = "addr: '127.0.0.1:0'\npath: /ws/app\n"
	writeConfig(t, dir, "realtime."+name+".yaml", base+"trustedProxies: ['127.0.0.1']")
	opened := make(chan *realtime.Session, 1)
	rechecked := make(chan string, 1)
	s, err := realtimeboot.Service(name, func() (*realtime.Server, error) {
		return realtime.NewServer(realtime.Config{
			Transport: websocketx.Config{RevalidateInterval: 5 * time.Millisecond},
			Authenticate: func(_ context.Context, r *http.Request, clientIP string) (realtime.ClientInfo, error) {
				if clientIP != wantIP {
					t.Errorf("直接挂载时 Authenticate 收到 %q，期望 %q", clientIP, wantIP)
				}
				// 认证完成后不能再按请求中的地址和转发头重新解析。
				r.RemoteAddr = "192.0.2.77:8080"
				r.Header.Set("X-Forwarded-For", "192.0.2.99")
				return realtime.ClientInfo{}, nil
			},
			RegisterHandlers: func(*realtime.Router) error { return nil },
			Revalidate: func(_ context.Context, info realtime.ClientInfo) error {
				select {
				case rechecked <- info.ClientIP():
				default:
				}
				return nil
			},
			OnOpen: func(_ context.Context, session *realtime.Session) error {
				opened <- session
				return nil
			},
		})
	}).Build(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Cancel)
	server := realtime.Named(name)

	// 工厂误用已登记实例时，第二次登记失败不能覆盖原实例的代理列表。
	alias := name + "-alias"
	writeConfig(t, dir, "realtime."+alias+".yaml", base+"trustedProxies: []")
	duplicate := realtimeboot.Service(alias, func() (*realtime.Server, error) {
		return server, nil
	})
	if _, err := duplicate.Build(t.Context(), dir); err == nil {
		t.Fatal("同一 Server 被重复登记")
	}

	// 直接挂载命名 Server，验证代理规则已在初始化阶段写入底层 Endpoint。
	go s.Run()
	direct := httptest.NewServer(server)
	defer direct.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c := dialApp(t, ctx, direct.Listener.Addr().String(), http.Header{"X-Forwarded-For": {wantIP}})
	defer c.Close()
	select {
	case session := <-opened:
		if got := session.Info().ClientIP(); got != session.ClientIP() {
			t.Errorf("直接挂载时 Info().ClientIP() = %q, Session.ClientIP() = %q", got, session.ClientIP())
		}
		if got := session.ClientIP(); got != wantIP {
			t.Errorf("ClientIP() = %q, want %q", got, wantIP)
		}
		if got, want := session.RemoteAddr(), c.LocalAddr().String(); got != want {
			t.Errorf("RemoteAddr() = %q, want %q", got, want)
		}
	case <-ctx.Done():
		t.Fatal("未收到 OnOpen 回调")
	}
	select {
	case got := <-rechecked:
		if got != wantIP {
			t.Errorf("Revalidate 收到 %q，期望 %q", got, wantIP)
		}
	case <-ctx.Done():
		t.Fatal("未收到 Revalidate 回调")
	}
}

func TestDrainInFlightHandler(t *testing.T) {
	entered := make(chan context.Context, 1)
	dir := t.TempDir()
	name := uuid.New().String()
	addr := reserveAddr(t)
	t.Chdir(dir)
	writeConfig(t, dir, "realtime."+name+".yaml", "addr: '"+addr+"'\npath: /ws/app")
	s, err := realtimeboot.Service(name, func() (*realtime.Server, error) {
		return realtime.NewServer(realtime.Config{
			Authenticate: func(context.Context, *http.Request, string) (realtime.ClientInfo, error) {
				return realtime.ClientInfo{}, nil
			},
			RegisterHandlers: func(r *realtime.Router) error {
				return r.Handle("test", "block", func(ctx context.Context, _ *realtime.Session, _ *realtime.Message) error {
					entered <- ctx
					<-ctx.Done()
					return ctx.Err()
				})
			},
		})
	}).Build(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Cancel)
	runDone := make(chan error, 1)
	go func() { runDone <- s.Run() }()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c := dialApp(t, ctx, addr, nil)
	defer c.Close()
	checkStatus := func(path string, want int) {
		t.Helper()
		resp, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
	}
	checkStatus("/ready/ws", http.StatusNotFound)
	checkStatus("/health", http.StatusOK)
	checkStatus("/ready", http.StatusNoContent)
	markerDir := filepath.Join(dir, "status", filepath.Base(os.Args[0]))
	if err := os.MkdirAll(markerDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, markerDir, "drain", "drain")
	checkStatus("/health", http.StatusOK)
	checkStatus("/ready", http.StatusServiceUnavailable)
	if err := os.Remove(filepath.Join(markerDir, "drain")); err != nil {
		t.Fatal(err)
	}
	checkStatus("/ready", http.StatusNoContent)
	if writeErr := c.WriteMessage(websocket.TextMessage, []byte(`{"kind":1,"requestId":"r","scene":"test","action":"block","data":{}}`)); writeErr != nil {
		t.Fatal(writeErr)
	}
	var handlerCtx context.Context
	select {
	case handlerCtx = <-entered:
	case <-ctx.Done():
		t.Fatal("Handler 未进入")
	}
	// 在途处理器使 HTTP 监听继续运行，可单独观察 Realtime 停收后的探针。
	if err := realtime.Named(name).Stop(); err != nil {
		t.Fatal(err)
	}
	checkStatus("/health", http.StatusServiceUnavailable)
	checkStatus("/ready", http.StatusServiceUnavailable)
	if stopErr := s.Stop(); stopErr != nil {
		t.Fatal(stopErr)
	}
	expired, endWait := context.WithCancel(ctx)
	endWait()
	if waitErr := s.Wait(expired); !errors.Is(waitErr, context.Canceled) || handlerCtx.Err() != nil {
		t.Fatalf("等待在途 Handler 时 Wait=%v, Handler=%v", waitErr, handlerCtx.Err())
	}
	s.Cancel()
	// Handler 报告被取消，排空结果应保留该回调失败。
	if waitErr := s.Wait(ctx); !errors.Is(waitErr, websocketx.ErrDrainFailed) {
		t.Fatal(waitErr)
	}
	select {
	case runErr := <-runDone:
		if !errors.Is(runErr, websocketx.ErrDrainFailed) {
			t.Fatal(runErr)
		}
	case <-ctx.Done():
		t.Fatal("取消后未排空")
	}
}
