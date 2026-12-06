package httpcallboot

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/pixiu/infra/configx"
	"github.com/bpcoder16/pixiu/infra/httpcall"
	"github.com/bpcoder16/pixiu/lifecycle"
	"github.com/bpcoder16/pixiu/logit"
	"github.com/go-resty/resty/v2"
)

func TestPoolSingleConnection(t *testing.T) {
	for _, proto := range []string{"HTTP/1.1", "HTTP/2.0"} {
		t.Run(proto, func(t *testing.T) {
			release := make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hold" {
					w.Header().Set("X-Peer", r.RemoteAddr)
					w.(http.Flusher).Flush()
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				_, _ = io.WriteString(w, r.RemoteAddr)
			}))
			server.EnableHTTP2 = proto == "HTTP/2.0"
			server.StartTLS()
			defer server.Close()

			limit := 1
			cfg := fileConfig{Pool: &poolConfig{MaxConnsPerHost: &limit}}
			client, err := httpcall.New("pool", httpcall.OptBaseURL(server.URL),
				httpcall.OptLogRequests(false), httpcall.OptResty(func(r *resty.Client) {
					// 只信任测试证书，协议协商沿用 Resty 的 Transport 设置。
					roots := server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
					r.SetTLSClientConfig(&tls.Config{RootCAs: roots})
					cfg.configure(r)
				}))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			held, err := client.Request(ctx).SetDoNotParseResponse(true).Get("/hold")
			if err != nil {
				t.Fatal(err)
			}
			defer held.RawBody().Close()
			if held.Proto() != proto {
				t.Fatalf("协商协议 = %s，期望 %s", held.Proto(), proto)
			}

			// HTTP/1.1 必须等第一个响应结束，HTTP/2 可在该流结束前复用同一连接。
			if !server.EnableHTTP2 {
				waitCtx, stop := context.WithTimeout(ctx, 200*time.Millisecond)
				defer stop()
				if _, err := client.Request(waitCtx).Get("/queued"); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("等待唯一连接应超时，实际错误 = %v", err)
				}
				close(release)
				if _, err := io.Copy(io.Discard, held.RawBody()); err != nil {
					t.Fatal(err)
				}
			}
			resp, err := client.Request(ctx).Get("/reuse")
			if err != nil {
				t.Fatal(err)
			}
			if resp.Proto() != proto || resp.String() != held.Header().Get("X-Peer") {
				t.Fatalf("未复用同一连接: %s %s，首次地址 %s", resp.Proto(), resp, held.Header().Get("X-Peer"))
			}
		})
	}
}

func TestInstances(t *testing.T) {
	// CloseAll 后进程级注册表不可重开，各组测试独立启动。
	checks := map[string]func(*testing.T){
		"appsign":         checkAppSign,
		"appsign-invalid": checkInvalidAppSign,
		"requests":        checkRequests,
		"invalid":         checkInvalidConfig,
		"conflict":        checkConflict,
		"cluster":         checkCluster,
		"failure":         checkFailure,
	}
	if mode := os.Getenv("BAIZE_HTTPCALL_BOOT_TEST"); mode != "" {
		checks[mode](t)
		return
	}
	for mode := range checks {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestInstances$")
			cmd.Env = append(os.Environ(), "BAIZE_HTTPCALL_BOOT_TEST="+mode)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		})
	}
}

