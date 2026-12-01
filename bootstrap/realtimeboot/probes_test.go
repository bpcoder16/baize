package realtimeboot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/bpcoder16/baize/service/realtime"
)

func TestProbesBeforeRealtimeRun(t *testing.T) {
	server, err := realtime.NewServer(realtime.Config{
		Authenticate: func(context.Context, *http.Request) (realtime.ClientInfo, error) {
			return realtime.ClientInfo{}, nil
		},
		RegisterHandlers: func(*realtime.Router) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Cancel)

	s := &service{upgradePath: "/ws/app", server: server}
	for _, path := range []string{"/health", "/ready"} {
		response := httptest.NewRecorder()
		s.serveHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusServiceUnavailable {
			t.Errorf("GET %s = %d, want %d", path, response.Code, http.StatusServiceUnavailable)
		}
	}
}
