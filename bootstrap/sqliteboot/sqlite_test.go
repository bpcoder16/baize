package sqliteboot

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bpcoder16/pixiu/infra/sqlitex"
	"github.com/bpcoder16/pixiu/lifecycle"
	"github.com/bpcoder16/pixiu/logit"
)

func TestNamedDatabases(t *testing.T) {
	// Pixiu 的命名注册表关闭后不能重开，每组启动与回收在独立进程验证。
	mode := os.Getenv("BAIZE_SQLITE_BOOT_TEST")
	if mode == "" {
		for _, mode := range []string{"success", "second-fails"} {
			t.Run(mode, func(t *testing.T) {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNamedDatabases$")
				cmd.Env = append(os.Environ(), "BAIZE_SQLITE_BOOT_TEST="+mode)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			})
		}
		return
	}
	dir := t.TempDir()
	memory, err := os.ReadFile(filepath.Join("..", "..", "conf.example", "sqlite.default.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	file := "dsn: 'file:" + filepath.Join(dir, "local.db") + `?_fk=1&_journal=DELETE&_sync=NORMAL&_timeout=100'
foreignKeys: false
journalMode: WAL
synchronous: FULL
busyTimeout: 1250ms
slowThreshold: 1h
`
	if mode == "second-fails" {
		file = "dsn: ':memory:'\njournalMode: WAL\n"
	}
	for name, data := range map[string]string{
		"memory": string(memory),
		"file":   file,
		"shared": `dsn: "file:cache?mode=memory&cache=shared"
pool: {maxOpenConns: 2, maxIdleConns: 2}
logSQL: false
slowThreshold: 1h`,
		"slow": `dsn: ":memory:"
logSQL: false
interpolateSQL: true
slowThreshold: 1ns`,
	} {
		if writeErr := os.WriteFile(filepath.Join(dir, "sqlite."+name+".yaml"), []byte(data), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	var resources lifecycle.Stack
	defer resources.Close()
	err = Instances("memory", "file", "shared", "slow").Init(dir, &resources)
	if mode == "second-fails" {
		if err == nil || !strings.Contains(err.Error(), "sqlite.file.yaml") {
			t.Fatalf("应报告失败实例的文件名，实际为 %v", err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		db := sqlitex.Named("file").DB(t.Context())
		for key, want := range map[string]string{
			"foreign_keys": "0", "journal_mode": "wal", "synchronous": "2", "busy_timeout": "1250",
		} {
			var got string
			if err := db.Raw("PRAGMA " + key).Row().Scan(&got); err != nil || got != want {
				t.Errorf("显式配置应覆盖 DSN: %s = %q, want %q, err = %v", key, got, want, err)
			}
		}
		if _, statErr := os.Stat(filepath.Join(dir, "local.db")); statErr != nil {
			t.Fatal(statErr)
		}
		t.Run("shared-memory", checkSharedMemory)
		t.Run("sql-logging", checkSQLLogging)
	}
	db := sqlitex.Named("memory").DB(t.Context())
	var value int
	if queryErr := db.Raw("SELECT 1").Scan(&value).Error; queryErr != nil || value != 1 {
		t.Fatalf("内存实例查询失败: %v", queryErr)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr := resources.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if pingErr := pool.PingContext(t.Context()); pingErr == nil {
		t.Fatal("资源栈未关闭已创建的连接池")
	}
}

func checkSharedMemory(t *testing.T) {
	ctx := t.Context()
	pool, err := sqlitex.Named("shared").DB(ctx).DB()
	if err != nil {
		t.Fatal(err)
	}
	if got := pool.Stats().MaxOpenConnections; got != 2 {
		t.Fatalf("最大连接数 = %d，期望 2", got)
	}
	// 占用建表连接，确保查询通过另一条物理连接读取同一内存库。
	conn, err := pool.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
		if got := pool.Stats().Idle; got != 2 {
			t.Errorf("空闲连接数 = %d，期望 2", got)
		}
	}()
	if _, err := conn.ExecContext(ctx, "CREATE TABLE probe AS SELECT 42 AS value"); err != nil {
		t.Fatal(err)
	}
	var value int
	if err := pool.QueryRowContext(ctx, "SELECT value FROM probe").Scan(&value); err != nil || value != 42 {
		t.Fatalf("跨连接读取共享内存库: %d, %v", value, err)
	}
}

func checkSQLLogging(t *testing.T) {
	var buf bytes.Buffer
	logger := logit.MustNew(logit.OptEncoder(logit.DefaultJSONEncoder), logit.OptWriter(logit.NewWriter(&buf)))
	previous := logit.Default()
	logit.SetDefault(logger)
	t.Cleanup(func() {
		logit.SetDefault(previous)
		_ = logit.Close(logger)
	})
	for _, tc := range []struct{ name, level, sql string }{
		{"file", "INFO", "SELECT ?"},
		{"shared", "", ""},
		{"slow", "WARN", "probe-value"},
	} {
		buf.Reset()
		var value string
		if err := sqlitex.Named(tc.name).DB(t.Context()).Raw("SELECT ?", "probe-value").Scan(&value).Error; err != nil {
			t.Fatal(err)
		}
		if tc.level == "" {
			if buf.Len() != 0 {
				t.Errorf("关闭普通 SQL 日志后仍有输出: %s", buf.String())
			}
			continue
		}
		var record struct {
			Level   string
			Details struct{ SQL string } `json:"downstream_details"`
		}
		if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
			t.Fatalf("%s 日志解析失败: %v", tc.name, err)
		}
		if record.Level != tc.level || !strings.Contains(record.Details.SQL, tc.sql) {
			t.Errorf("%s 日志级别或参数插值不符: %s", tc.name, buf.String())
		}
	}
}
