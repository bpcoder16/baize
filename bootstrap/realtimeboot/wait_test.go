package realtimeboot

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/bpcoder16/baize/service/realtime"
	"github.com/bpcoder16/pixiu/infra/httpserver"
)

func TestWaitSharedDeadline(t *testing.T) {
	for _, drained := range []string{"none", "http", "realtime"} {
		t.Run(drained, func(t *testing.T) {
			h, err := httpserver.New(httpserver.Config{}, http.NotFoundHandler())
			if err != nil {
				t.Fatal(err)
			}
			server, err := realtime.NewServer(realtime.Config{
				Authenticate: func(context.Context, *http.Request, string) (realtime.ClientInfo, error) {
					return realtime.ClientInfo{}, nil
				},
				RegisterHandlers: func(*realtime.Router) error { return nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			s := &service{http: h, server: server}
			t.Cleanup(s.cancel)

			// 单独排空指定的一侧，另一侧保持未完成，不依赖监听或协程调度时序。
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			switch drained {
			case "http":
				if err := h.Stop(); err != nil {
					t.Fatal(err)
				}
				if err := h.Wait(ctx); err != nil {
					t.Fatal(err)
				}
			case "realtime":
				if err := server.Stop(); err != nil {
					t.Fatal(err)
				}
				if err := server.Wait(ctx); err != nil {
					t.Fatal(err)
				}
			}

			expired, endWait := context.WithTimeout(t.Context(), 0)
			defer endWait()
			// apprun 只合并直接返回的超时，errors.Is 无法区分包装后的错误。
			if err := s.wait(expired); err != context.DeadlineExceeded {
				t.Fatalf("Wait 应直接返回 context.DeadlineExceeded，得到 %T: %v", err, err)
			}
		})
	}
}
