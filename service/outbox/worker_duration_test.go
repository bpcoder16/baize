package outbox_test

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bpcoder16/baize/constant"
	"github.com/bpcoder16/baize/internal/testdb"
	model "github.com/bpcoder16/baize/model/outbox"
	repo "github.com/bpcoder16/baize/repository/outbox"
	"github.com/bpcoder16/baize/service/outbox"
	"github.com/bpcoder16/pixiu/infra/sqlitex"
	"github.com/bpcoder16/pixiu/logit"
	"gorm.io/gorm"
)

// 仅用 SQLite 模拟单线程补偿，沿用 PostgreSQL 的任务列映射，不验证行锁语义。
type retryTestDialect struct{ gorm.Dialector }

func (retryTestDialect) Name() string { return "postgres" }

func pendingRetryStore(t testing.TB, count int) (*repo.Store, *gorm.DB) {
	t.Helper()
	client, err := sqlitex.New(sqlitex.Config{Name: "retry", DSN: ":memory:"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	db := client.DB(t.Context())
	if err := db.Table("baize_outbox").AutoMigrate(&model.Record{}); err != nil {
		t.Fatal(err)
	}
	// 分批备数，避免全量任务切片抬高压测进程的内存峰值。
	const batch = 200
	for start := 0; start < count; start += batch {
		records := make([]model.Record, min(batch, count-start))
		for i := range records {
			records[i] = model.Record{
				ID:           int64(start + i + 1),
				HandlerType:  constant.NatsJetStream,
				ResourceName: "events",
				Status:       constant.OutboxPending,
				Payload:      []byte("message"),
			}
		}
		if err := db.Table("baize_outbox").Create(&records).Error; err != nil {
			t.Fatal(err)
		}
	}
	db.Dialector = retryTestDialect{db.Dialector}
	store, err := repo.OpenExisting(t.Context(), repo.StoreConfig{
		Backend: constant.PostgreSQL,
		Client:  testdb.Client{Primary: db},
		// 固定在清理窗口的第一个小时，确保任意时段运行都覆盖清理查询。
		Location: time.FixedZone("cleanup", (2-time.Now().UTC().Hour())*3600),
	})
	if err != nil {
		t.Fatal(err)
	}
	return store, db
}

// 只统计汇总字段，不编码或保存整份日志，避免测试自身持有每条消息的数据。
type retryDurationCounter struct {
	logit.Logger
	sql, publish int
}

func (c *retryDurationCounter) Output(_ context.Context, _ logit.Level, _ int, _ string, fields ...logit.Field) {
	for _, f := range fields {
		switch {
		case strings.HasPrefix(f.Key, "SQLite_retry_"):
			c.sql++
		case strings.HasPrefix(f.Key, "publish_"):
			c.publish++
		}
	}
}

func countRetryDurations(ctx context.Context) (sql, publish int) {
	counter := &retryDurationCounter{Logger: logit.Default()}
	logit.SetDefault(counter)
	defer logit.SetDefault(counter.Logger)
	logit.InfoDuration(ctx, "RetryPending")
	return counter.sql, counter.publish
}

func retryLiveHeap() int64 {
	// 连续两次 GC 减少临时对象池对留存量的影响。
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}

func TestRetryPendingDurationRetention(t *testing.T) {
	const count = 10000
	for _, mode := range []string{"without_timing", "cron_timing"} {
		t.Run(mode, func(t *testing.T) {
			store, _ := pendingRetryStore(t, count)
			var published int
			var at1k, at5k int64
			worker := newWorker(t, store, func(ctx context.Context, d model.Delivery) error {
				published++
				if d.ID != int64(published) {
					t.Fatalf("第 %d 条任务 ID = %d", published, d.ID)
				}
				// 模拟 Pixiu PublishJetStream 每次出站登记一条耗时。
				logit.AddDownstreamDurationAuto(ctx, "publish", time.Millisecond)
				switch published {
				case 1000:
					at1k = retryLiveHeap()
				case 5000:
					at5k = retryLiveHeap()
				}
				return nil
			})

			round := logit.NewContextScope(t.Context())
			if mode == "cron_timing" {
				round = logit.NewDurationScope(round)
			}
			before := retryLiveHeap()
			if err := worker.RetryPending(round, 200); err != nil {
				t.Fatal(err)
			}
			if published != count {
				t.Fatalf("实际补偿 %d 条，期望 %d 条", published, count)
			}
			// 先测仍持有整轮上下文时的堆，再汇总，避免把汇总时的排序与复制计入。
			live := retryLiveHeap()
			sqlCount, publishCount := countRetryDurations(round)
			round = nil
			released := retryLiveHeap()
			t.Logf("补偿 %d 条，整轮保留 SQL 耗时 %d 条、发布耗时 %d 条", published, sqlCount, publishCount)
			t.Logf("GC 后堆增量（字节） 1k=%d 5k=%d 10k=%d 释放整轮上下文后=%d 回落=%d",
				at1k-before, at5k-before, live-before, released-before, live-released)

			// 堆大小受运行时波动影响，用整轮上下文中的条目数判断是否累积。
			if sqlCount != 0 || publishCount != 0 {
				t.Errorf("整轮上下文仍保留补偿明细，SQL=%d，发布=%d", sqlCount, publishCount)
			}
		})
	}
}

func TestRetryPendingIsolatesAttemptAndCleanupTimings(t *testing.T) {
	store, db := pendingRetryStore(t, 3)
	// 让刚补偿成功的任务立即符合清理条件，按每批一条触发多批删除。
	if err := db.Table("baize_outbox").Where("id > 0").Update("created_at", time.Now().AddDate(0, 0, -31)).Error; err != nil {
		t.Fatal(err)
	}
	// 分页和清理都只查询 ID，其中清理会加行锁。等 GORM 的 Trace 完成后再检查耗时。
	var queries []context.Context
	var scans, cleanups int
	if err := db.Callback().Query().After("gorm:query").Register("test:outbox_id_queries", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]int64); !ok {
			return
		}
		ctx := tx.Statement.Context
		queries = append(queries, ctx)
		if _, locked := tx.Statement.Clauses["FOR"]; locked {
			cleanups++
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second {
				t.Error("清理批次应保留 3 秒超时")
			}
		} else {
			scans++
		}
	}); err != nil {
		t.Fatal(err)
	}
	round := logit.NewRequestScope(t.Context(), "retry-round")
	logit.AddDownstreamDurationAuto(round, "publish", time.Millisecond)
	published := 0
	worker := newWorker(t, store, func(ctx context.Context, d model.Delivery) error {
		published++
		logit.AddDownstreamDurationAuto(ctx, "publish", time.Millisecond)
		// 回写在发布之后。此时只应看到本条的持锁读取和发布。
		if sql, pub := countRetryDurations(ctx); sql != 1 || pub != 1 {
			t.Errorf("任务 %d 耗时未隔离，SQL=%d，发布=%d", d.ID, sql, pub)
		}
		return nil
	})
	if err := worker.RetryPending(round, 1); err != nil {
		t.Fatal(err)
	}
	var remaining int64
	if err := db.Table("baize_outbox").Count(&remaining).Error; err != nil {
		t.Fatal(err)
	}
	if published != 3 || remaining != 0 {
		t.Fatalf("应发布并清理全部 3 条任务，实际发布 %d 条、剩余 %d 条", published, remaining)
	}
	if scans == 0 || cleanups == 0 {
		t.Fatalf("未覆盖分页和清理查询，分页=%d，清理=%d", scans, cleanups)
	}
	for _, ctx := range queries {
		if id, _ := logit.LogIDFromContext(ctx); id != "retry-round" {
			t.Errorf("分页或清理未保留整轮 logId，得到 %q", id)
		}
		if sql, _ := countRetryDurations(ctx); sql != 0 {
			t.Errorf("分页或清理无需汇总，仍登记了 %d 条 SQL 耗时", sql)
		}
	}
	if sql, pub := countRetryDurations(round); sql != 0 || pub != 1 {
		t.Errorf("整轮应只保留原有的发布耗时，SQL=%d，发布=%d", sql, pub)
	}
}

