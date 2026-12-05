package oss

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/baize/internal/testdb"
	model "github.com/bpcoder16/baize/model/oss"
	repo "github.com/bpcoder16/baize/repository/oss"
	"github.com/bpcoder16/pixiu/infra/aliyun/ossx"
	"gorm.io/gorm"
)

func confirmationService(t testing.TB, backend constant.Backend, handler http.HandlerFunc) (*Uploads, *gorm.DB) {
	t.Helper()
	db := testdb.Open(t, backend)
	store, err := repo.Open(t.Context(), repo.StoreConfig{Backend: backend, Client: testdb.Client{Primary: db}})
	if err != nil {
		t.Fatal(err)
	}
	return &Uploads{store: store, buckets: bucketServices{public: confirmationBucket(t, handler)}}, db
}

func confirmationBucket(t testing.TB, handler http.HandlerFunc) *Service {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	client, err := ossx.New(ossx.Config{
		Name: "confirm", Region: "cn-shanghai", Bucket: "upload-bucket", Endpoint: server.URL,
		AccessKeyID: "test-id", AccessKeySecret: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &Service{oss: client}
}

func confirmationBatch(t testing.TB, s *Uploads, batch, size int) model.OSSUploadConfirmRequest {
	t.Helper()
	records := make([]model.Record, size)
	for i := range records {
		records[i] = model.Record{BucketType: "public", ObjectKey: fmt.Sprintf("%d/%d", batch, i+1), Status: model.Pending}
	}
	if err := s.store.Create(t.Context(), records); err != nil {
		t.Fatal(err)
	}
	req := model.OSSUploadConfirmRequest{Items: make([]model.OSSUploadConfirmItemRequest, size)}
	for i := range records {
		req.Items[size-1-i].ID = records[i].ID
	}
	return req
}

func TestCheckObjectsCancelsInFlight(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	bucket := confirmationBucket(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/upload-bucket/slow" {
			close(started)
			select {
			case <-r.Context().Done():
				close(stopped)
			case <-time.After(3 * time.Second):
				t.Error("同批失败后 HEAD 仍未取消")
			}
			return
		}
		select {
		case <-started:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("x-oss-request-id", "missing")
		w.WriteHeader(http.StatusNotFound)
	})
	s := Uploads{buckets: bucketServices{public: bucket}}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	records := []model.Record{{BucketType: "public", ObjectKey: "slow"}, {BucketType: "public", ObjectKey: "missing"}}
	if err := s.checkObjects(ctx, records); !errors.Is(err, ossx.ErrObjectNotFound) {
		t.Fatalf("应保留触发取消的对象错误，得到 %v", err)
	}
	select {
	case <-stopped:
	case <-ctx.Done():
		t.Fatal("未取消在途 HEAD")
	}
}

func TestBatchConfirm(t *testing.T) {
	for _, backend := range []constant.Backend{constant.MySQL, constant.PostgreSQL} {
		t.Run(string(backend), func(t *testing.T) {
			var heads, active, peak, queries, updates atomic.Int32
			ready := make(chan struct{})
			s, db := confirmationService(t, backend, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodHead {
					t.Errorf("unexpected method %s", r.Method)
				}
				if strings.HasPrefix(r.URL.Path, "/upload-bucket/1/") {
					w.Header().Set("x-oss-request-id", "missing")
					w.WriteHeader(http.StatusNotFound)
					return
				}
				total := heads.Add(1)
				n := active.Add(1)
				defer active.Add(-1)
				for old := peak.Load(); n > old; old = peak.Load() {
					peak.CompareAndSwap(old, n)
				}
				if total == 2 {
					close(ready)
				}
				select {
				case <-ready:
				case <-time.After(time.Second):
					t.Error("未观察到并发 HEAD")
				}
				w.Header().Set("Content-Length", strings.TrimPrefix(r.URL.Path, "/upload-bucket/0/"))
			})
			ctx := t.Context()
			const size = 16
			req := confirmationBatch(t, s, 0, size)
			done := []model.Record{{BucketType: "public", ObjectKey: "done", Status: model.Success}}
			if err := s.store.Create(ctx, done); err != nil {
				t.Fatal(err)
			}
			if err := db.Callback().Query().Before("gorm:query").Register("count_reads", func(*gorm.DB) { queries.Add(1) }); err != nil {
				t.Fatal(err)
			}
			if err := db.Callback().Update().Before("gorm:update").Register("count_updates", func(*gorm.DB) { updates.Add(1) }); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				id   uint64
				want error
			}{{done[0].ID + 1, ErrNotFound}, {done[0].ID, ErrState}, {req.Items[0].ID, ErrParams}} {
				bad := model.OSSUploadConfirmRequest{Items: append(req.Items, model.OSSUploadConfirmItemRequest{ID: tc.id})}
				if err := s.Confirm(ctx, bad); !errors.Is(err, tc.want) || heads.Load() != 0 {
					t.Errorf("无效批次 err=%v, want %v, HEAD=%d", err, tc.want, heads.Load())
				}
			}
			failed := confirmationBatch(t, s, 1, size)
			if err := s.Confirm(ctx, failed); !errors.Is(err, ossx.ErrObjectNotFound) || updates.Load() != 0 {
				t.Fatalf("HEAD 失败 err=%v, updates=%d", err, updates.Load())
			}
			queries.Store(0)
			if err := s.Confirm(ctx, req); err != nil {
				t.Fatal(err)
			}
			if heads.Load() != size || peak.Load() < 2 || peak.Load() > 8 || queries.Load() != 1 || updates.Load() != size {
				t.Fatalf("HEAD=%d, peak=%d, SELECT=%d, UPDATE=%d", heads.Load(), peak.Load(), queries.Load(), updates.Load())
			}
			ids := make([]uint64, size)
			for i, item := range req.Items {
				ids[i] = item.ID
			}
			rows, err := s.store.FindOnMaster(ctx, ids)
			if err != nil || len(rows) != size {
				t.Fatalf("读取确认结果 %d, %v", len(rows), err)
			}
			for _, row := range rows {
				if row.Status != model.Success || row.ActualFileSize == nil || row.ObjectKey != "0/"+strconv.FormatInt(*row.ActualFileSize, 10) {
					t.Fatalf("确认结果错误 %+v", row)
				}
			}
		})
	}
}

// 本地模拟每个 HEAD 等待 2ms，计入真实主库查询和事务，排除测试数据准备。
func BenchmarkBatchConfirm(b *testing.B) {
	for _, size := range []int{1, 16} {
		b.Run(strconv.Itoa(size), func(b *testing.B) {
			s, _ := confirmationService(b, constant.MySQL, func(w http.ResponseWriter, _ *http.Request) {
				time.Sleep(2 * time.Millisecond)
				w.Header().Set("Content-Length", "7")
			})
			b.ReportAllocs()
			batch := 0
			for b.Loop() {
				b.StopTimer()
				req := confirmationBatch(b, s, batch, size)
				batch++
				b.StartTimer()
				if err := s.Confirm(b.Context(), req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
