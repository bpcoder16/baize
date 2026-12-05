package httpcallboot

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bpcoder16/pixiu/infra/httpcall"
	"github.com/bpcoder16/pixiu/lifecycle"
	"github.com/bpcoder16/pixiu/logit"
)

func checkAppSign(t *testing.T) {
	ctx := logit.WithContextLogID(t.Context())
	id, _ := logit.LogIDFromContext(ctx)
	nonces := make(chan string, 2)
	node := func(status int) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/plain", "/api/empty", "/api/null":
				for _, header := range []string{"X-App-Id", "X-Timestamp", "X-Nonce", "X-Signature"} {
					if len(r.Header.Values(header)) != 0 {
						t.Errorf("%s 未启用签名，不应携带 %s", r.URL.Path, header)
					}
				}
				if r.Header.Get(httpcall.TraceHeader) != id {
					t.Errorf("%s 应透传 logId", r.URL.Path)
				}
			case "/api/signed":
				if r.Header.Get("X-App-Id") != "orders" || r.Header.Get("X-Signature") == "" || r.Header.Get(httpcall.TraceHeader) != "" {
					t.Error("签名实例未按配置签名或未关闭 logId 透传")
				}
			case "/api/retry":
				if r.Header.Get("X-App-Id") != "inventory" || r.Header.Get("X-Signature") == "" || r.Header.Get("X-Nonce") == "" {
					t.Error("集群请求缺少签名")
				}
				select {
				case nonces <- r.Header.Get("X-Nonce"):
				default:
					t.Error("切换节点时请求超过两次")
				}
			default:
				t.Errorf("不应发送请求到 %s", r.URL.Path)
			}
			w.WriteHeader(status)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	first, second := node(http.StatusServiceUnavailable), node(http.StatusOK)
	key := strings.Repeat("ab", 32)
	base := "baseURL: " + second + "/api\n"
	initClients(t, map[string]string{
		"plain":   base,
		"empty":   base + "appSign:\n",
		"null":    base + "appSign: null\n",
		"signed":  base + fmt.Sprintf("propagateLogID: false\nappSign: {appID: orders, appSecret: %q}", key),
		"cluster": fmt.Sprintf("cluster: {baseURLs: [%q, %q]}\nappSign: {appID: inventory, appSecret: %q}", first+"/api", second+"/api", key),
	})
	for name, path := range map[string]string{
		"plain": "/plain", "empty": "/empty", "null": "/null",
		"signed": "/signed", "cluster": "/retry",
	} {
		resp, err := httpcall.Named(name).Request(ctx).Get(path)
		if err != nil || resp.StatusCode() != http.StatusOK {
			t.Fatalf("%s 请求失败: %v", name, err)
		}
	}
	if len(nonces) != 2 || <-nonces == <-nonces {
		t.Fatal("切换节点应重新签名并生成新 nonce")
	}

	client := httpcall.Named("signed")
	if _, err := client.Request(ctx).Get(first + "/unexpected"); err == nil {
		t.Error("签名实例应拒绝其他下游的完整 URL")
	}
	for _, name := range []string{"plain", "signed", "cluster"} {
		if _, err := httpcall.Named(name).Request(ctx).SetHeader("Host", "other.test").Get("/unexpected"); err == nil {
			t.Errorf("%s 实例应拒绝改写 Host", name)
		}
	}
}

func checkInvalidAppSign(t *testing.T) {
	base := "baseURL: https://orders.test\n"
	key := strings.Repeat("ab", 32)
	sign := fmt.Sprintf("appSign: {appID: orders, appSecret: %q}", key)
	dir := t.TempDir()
	var stack lifecycle.Stack
	defer stack.Close()
	for name, body := range map[string]string{
		"empty":         base + "appSign: {}",
		"missingID":     base + fmt.Sprintf("appSign: {appSecret: %q}", key),
		"missingSecret": base + "appSign: {appID: orders}",
		"invalidSecret": base + "appSign: {appID: orders, appSecret: invalid-secret}",
		"invalidID":     base + fmt.Sprintf("appSign: {appID: 'bad id', appSecret: %q}", key),
		"noTarget":      sign,
	} {
		writeConfig(t, dir, name, body)
		err := Instances(name).Init(dir, &stack)
		if err == nil || !strings.Contains(err.Error(), "open instance") || !strings.Contains(err.Error(), "httpcall."+name+".yaml") ||
			strings.Contains(err.Error(), key) || strings.Contains(err.Error(), "invalid-secret") {
			t.Errorf("%s 应返回含配置文件名且不含密钥的启动错误", name)
		}
	}
}