func writeConfig(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "httpcall."+name+".yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func initClients(t *testing.T, configs map[string]string) {
	t.Helper()
	dir := t.TempDir()
	var names []string
	for name, body := range configs {
		writeConfig(t, dir, name, body)
		names = append(names, name)
	}
	var stack lifecycle.Stack
	t.Cleanup(func() {
		if err := stack.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := Instances(names...).Init(dir, &stack); err != nil {
		t.Fatal(err)
	}
}

func checkRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/signed" && (r.Header.Get("X-App-Id") != "orders" || r.Header.Get("X-Signature") == "") {
			t.Error("日志配置不应影响请求签名")
		}
		if r.URL.Path == "/wait" {
			<-r.Context().Done()
			return
		}
		fmt.Fprintf(w, "%s:%s", r.URL.Path, r.Header.Get(httpcall.TraceHeader))
	}))
	t.Cleanup(server.Close)
	example, err := os.ReadFile("../../conf.example/httpcall.default.yaml")
	if err != nil {
		t.Fatal(err)
	}
	signed := fmt.Sprintf("baseURL: %s\nappSign: {appID: orders, appSecret: %q}\n", server.URL, strings.Repeat("ab", 32))
	initClients(t, map[string]string{
		"signed":        signed,
		"signedDetails": signed + "logDetails: true",
		"signedQuiet":   signed + "logDetails: true\nlogRequests: false",
		"default":       string(example),
		"orders":        "baseURL: " + server.URL + "/api",
		"absolute":      "timeout: 0s\npropagateLogID: false\nlogRequests: false",
		"details":       "logDetails: true\npool: {maxIdleConns: 0, maxConnsPerHost: 3}",
		"short":         "timeout: 100ms",
	})
	client := httpcall.Named("default").Resty()
	tr := client.GetClient().Transport.(*http.Transport)
	if client.BaseURL != "http://127.0.0.1:8080" || client.GetClient().Timeout != time.Minute ||
		tr.MaxIdleConns != 100 || tr.MaxIdleConnsPerHost != 10 || tr.MaxConnsPerHost != 50 || tr.IdleConnTimeout != 90*time.Second {
		t.Fatal("示例配置未正确映射")
	}
	if _, err := httpcall.Named("orders").Request(t.Context()).Get(server.URL + "/items"); err == nil {
		t.Fatal("普通实例配置 baseURL 后应拒绝完整 URL")
	}
	orders := httpcall.Named("orders").Resty().GetClient()
	partial := httpcall.Named("details").Resty().GetClient().Transport.(*http.Transport)
	if orders.Timeout != time.Minute || httpcall.Named("absolute").Resty().GetClient().Timeout != 0 ||
		partial.MaxIdleConns != 0 || partial.MaxConnsPerHost != 3 ||
		partial.IdleConnTimeout != orders.Transport.(*http.Transport).IdleConnTimeout {
		t.Fatal("省略的配置应保留客户端默认值，显式零值应生效")
	}

	var logs bytes.Buffer
	logger := logit.MustNew(logit.OptEncoder(logit.DefaultJSONEncoder), logit.OptWriter(logit.NewWriter(&logs)))
	previous := logit.Default()
	logit.SetDefault(logger)
	defer logit.Close(logger)
	defer logit.SetDefault(previous)
	ctx := logit.WithContextLogID(t.Context())
	id, _ := logit.LogIDFromContext(ctx)
	for _, tc := range []struct {
		name, url, want string
		logged, details bool
	}{
		{"orders", "/items", "/api/items:" + id, true, false},
		{"absolute", server.URL + "/full", "/full:", false, false},
		{"details", server.URL + "/details", "/details:" + id, true, true},
		{"signed", "/signed", "/signed:" + id, true, false},
		{"signedDetails", "/signed", "/signed:" + id, true, true},
		{"signedQuiet", "/signed", "/signed:" + id, false, false},
	} {
		logs.Reset()
		resp, err := httpcall.Named(tc.name).Request(ctx).SetHeader("X-Probe", "header-value").Get(tc.url)
		if err != nil || resp.String() != tc.want {
			t.Fatalf("%s 请求结果 %v, %v", tc.name, resp, err)
		}
		if (logs.Len() > 0) != tc.logged || strings.Contains(logs.String(), "header-value") != tc.details {
			t.Fatalf("%s 日志配置不符: %s", tc.name, logs.String())
		}
		if tc.url == "/signed" && strings.Contains(logs.String(), "X-Signature") != tc.details {
			t.Fatalf("%s 签名头的记录行为与日志配置不符", tc.name)
		}
	}
	short := httpcall.Named("short")
	if short.Resty().GetClient().Timeout != 100*time.Millisecond {
		t.Fatal("未设置单次请求超时")
	}
	if _, err := short.Request(ctx).Get(server.URL + "/wait"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("请求未按配置超时: %v", err)
	}
}

