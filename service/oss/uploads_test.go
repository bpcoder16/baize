package oss

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/aliyun/credentials-go/credentials"
	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/baize/internal/testdb"
	model "github.com/bpcoder16/baize/model/oss"
	repo "github.com/bpcoder16/baize/repository/oss"
	"github.com/bpcoder16/pixiu/infra/aliyun/ossx"
	"github.com/bpcoder16/pixiu/infra/aliyun/stsx"
	"github.com/bpcoder16/pixiu/infra/env"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestBindBuckets(t *testing.T) {
	publicClient := new(ossx.Client)
	privateClient := new(ossx.Client)
	sts := new(stsx.Client)
	expires := time.Minute
	for _, tc := range []struct {
		name        string
		clients     BucketClients
		bucketTypes []string
		wantErr     string
	}{
		{
			name:        "public only",
			clients:     BucketClients{Public: publicClient},
			bucketTypes: []string{"public"},
		},
		{
			name:        "private only",
			clients:     BucketClients{Private: privateClient},
			bucketTypes: []string{"private"},
		},
		{
			name: "public and private",
			clients: BucketClients{
				Public:  publicClient,
				Private: privateClient,
			},
			bucketTypes: []string{"public", "private"},
		},
		{
			name:        "missing private",
			clients:     BucketClients{Public: publicClient},
			bucketTypes: []string{"private"},
			wantErr:     `oss: scene "private" requires bucket "private"`,
		},
		{
			name:        "missing public",
			clients:     BucketClients{Private: privateClient},
			bucketTypes: []string{"public"},
			wantErr:     `oss: scene "public" requires bucket "public"`,
		},
		{
			name:        "unknown bucket",
			clients:     BucketClients{Public: publicClient, Private: privateClient},
			bucketTypes: []string{"unknown"},
			wantErr:     `oss: scene "unknown" requires bucket "unknown"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenes := make(map[string]Scene, len(tc.bucketTypes))
			for _, kind := range tc.bucketTypes {
				scenes[kind] = Scene{BucketType: kind}
			}
			cfg := &Config{
				PrivateBucketURLExpires: &expires,
				Scenes:                  scenes,
			}
			bound, err := BindBuckets(cfg, tc.clients, sts)
			if tc.wantErr != "" {
				if bound != nil || err == nil || err.Error() != tc.wantErr {
					t.Fatalf("应返回 %q，得到绑定 %v，错误 %v", tc.wantErr, bound, err)
				}
				return
			}
			if err != nil || bound == nil {
				t.Fatalf("应成功绑定客户端，得到 %v", err)
			}
			for _, want := range []struct {
				kind   string
				client *ossx.Client
			}{
				{"public", tc.clients.Public},
				{"private", tc.clients.Private},
				{"unknown", nil},
			} {
				service, lookupErr := bound.services.lookup(want.kind)
				if want.client == nil {
					wantErr := fmt.Sprintf("oss: missing bucket binding %q", want.kind)
					if service != nil || lookupErr == nil || lookupErr.Error() != wantErr {
						t.Fatalf("应返回 %q，得到服务 %v，错误 %v", wantErr, service, lookupErr)
					}
					continue
				}
				if lookupErr != nil || service == nil || service.oss != want.client || service.sts != sts {
					t.Fatalf("%q 桶的客户端绑定不正确，得到 %v", want.kind, lookupErr)
				}
			}
		})
	}
}

func TestValidateFile(t *testing.T) {
	scene := Scene{MaxSize: 1024, AllowedExts: []string{".json"}}
	for _, tc := range []struct {
		name string
		ext  string
		size int64
		want string
		err  error
	}{
		{"allowed extension", ".json", 1, ".json", nil},
		{"normalize extension", "JSON", 1, ".json", nil},
		{"normalize case", ".JsOn", 1, ".json", nil},
		{"maximum size", ".json", 1024, ".json", nil},
		{"empty extension", "", 1, "", ErrFileType},
		{"unsupported extension", ".exe", 1, "", ErrFileType},
		{"trailing whitespace", ".json ", 1, "", ErrFileType},
		{"path in extension", ".json/file", 1, "", ErrFileType},
		{"empty file", ".json", 0, "", ErrSize},
		{"oversize file", ".json", 1025, "", ErrSize},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext, err := scene.validateFile(tc.ext, tc.size)
			if ext != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("validateFile(%q, %d) = %q, %v; want %q, %v", tc.ext, tc.size, ext, err, tc.want, tc.err)
			}
		})
	}
}

func TestObjectKeyUsesUUID(t *testing.T) {
	// env 只能初始化一次，用子进程隔离运行模式和应用时区；主机时区固定为 UTC。
	mode := os.Getenv("BAIZE_OSS_OBJECT_KEY_TEST_MODE")
	if mode == "" {
		for _, mode := range []string{env.RunModeDebug, env.RunModeTest, env.RunModeRelease} {
			for _, zone := range []string{"Asia/Shanghai", "UTC"} {
				cmd := exec.Command(os.Args[0], "-test.run=^TestObjectKeyUsesUUID$")
				cmd.Env = append(os.Environ(), "BAIZE_OSS_OBJECT_KEY_TEST_MODE="+mode, "BAIZE_OSS_OBJECT_KEY_TEST_TIMEZONE="+zone, "TZ=UTC")
				if output, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s/%s: %v\n%s", mode, zone, err, output)
				}
			}
		}
		return
	}
	zone := os.Getenv("BAIZE_OSS_OBJECT_KEY_TEST_TIMEZONE")
	if zone == "" {
		zone = "Asia/Shanghai"
	}
	if err := env.Init(env.Config{AppName: "oss-key-test", RunMode: mode, TimeLocation: zone, ConfigDirPath: t.TempDir(), LocalIP: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	key := (Scene{TargetDir: "config-file"}).ObjectKey(".json")
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != mode || parts[1] != "config-file" || !strings.HasSuffix(parts[3], ".json") {
		t.Fatalf("unexpected object key structure: %q", key)
	}
	if _, err := time.Parse("20060102", parts[2]); err != nil {
		t.Fatalf("invalid object key date: %q", key)
	}
	name := strings.TrimSuffix(parts[3], ".json")
	if len(name) != 32 || strings.Contains(name, "-") {
		t.Fatalf("object key must use a 32-character UUID without hyphens: %q", key)
	}
	id, err := uuid.Parse(name)
	if err != nil || id == uuid.Nil() || strings.ReplaceAll(id.String(), "-", "") != name {
		t.Fatalf("object key must use a lowercase hexadecimal UUID: %q, %v", key, err)
	}
	synctest.Test(t, func(t *testing.T) {
		// 虚拟时钟从 2000-01-01 00:00 UTC 开始，推进至上海已跨日、UTC 尚未跨日的时刻。
		time.Sleep(20 * time.Hour)
		boundaryKey := (Scene{TargetDir: "config-file"}).ObjectKey(".json")
		wantDate := map[string]string{"Asia/Shanghai": "20000102", "UTC": "20000101"}[zone]
		if date := strings.Split(boundaryKey, "/")[2]; date != wantDate {
			t.Fatalf("object key date = %q, want %q for %s: %q", date, wantDate, zone, boundaryKey)
		}
	})
}

func TestRegisterRejectsUninitializedUploads(t *testing.T) {
	if release, err := Register(&Uploads{}); err == nil {
		_ = release()
		t.Fatal("empty upload service registered")
	}
}

func TestAllCompletedInvalidInput(t *testing.T) {
	// 无效输入应直接返回，无需查询仓储。
	var uploads Uploads
	for _, tc := range []struct {
		scene string
		ids   []uint64
	}{
		{" \t", []uint64{1}},
		{"files", nil},
		{"files", []uint64{1, 0}},
	} {
		if got, err := uploads.AllCompleted(t.Context(), tc.scene, tc.ids); got || err != nil {
			t.Errorf("AllCompleted(%q, %v) = %v, %v", tc.scene, tc.ids, got, err)
		}
	}
}

func TestAllCompleted(t *testing.T) {
	for _, backend := range []constant.Backend{constant.MySQL, constant.PostgreSQL} {
		t.Run(string(backend), func(t *testing.T) {
			ctx := t.Context()
			db := testdb.Open(t, backend)
			db.NamingStrategy = schema.NamingStrategy{NoLowerCase: true}
			store, err := repo.Open(ctx, repo.StoreConfig{Backend: backend, Client: testdb.Client{Primary: db}})
			if err != nil {
				t.Fatal(err)
			}
			rows := []model.Record{
				{ID: 1, ObjectKey: "one", Scene: "Files", Status: model.Success},
				{ID: 2, ObjectKey: "two", Scene: "FILES", Status: model.Success},
				{ID: 3, ObjectKey: "three", Scene: "files", Status: model.Pending},
				{ID: 4, ObjectKey: "four", Scene: "other", Status: model.Success},
				{ID: 5, ObjectKey: "five", Scene: "files", Status: 9},
				{ID: 6, ObjectKey: "six", Scene: "İmages", Status: model.Success},
			}
			if err := store.Create(ctx, rows); err != nil {
				t.Fatal(err)
			}
			if err := db.Callback().Query().After("gorm:query").Register("test:completed_columns", func(tx *gorm.DB) {
				sql := tx.Statement.SQL.String()
				if strings.Contains(sql, "*") || strings.Contains(sql, "object_key") || strings.Contains(sql, "created_at") {
					t.Errorf("检查上传状态不需要读取完整记录 %s", sql)
				}
			}); err != nil {
				t.Fatal(err)
			}
			// 未配置当前上传场景，仍可按记录中的场景校验历史文件。
			uploads := Uploads{store: store}
			for _, tc := range []struct {
				scene string
				ids   []uint64
				want  bool
			}{
				{"files", []uint64{2, 1, 2}, true},
				{"files", []uint64{1, 1, 99}, false},
				{"files", []uint64{1, 3}, false},
				{"files", []uint64{1, 4}, false},
				{"files", []uint64{5}, false},
				{"files ", []uint64{1}, false},
				{"images", []uint64{6}, true},
				{"fileſ", []uint64{1}, false},
			} {
				if got, err := uploads.AllCompleted(ctx, tc.scene, tc.ids); err != nil || got != tc.want {
					t.Errorf("AllCompleted(%q, %v) = %v, %v，预期 %v, nil", tc.scene, tc.ids, got, err, tc.want)
				}
			}
			canceled, cancel := context.WithCancel(ctx)
			cancel()
			if got, err := uploads.AllCompleted(canceled, "files", []uint64{1}); got || !errors.Is(err, context.Canceled) {
				t.Errorf("取消查询得到 %v, %v，预期 false, context.Canceled", got, err)
			}
		})
	}
}

type slowSigningCredential struct{ credentials.Credential }

func (slowSigningCredential) GetCredential() (*credentials.CredentialModel, error) {
	time.Sleep(time.Millisecond)
	return &credentials.CredentialModel{AccessKeyId: new("test-id"), AccessKeySecret: new("test-secret")}, nil
}

func urlMapUploads(t testing.TB, credential credentials.Credential) *Uploads {
	t.Helper()
	cfg := ossx.Config{
		Name: "url-map", Region: "cn-shanghai", Bucket: "private-bucket",
		Endpoint: "http://127.0.0.1", Credential: credential,
	}
	if credential == nil {
		cfg.AccessKeyID, cfg.AccessKeySecret = "test-id", "test-secret"
	}
	client, err := ossx.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return &Uploads{
		config:  Config{PublicBucketCDN: "https://cdn.example.com", PrivateBucketURLExpires: new(time.Minute)},
		buckets: bucketServices{private: &Service{oss: client}},
	}
}

func TestURLMapPrivateBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := urlMapUploads(t, slowSigningCredential{})
		const size = 32
		records := []model.ObjectRef{{ID: 1, BucketType: "public", ObjectKey: "public #1"}}
		for i := range size {
			records = append(records, model.ObjectRef{
				ID: uint64(i + 2), BucketType: "private", ObjectKey: "origin", WatermarkObjectKey: fmt.Sprintf("wm/%d", i),
			})
		}
		find := func(context.Context, []uint64, bool) ([]model.ObjectRef, error) { return records, nil }
		// 每次获取凭据在虚拟时钟上等待 1ms，只有在途签名都阻塞后时钟才会前进。
		start := time.Now()
		got, err := s.urlMap(t.Context(), nil, true, find)
		if err != nil || len(got) != len(records) || got[1] != "https://cdn.example.com/public%20%231" {
			t.Fatalf("混合地址返回 %d 项，错误 %v", len(got), err)
		}
		if elapsed := time.Since(start); elapsed != size/4*time.Millisecond {
			t.Errorf("私有地址应每次最多并发签发 4 项，%d 项耗时 %v", size, elapsed)
		}
		for _, record := range records[1:] {
			u, err := url.Parse(got[record.ID])
			if err != nil || u.Path != "/private-bucket/"+record.WatermarkObjectKey || u.Query().Get("x-oss-signature") == "" {
				t.Fatalf("记录 %d 的私有地址与水印对象不符", record.ID)
			}
		}
		// 首条公有对象不计入阈值。7 个私有对象串行，恰好 8 个时分两轮签完。
		for _, tc := range []struct {
			private int
			want    time.Duration
		}{
			{7, 7 * time.Millisecond},
			{8, 2 * time.Millisecond},
		} {
			batch := records[:1+tc.private]
			findBatch := func(context.Context, []uint64, bool) ([]model.ObjectRef, error) { return batch, nil }
			start := time.Now()
			got, err := s.urlMap(t.Context(), nil, false, findBatch)
			if elapsed := time.Since(start); err != nil || len(got) != len(batch) || elapsed != tc.want {
				t.Fatalf("%d 个私有对象返回 %d 项，耗时 %v，期望 %v，错误 %v", tc.private, len(got), elapsed, tc.want, err)
			}
		}
		if err := s.buckets.private.oss.Close(); err != nil {
			t.Fatal(err)
		}
		if partial, err := s.urlMap(t.Context(), nil, false, find); !errors.Is(err, ossx.ErrClosed) || partial != nil {
			t.Fatalf("批量签名失败时应放弃全部地址，实际返回 %d 项，错误 %v", len(partial), err)
		}
	})
}

type interruptedSigningCredential struct {
	slowSigningCredential
	calls, active atomic.Int32
	interrupt     func() error
}

func (c *interruptedSigningCredential) GetCredential() (*credentials.CredentialModel, error) {
	c.active.Add(1)
	defer c.active.Add(-1)
	// 第一轮已签完，第二轮的四个任务都开始后，在其他三个返回前触发中断。
	if c.calls.Add(1) == 5 {
		time.Sleep(time.Millisecond / 2)
		if err := c.interrupt(); err != nil {
			return nil, err
		}
	}
	return c.slowSigningCredential.GetCredential()
}

func TestURLMapPrivateBatchInterrupted(t *testing.T) {
	records := make([]model.ObjectRef, 12)
	for i := range records {
		records[i] = model.ObjectRef{ID: uint64(i + 1), BucketType: "private", ObjectKey: fmt.Sprintf("files/%d", i)}
	}
	find := func(context.Context, []uint64, bool) ([]model.ObjectRef, error) { return records, nil }
	for _, tc := range []struct {
		name string
		want error
	}{
		{"credential failure", errors.New("credential unavailable")},
		{"parent canceled", context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				credential := &interruptedSigningCredential{interrupt: func() error {
					if tc.want == context.Canceled {
						cancel()
						return nil
					}
					return tc.want
				}}
				s := urlMapUploads(t, credential)
				got, err := s.urlMap(ctx, nil, false, find)
				if got != nil || !errors.Is(err, tc.want) {
					t.Fatalf("中断后应放弃已签发的地址并保留 %v，实际返回 %d 项，错误 %v", tc.want, len(got), err)
				}
				if tc.want != context.Canceled && ctx.Err() != nil {
					t.Fatalf("签名失败不应取消父 context，得到 %v", ctx.Err())
				}
				if calls, active := credential.calls.Load(), credential.active.Load(); calls != 8 || active != 0 {
					t.Fatalf("应等待在途签名结束并跳过第三轮，实际调用 %d 次，仍在执行 %d 个", calls, active)
				}
			})
		})
	}
}

// 复用已查出的对象，单独测量私有地址签发和 map 汇总的开销。
func BenchmarkPrivateURLMap(b *testing.B) {
	s := urlMapUploads(b, nil)
	for _, size := range []int{1, 2, 4, 8, 16, 100} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			records := make([]model.ObjectRef, size)
			for i := range records {
				records[i] = model.ObjectRef{ID: uint64(i + 1), BucketType: "private", ObjectKey: fmt.Sprintf("files/20260101/%032d.json", i)}
			}
			find := func(context.Context, []uint64, bool) ([]model.ObjectRef, error) { return records, nil }
			b.ReportAllocs()
			for b.Loop() {
				if got, err := s.urlMap(b.Context(), nil, false, find); err != nil || len(got) != size {
					b.Fatalf("生成私有地址失败 %v", err)
				}
			}
		})
	}
}

func TestUploadURLMaps(t *testing.T) {
	for _, backend := range []constant.Backend{constant.MySQL, constant.PostgreSQL} {
		t.Run(string(backend), func(t *testing.T) {
			ctx := t.Context()
			db := testdb.Open(t, backend)
			db.NamingStrategy = schema.NamingStrategy{NoLowerCase: true}
			store, err := repo.Open(ctx, repo.StoreConfig{Backend: backend, Client: testdb.Client{Primary: db}})
			if err != nil {
				t.Fatal(err)
			}
			rows := []model.Record{
				{ID: 1, BucketType: "public", ObjectKey: "a/origin #1", WatermarkObjectKey: "a/display ?1", Status: model.Pending},
				{ID: 2, BucketType: "private", ObjectKey: "b/origin #2", WatermarkObjectKey: "b/display ?2", Status: model.Success},
				{ID: 3, BucketType: "public", ObjectKey: "plain.jpg", Status: model.Success},
			}
			if err := store.Create(ctx, rows); err != nil {
				t.Fatal(err)
			}
			private, err := ossx.New(ossx.Config{
				Name:            "url-map",
				Region:          "cn-shanghai",
				Bucket:          "private-bucket",
				Endpoint:        "http://127.0.0.1",
				AccessKeyID:     "test-id",
				AccessKeySecret: "test-secret",
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = private.Close() })
			const cdn = "https://cdn.example.com/assets/"
			cfg := &Config{
				PublicBucketCDN:         cdn,
				PrivateBucketURLExpires: new(90 * time.Second),
				Scenes:                  map[string]Scene{"small": {MaxSize: 1024}, "large": {MaxSize: 8192}},
			}
			uploads, err := NewUploads(store, &UploadBuckets{config: cfg, services: bucketServices{private: &Service{oss: private}}})
			if err != nil || uploads.MaxDirectUploadSize() != 8192 || cfg.PublicBucketCDN != cdn {
				t.Fatalf("初始化上传服务失败或修改了源配置 %v", err)
			}
			ids := []uint64{2, 1, 3, 1, 99}
			var queries int
			var sql string
			if err := db.Callback().Query().After("gorm:query").Register("test:count_url_map_queries", func(tx *gorm.DB) {
				sql = tx.Statement.SQL.String()
				queries++
			}); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name       string
				resolve    func(context.Context, []uint64) (map[uint64]string, error)
				publicURL  string
				privateKey string
			}{
				{"display", uploads.DisplayURLMap, cdn + "a/display%20%3F1", "b/display ?2"},
				{"origin", uploads.OriginURLMap, cdn + "a/origin%20%231", "b/origin #2"},
				{"display on master", uploads.DisplayURLMapOnMaster, cdn + "a/display%20%3F1", "b/display ?2"},
				{"origin on master", uploads.OriginURLMapOnMaster, cdn + "a/origin%20%231", "b/origin #2"},
			} {
				t.Run(tc.name, func(t *testing.T) {
					before := queries
					got, err := tc.resolve(ctx, ids)
					if err != nil || len(got) != 3 || got[1] != tc.publicURL || got[3] != cdn+"plain.jpg" {
						t.Fatalf("批量结果数量或公有 URL 不符，返回 %d 项，错误 %v", len(got), err)
					}
					if strings.Contains(sql, "*") || strings.Contains(sql, "created_at") ||
						strings.Contains(sql, "watermark_object_key") != strings.HasPrefix(tc.name, "display") {
						t.Fatalf("地址查询列不符合用途 %s", sql)
					}
					u, err := url.Parse(got[2])
					if err != nil || u.Path != "/private-bucket/"+tc.privateKey || u.Query().Get("x-oss-expires") != "90" || u.Query().Get("x-oss-signature") == "" {
						t.Fatal("私有 URL 的对象路径、签名或有效期不符")
					}
					canceled, cancel := context.WithCancel(ctx)
					cancel()
					if empty, err := tc.resolve(canceled, nil); err != nil || empty == nil || len(empty) != 0 {
						t.Fatalf("空输入应直接返回空 map，错误 %v", err)
					}
					if reads := queries - before; reads != 1 {
						t.Fatalf("批量取地址及空输入合计查询了 %d 次，预期一次", reads)
					}
					if partial, err := tc.resolve(canceled, ids); !errors.Is(err, context.Canceled) || partial != nil {
						t.Fatalf("查询取消时应返回 nil 和原错误，得到 %v", err)
					}
				})
			}
			if err := private.Close(); err != nil {
				t.Fatal(err)
			}
			if partial, err := uploads.DisplayURLMap(ctx, ids); !errors.Is(err, ossx.ErrClosed) || partial != nil {
				t.Fatalf("私有签名失败时应整体返回错误，得到 %v", err)
			}
		})
	}
}

func TestUploadsWithLaggingReplica(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("HEAD /upload-bucket/files/lagged.json", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "7")
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client, err := ossx.New(ossx.Config{
		Name:            "confirm",
		Region:          "cn-shanghai",
		Bucket:          "upload-bucket",
		Endpoint:        server.URL,
		AccessKeyID:     "test-id",
		AccessKeySecret: "test-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })

	for _, backend := range []constant.Backend{constant.MySQL, constant.PostgreSQL} {
		t.Run(string(backend), func(t *testing.T) {
			ctx := t.Context()
			primaryDB := testdb.Open(t, backend)
			replicaDB := testdb.Open(t, backend)
			store, err := repo.Open(ctx, repo.StoreConfig{
				Backend: backend,
				Client: testdb.Client{
					Primary: primaryDB,
					Replica: replicaDB,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			replica, err := repo.Open(ctx, repo.StoreConfig{
				Backend: backend,
				Client:  testdb.Client{Primary: replicaDB},
			})
			if err != nil {
				t.Fatal(err)
			}
			const cdn = "https://cdn.example.com/assets"
			uploads := Uploads{
				store:   store,
				config:  Config{PublicBucketCDN: cdn},
				buckets: bucketServices{public: &Service{oss: client}},
			}
			records := []model.Record{
				{
					ObjectKey:          "files/lagged.json",
					WatermarkObjectKey: "files/lagged-display.json",
					Scene:              "files",
					BucketType:         "public",
					Status:             model.Pending,
				},
			}
			if err := store.Create(ctx, records); err != nil {
				t.Fatal(err)
			}
			id := records[0].ID
			req := model.OSSUploadConfirmRequest{Items: []model.OSSUploadConfirmItemRequest{{ID: id}}}
			if err := uploads.Confirm(ctx, req); err != nil {
				t.Fatalf("从库尚无记录时确认上传失败：%v", err)
			}
			ids := []uint64{id}
			if got, err := uploads.DisplayURLMap(ctx, ids); err != nil || got == nil || len(got) != 0 {
				t.Fatalf("从库尚无记录时应返回空 map，错误 %v", err)
			}
			if got, err := uploads.DisplayURLMapOnMaster(ctx, ids); err != nil || len(got) != 1 || got[id] != cdn+"/files/lagged-display.json" {
				t.Fatalf("从库尚无记录时应从主库返回水印地址，得到 %v, %v", got, err)
			}
			if got, err := uploads.OriginURLMapOnMaster(ctx, ids); err != nil || len(got) != 1 || got[id] != cdn+"/files/lagged.json" {
				t.Fatalf("从库尚无记录时应从主库返回原始地址，得到 %v, %v", got, err)
			}
			// 分别推进待确认记录和确认状态，模拟两次写入之间的复制延迟。
			if err := replica.Create(ctx, records); err != nil {
				t.Fatal(err)
			}
			if err := uploads.Confirm(ctx, req); !errors.Is(err, ErrState) {
				t.Fatalf("从库仍为待确认时重复确认应返回 ErrState，得到 %v", err)
			}
			if got, err := uploads.AllCompleted(ctx, "files", []uint64{id}); got || err != nil {
				t.Fatalf("从库仍为待确认时 AllCompleted 得到 %v, %v", got, err)
			}
			want := cdn + "/files/lagged-display.json"
			if got, err := uploads.DisplayURLMap(ctx, ids); err != nil || got[id] != want {
				t.Fatalf("从库记录待确认时仍应返回对象地址，错误 %v", err)
			}
			if err := replica.Confirm(ctx, records); err != nil {
				t.Fatal(err)
			}
			if got, err := uploads.AllCompleted(ctx, "files", ids); err != nil || !got {
				t.Fatalf("从库确认状态追平后 AllCompleted 得到 %v, %v", got, err)
			}
		})
	}
}

// 使用同一批公有对象对比完整记录、完成状态和下载地址所需的查询成本。
func BenchmarkUploadReads(b *testing.B) {
	ctx := b.Context()
	db := testdb.Open(b, constant.MySQL)
	store, err := repo.Open(ctx, repo.StoreConfig{Backend: constant.MySQL, Client: testdb.Client{Primary: db}})
	if err != nil {
		b.Fatal(err)
	}
	records := make([]model.Record, 100)
	ids := make([]uint64, len(records))
	for i := range records {
		key := fmt.Sprintf("files/20260101/%032d.json", i)
		records[i] = model.Record{Scene: "files", BucketType: "public", ObjectKey: key, WatermarkObjectKey: "wm/" + key, Status: model.Success}
	}
	if err := store.Create(ctx, records); err != nil {
		b.Fatal(err)
	}
	for i := range records {
		ids[i] = records[i].ID
	}
	s := Uploads{store: store, config: Config{PublicBucketCDN: "https://cdn.example.com"}}
	b.Run("Find", func(b *testing.B) {
		for b.Loop() {
			if rows, err := store.Find(ctx, ids); err != nil || len(rows) != len(ids) {
				b.Fatalf("读取完整记录失败 %v", err)
			}
		}
	})
	b.Run("AllCompleted", func(b *testing.B) {
		for b.Loop() {
			if ok, err := s.AllCompleted(ctx, "files", ids); err != nil || !ok {
				b.Fatalf("校验失败 %v", err)
			}
		}
	})
	b.Run("OriginURLMap", func(b *testing.B) {
		for b.Loop() {
			if urls, err := s.OriginURLMap(ctx, ids); err != nil || len(urls) != len(ids) {
				b.Fatalf("获取地址失败 %v", err)
			}
		}
	})
}
