package httpcallboot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bpcoder16/pixiu/infra/httpcall"
)

func checkCluster(t *testing.T) {
	var probes atomic.Int32
	var healthy atomic.Bool
	timedOut := make(chan struct{})
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/gateway":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/api/disconnect":
			// 503 只触发切换，传输失败才会摘除节点。
			panic(http.ErrAbortHandler)
		case "/health":
			if probes.Add(1) == 1 {
				// 首次探测必须受 checkTimeout 限制，后续探测才能恢复节点。
				<-r.Context().Done()
				close(timedOut)
				return
			}
			if !healthy.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "/api/items":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("节点一收到意外路径 %s", r.URL.Path)
		}
	}))
	t.Cleanup(first.Close)
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(second.Close)

	config := func(disableRetry bool) string {
		return fmt.Sprintf(`cluster:
  baseURLs: [%q, %q]
  disableRetry: %t
  checkInterval: 20ms
  checkTimeout: 100ms
  healthPath: /health
`, first.URL+"/api", second.URL, disableRetry)
	}
	initClients(t, map[string]string{"orders": config(false), "writer": config(true)})
	get := func(name, path string, attempts int) int {
		t.Helper()
		req := httpcall.Named(name).Request(t.Context())
		resp, err := req.Get(path)
		if err != nil || req.Attempt != attempts {
			t.Fatalf("%s %s 请求次数 %d，期望 %d，错误 %v", name, path, req.Attempt, attempts, err)
		}
		return resp.StatusCode()
	}
	if get("orders", "/items", 1) != http.StatusOK || get("orders", "/items", 1) != http.StatusCreated {
		t.Fatal("应按配置顺序轮询两个节点")
	}
	if get("orders", "/gateway", 2) != http.StatusCreated || get("writer", "/gateway", 1) != http.StatusServiceUnavailable {
		t.Fatal("收到 503 后仅允许重试的实例应切换节点")
	}
	if get("orders", "/disconnect", 2) != http.StatusCreated || get("orders", "/items", 1) != http.StatusCreated {
		t.Fatal("断连后应切换并跳过已摘除节点")
	}
	select {
	case <-timedOut:
	case <-time.After(2 * time.Second):
		t.Fatal("未按配置发起 HTTP 探测并取消超时请求")
	}
	healthy.Store(true)
	deadline := time.Now().Add(2 * time.Second)
	for get("orders", "/items", 1) != http.StatusOK {
		if time.Now().After(deadline) {
			t.Fatal("HTTP 探测成功后节点未重新参与轮询")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