func checkFailure(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "first", "{}")
	writeConfig(t, dir, "bad", "cluster: {baseURLs: [http://example.com, http://example.com:80]}")
	var stack lifecycle.Stack
	err := Instances("first", "bad").Init(dir, &stack)
	if err == nil || !strings.Contains(err.Error(), "httpcall.bad.yaml") || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("应返回包含配置文件名的重复节点错误: %v", err)
	}
	_ = httpcall.Named("first")
	if err := stack.Close(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("资源回收后不应再能借用已创建的实例")
		}
	}()
	httpcall.Named("first")
}

func TestStrictDecodeBeforeOpen(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "first", "timeout: -1s")
	writeConfig(t, dir, "bad", "cluster: {retryCount: 2}")
	var stack lifecycle.Stack
	defer stack.Close()
	err := Instances("first", "bad").Init(dir, &stack)
	if err == nil || !strings.Contains(err.Error(), "httpcall.bad.yaml") || !strings.Contains(strings.ToLower(err.Error()), "retrycount") {
		t.Fatalf("打开第一个实例前应拒绝未知键: %v", err)
	}
}

func checkConflict(t *testing.T) {
	dir := t.TempDir()
	writeConfig(t, dir, "orders", "baseURL: https://a.test\ncluster: {baseURLs: [https://b.test]}")
	var stack lifecycle.Stack
	defer stack.Close()
	err := Instances("orders").Init(dir, &stack)
	if err == nil || !strings.Contains(err.Error(), "httpcall.orders.yaml") ||
		!strings.Contains(err.Error(), "baseURL") || !strings.Contains(err.Error(), "cluster") {
		t.Fatalf("冲突错误应包含文件名和两个配置项: %v", err)
	}

	// 地址本身也无效时，保留 Pixiu 按选项顺序返回的首个错误。
	const invalid = "/relative"
	_, want := httpcall.New("orders", httpcall.OptBaseURL(invalid), httpcall.OptCluster(httpcall.ClusterConfig{
		BaseURLs: []string{"https://b.test"},
	}))
	writeConfig(t, dir, "orders", "baseURL: "+invalid+"\ncluster: {baseURLs: [https://b.test]}")
	err = Instances("orders").Init(dir, &stack)
	if want == nil || err == nil || !strings.Contains(err.Error(), want.Error()) || !strings.Contains(err.Error(), "httpcall.orders.yaml") {
		t.Fatalf("应透传 Pixiu 地址错误并标明配置文件: got=%v want=%v", err, want)
	}
}

func checkInvalidConfig(t *testing.T) {
	for _, body := range []string{
		"baseURL: https://a.test\ncluster: {}",
		"baseURL: /relative", "baseURL: ftp://a.test", "baseURL: http://a.test:65536",
		"baseURL: http://user:secret@a.test", "timeout: -1s",
		"pool: {maxIdleConns: -1}", "pool: {maxIdleConnsPerHost: -1}",
		"pool: {maxConnsPerHost: -1}", "pool: {idleConnTimeout: -1s}",
		"cluster: {}", "cluster: {baseURLs: [invalid]}",
		"cluster: {baseURLs: [https://a.test], healthPath: bad}",
		"cluster: {baseURLs: [https://a.test], checkTimeout: -1s}",
	} {
		dir := t.TempDir()
		writeConfig(t, dir, "bad", body)
		cfg, err := configx.Parse[fileConfig](filepath.Join(dir, "httpcall.bad.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if err := open(dir, "bad", cfg); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("应拒绝错误配置且不回显凭据: %s, %v", body, err)
		}
	}
}
