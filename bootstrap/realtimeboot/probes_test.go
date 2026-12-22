package realtimeboot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bpcoder16/baize/service/realtime"
	"github.com/bpcoder16/pixiu/infra/websocketx"
)

func TestServeHTTPRoutingBeforeRealtimeRun(t *testing.T) {
	// 启动前探针和握手都返回 503，通过握手事件区分是否进入了 Endpoint。
	var handshakes int
	server, err := realtime.NewServer(realtime.Config{
		Transport: websocketx.Config{
			Observe: func(_ context.Context, event websocketx.Event) {
				if event.Kind == websocketx.EventHandshake {
					handshakes++
				}
			},
		},
		Authenticate: func(context.Context, *http.Request, string) (realtime.ClientInfo, error) {
			return realtime.ClientInfo{}, nil
		},
		RegisterHandlers: func(*realtime.Router) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Cancel)

	s := &service{upgradePath: "/ws/app", server: server}
	for _, tc := range []struct {
		method, path  string
		status, calls int
	}{
		{http.MethodGet, "/health", http.StatusServiceUnavailable, 0},
		{http.MethodGet, "/ready", http.StatusServiceUnavailable, 0},
		{http.MethodGet, "/missing", http.StatusNotFound, 0},
		{http.MethodPost, "/ws/app", http.StatusMethodNotAllowed, 0},
		{http.MethodGet, "/ws/app", http.StatusServiceUnavailable, 1},
	} {
		handshakes = 0
		response := httptest.NewRecorder()
		s.serveHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
		if response.Code != tc.status || handshakes != tc.calls {
			t.Errorf("%s %s 状态码和握手次数 = (%d, %d)，期望 (%d, %d)",
				tc.method, tc.path, response.Code, handshakes, tc.status, tc.calls)
		}
	}
}