// 用 -benchtime=100000x 指定同一轮补偿的消息数，每次迭代对应一条任务。
func BenchmarkRetryPending(b *testing.B) {
	store, db := pendingRetryStore(b, b.N)
	published := 0
	worker, err := outbox.NewWorker(store, constant.NatsJetStream, testPublisher(func(ctx context.Context, d model.Delivery) error {
		published++
		if d.ID != int64(published) {
			b.Fatalf("第 %d 条任务 ID = %d", published, d.ID)
		}
		// 模拟 JetStream 发布耗时登记，排除消息服务器和网络波动。
		logit.AddDownstreamDurationAuto(ctx, "publish", time.Millisecond)
		return nil
	}))
	if err != nil {
		b.Fatal(err)
	}

	round := logit.NewDurationScope(logit.NewContextScope(b.Context()))
	before := retryLiveHeap()
	b.ReportAllocs()
	b.ResetTimer()
	err = worker.RetryPending(round, 200)
	b.StopTimer()
	if err != nil {
		b.Fatal(err)
	}
	// 在整轮上下文仍可达时测量留存，避免把数据库校验计入。
	live := retryLiveHeap()
	runtime.KeepAlive(round)
	b.ReportMetric(float64(live-before), "live-heap-delta-B")

	var succeeded int64
	if err := db.Table("baize_outbox").Where("status = ? AND attempts = ?", constant.OutboxSucceeded, 1).Count(&succeeded).Error; err != nil {
		b.Fatal(err)
	}
	if published != b.N || succeeded != int64(b.N) {
		b.Fatalf("期望补偿 %d 条，实际发布 %d 条、一次成功回写 %d 条", b.N, published, succeeded)
	}
}
