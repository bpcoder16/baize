package httpboot_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bpcoder16/baize/bootstrap/httpboot"
	"github.com/bpcoder16/baize/bootstrap/internal/httpobserve"
	"github.com/bpcoder16/pixiu/httpobs"
	"github.com/bpcoder16/pixiu/infra/env"
	"github.com/bpcoder16/pixiu/infra/ginx"
	"github.com/bpcoder16/pixiu/logit"
	"github.com/gin-gonic/gin"
	"github.com/swaggo/swag"
)

// 带标签的测试文件会启用文档断言，预期与运行模式无关。
var wantOpenAPI bool

func TestGin(t *testing.T) {
	// 每种模式独立初始化一次进程环境和 Swag 注册表。
	mode := os.Getenv("BAIZE_TEST_HTTP_MODE")
	if mode == "" {
		for _, mode := range []string{env.RunModeDebug, env.RunModeTest, env.RunModeRelease} {
			t.Run(mode, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGin$")
				cmd.Env = append(os.Environ(), "BAIZE_TEST_HTTP_MODE="+mode)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			})
		}
		return
	}
	dir := t.TempDir()
	if err := env.Init(env.Config{
		AppName:       "test",
		RunMode:       mode,
		TimeLocation:  "UTC",
		ConfigDirPath: dir,
		LocalIP:       "127.0.0.1",
	}); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var engine *gin.Engine
	calls := 0
	appModule := ginx.OpenAPIModule{Name: "app", Title: "App"}
	modules := []ginx.OpenAPIModule{appModule}
	decl := httpboot.Gin(func(r *gin.Engine) {
		calls++
		engine = r
		r.GET("/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	}, modules...)
	modules[0].Name = "changed"
	if decl.Name != "http" || calls != 0 {
		t.Fatalf("声明服务时名称 %q，注册路由 %d 次", decl.Name, calls)
	}
	if _, err := decl.Build(t.Context(), dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("缺少配置时得到 %v", err)
	}
	write("http.yaml", "addr: 127.0.0.1:0\n")
	write("gin.yaml", "unknown: true\n")
	if _, err := decl.Build(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "gin.yaml") {
		t.Fatalf("未知 Gin 配置字段得到 %v", err)
	}
	write("gin.yaml", "disableAccessLog: true\n")
	_, missingDocErr := httpboot.Gin(nil, appModule).Build(t.Context(), dir)
	if wantOpenAPI {
		if missingDocErr == nil || !strings.Contains(missingDocErr.Error(), appModule.Name) {
			t.Fatalf("缺少命名文档时得到 %v", missingDocErr)
		}
	} else if missingDocErr != nil {
		t.Fatalf("无标签构建在未登记文档时启动失败: %v", missingDocErr)
	}
	// 模拟其他包已经登记文档，两种构建使用相同的 Swag 注册表。
	swag.Register(appModule.Name, &swag.Spec{SwaggerTemplate: `{"swagger":"2.0","paths":{}}`})
	write("http.yaml", "readHeaderTimeout: -1s\n")
	if _, err := decl.Build(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "http.yaml") {
		t.Fatalf("无效的 HTTP 超时得到 %v", err)
	}
	write("http.yaml", "addr: 127.0.0.1:0\n")
	write("gin.yaml", "cors:\n  - pathPrefix: /probe\n    allowMethods: [GET]\n")
	if _, err := decl.Build(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "gin.yaml") || !strings.Contains(err.Error(), "allowOrigins") {
		t.Fatalf("跨域规则错误缺少配置位置: %v", err)
	}
	template, err := os.ReadFile("../../conf.example/gin.yaml")
	if err != nil {
		t.Fatal(err)
	}
	write("gin.yaml", string(template)+`
cors:
  - pathPrefix: /probe
    allowOrigins: ["https://web.example.com"]
    allowMethods: [GET]
    maxAge: 10m
`)
	service, buildErr := decl.Build(t.Context(), dir)
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	if service.Name != decl.Name {
		t.Fatalf("HTTP 服务名称 = %q，期望 %q", service.Name, decl.Name)
	}
	if calls != 1 || engine == nil || gin.Mode() != mode {
		t.Fatalf("注册次数 %d，Gin 模式 %s", calls, gin.Mode())
	}
	req := httptest.NewRequest(http.MethodOptions, "/probe", nil)
	req.Header.Set("Origin", "https://web.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	preflight := httptest.NewRecorder()
	engine.ServeHTTP(preflight, req)
	if preflight.Code != http.StatusNoContent || preflight.Header().Get("Access-Control-Max-Age") != "600" {
		t.Fatalf("预检响应 %d %v", preflight.Code, preflight.Header())
	}
	for _, path := range []string{"/probe", "/docs", "/docs/app", "/openapi/app.json", "/docs/assets/openapi.js"} {
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		want := http.StatusOK
		if path == "/probe" {
			want = http.StatusNoContent
		} else if !wantOpenAPI {
			want = http.StatusNotFound
		}
		if w.Code != want {
			t.Errorf("GET %s = %d，预期 %d", path, w.Code, want)
		}
	}
	// 启动与停机交错时，Stop 可能先于 Run 进入。
	if err := service.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := service.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := service.Run(); err != nil {
		t.Fatalf("停收后启动得到 %v", err)
	}

	check := func(path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != want {
			t.Fatalf("GET %s = %d, want %d", path, w.Code, want)
		}
	}
	t.Chdir(dir)
	markerDir := filepath.Join("status", filepath.Base(os.Args[0]))
	if err := os.MkdirAll(markerDir, 0755); err != nil {
		t.Fatal(err)
	}
	check("/ready", http.StatusOK)
	marker := filepath.Join(markerDir, "drain")
	write(marker, "drain")
	check("/ready", http.StatusServiceUnavailable)
	check("/health", http.StatusOK)
	if _, err := decl.Build(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	check("/ready", http.StatusServiceUnavailable)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	check("/ready", http.StatusOK)
	if err := os.Remove(markerDir); err != nil {
		t.Fatal(err)
	}
	write(markerDir, "not a directory")
	check("/ready", http.StatusServiceUnavailable)

	write("gin.yaml", "requireLogID: true\n")
	if _, err := decl.Build(t.Context(), dir); err != nil {
		t.Fatalf("通过 gin.yaml 启用 requireLogID：%v", err)
	}
	for _, tc := range []struct {
		id     string
		status int
	}{
		{"", http.StatusBadRequest},
		{"upstream-id", http.StatusNoContent},
	} {
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		if tc.id != "" {
			req.Header.Set(ginx.TraceHeader, tc.id)
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != tc.status {
			t.Fatalf("启用 requireLogID 后，logId=%q 返回 %d，预期 %d", tc.id, w.Code, tc.status)
		}
	}

	// 即使关闭访问日志，观察回调也应收到请求上下文和完整结果。
	write("gin.yaml", "disableAccessLog: true\n")
	var observed int
	var got httpobs.RequestResult
	var logID string
	ctx := httpobserve.WithFactory(t.Context(), func() (httpobs.Observer, error) {
		return func(ctx context.Context, result httpobs.RequestResult) {
			observed++
			got = result
			logID, _ = logit.LogIDFromContext(ctx)
		}, nil
	})
	if _, err := decl.Build(ctx, dir); err != nil {
		t.Fatal(err)
	}
	engine.GET("/orders/:id", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	req = httptest.NewRequest(http.MethodGet, "/orders/42", nil)
	req.RemoteAddr = "192.0.2.10:1234"
	req.Header.Set(ginx.TraceHeader, "request-id")
	engine.ServeHTTP(httptest.NewRecorder(), req)
	if observed != 1 || logID != "request-id" || got.Route != "/orders/:id" ||
		got.Bytes != 2 || got.ClientIP != "192.0.2.10" {
		t.Fatalf("HTTP 观察次数=%d，日志 ID=%q，结果=%+v", observed, logID, got)
	}
}
