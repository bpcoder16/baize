package appsign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/pixiu/infra/httpcall"
	"github.com/bpcoder16/pixiu/logit"
)

func signingOption(t *testing.T, appID, secret string) httpcall.Option {
	t.Helper()
	opt, err := Option(appID, secret)
	if err != nil {
		t.Fatal(err)
	}
	return opt
}

func TestSignedHTTPCall(t *testing.T) {
	const target = "/v1/a%2Fb?tag=b&tag=a"
	for _, tc := range []struct {
		method, payload string
		body            any
	}{
		{"GET", "", nil},
		{"POST", `{"id":42}`, map[string]int{"id": 42}},
		{"PUT", "\x00\xff", []byte{0, 255}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			start := time.Now().Unix()
			nonces := make(chan string, 2)
			key := strings.Repeat("ab", 32)
			handler := func(status int) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != tc.payload || r.RequestURI != target || r.Method != tc.method {
						t.Errorf("unexpected wire request: %s %s %q, %v", r.Method, r.RequestURI, body, err)
					}
					ts, nonce := r.Header.Get("X-Timestamp"), r.Header.Get("X-Nonce")
					seconds, err := strconv.ParseInt(ts, 10, 64)
					if err != nil || seconds < start || seconds > time.Now().Unix() {
						t.Errorf("timestamp %q", ts)
					}
					rawNonce, err := hex.DecodeString(nonce)
					if err != nil || len(rawNonce) != 16 {
						t.Errorf("nonce %q", nonce)
					}
					rawKey, _ := hex.DecodeString(key)
					mac := hmac.New(sha256.New, rawKey)
					fmt.Fprintf(mac, "example\n%s\n%s\n%s\n%s\n%x", ts, nonce, r.Method, r.RequestURI, sha256.Sum256(body))
					if r.Header.Get("X-App-Id") != "example" || r.Header.Get("X-Signature") != hex.EncodeToString(mac.Sum(nil)) {
						t.Error("signature did not verify against received request")
					}
					nonces <- nonce
					w.WriteHeader(status)
				}
			}
			primary := httptest.NewServer(handler(http.StatusServiceUnavailable))
			defer primary.Close()
			backup := httptest.NewServer(handler(http.StatusOK))
			defer backup.Close()
			client, err := httpcall.New("profiles", signingOption(t, "example", key), httpcall.OptCluster(httpcall.ClusterConfig{
				BaseURLs: []string{primary.URL, backup.URL},
			}))
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			resp, err := client.Request(t.Context()).SetBody(tc.body).Execute(tc.method, target)
			if err != nil || resp.StatusCode() != http.StatusOK || len(nonces) != 2 {
				t.Fatalf("response=%v err=%v attempts=%d", resp, err, len(nonces))
			}
			if <-nonces == <-nonces {
				t.Error("retry reused the same nonce")
			}
		})
	}
}

func TestSignedClientReturnsConfigError(t *testing.T) {
	client, err := httpcall.New("profiles", signingOption(t, "app", strings.Repeat("01", 32)), httpcall.OptBaseURL("/relative"))
	if err == nil || client != nil || !strings.Contains(err.Error(), "baseURL") {
		t.Fatalf("应返回下游地址配置错误: client=%v err=%v", client, err)
	}
}

func TestRejectInvalidCredentials(t *testing.T) {
	key := strings.Repeat("01", 32)
	for _, c := range []struct{ appID, secret string }{
		{"", key}, {"a\nb", key}, {"app id", key}, {"app", "abcd"}, {"app", strings.Repeat("xy", 32)},
	} {
		if _, err := Option(c.appID, c.secret); err == nil {
			t.Errorf("应拒绝无效的应用标识或密钥")
		}
	}
}

func TestSignedClientStopsRedirectsAndRejectsConnect(t *testing.T) {
	dst := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request to redirect destination")
	}))
	defer dst.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s", r.Method)
		}
		http.Redirect(w, r, dst.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	client, err := httpcall.New("profiles", httpcall.OptBaseURL(src.URL), signingOption(t, "app", strings.Repeat("01", 32)))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	resp, err := client.Request(t.Context()).SetBody("test").Post("/items")
	if err != nil || resp.StatusCode() != http.StatusTemporaryRedirect {
		t.Fatalf("redirect response=%v err=%v", resp, err)
	}
	if _, err := client.Request(t.Context()).Execute(http.MethodConnect, "/items"); err == nil {
		t.Error("unexpected signed CONNECT")
	}
}

func TestSignedClientPropagatesLogID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(httpcall.TraceHeader, r.Header.Get(httpcall.TraceHeader))
	}))
	defer server.Close()
	ctx := logit.WithContextLogID(t.Context())
	id, _ := logit.LogIDFromContext(ctx)
	for _, tc := range []struct {
		name, header, want string
		opts               []httpcall.Option
	}{
		{name: "独立客户端沿用 Pixiu 默认值"},
		{name: "显式透传", opts: []httpcall.Option{httpcall.OptPropagateLogID(true)}, want: id},
		{name: "显式关闭", opts: []httpcall.Option{httpcall.OptPropagateLogID(false)}},
		{name: "显式请求头优先", header: "manual-id", want: "manual-id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := append(tc.opts, httpcall.OptBaseURL(server.URL), signingOption(t, "example", strings.Repeat("ab", 32)))
			client, err := httpcall.New("profiles", opts...)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			req := client.Request(ctx)
			if tc.header != "" {
				req.SetHeader(httpcall.TraceHeader, tc.header)
			}
			resp, err := req.Get("/items")
			if err != nil {
				t.Fatal(err)
			}
			if got := resp.Header().Get(httpcall.TraceHeader); got != tc.want {
				t.Errorf("下游收到 logId %q，预期 %q", got, tc.want)
			}
		})
	}
}

func TestSignedClientRequiresConfiguredTarget(t *testing.T) {
	client, err := httpcall.New("profiles", signingOption(t, "app", strings.Repeat("ab", 32)))
	if err == nil || client != nil {
		t.Fatal("签名客户端未配置下游时应构造失败")
	}
}
