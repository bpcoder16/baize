package scaffold

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProject(t *testing.T) {
	for _, tc := range []struct {
		name                string
		resources, services []string
		files               map[string]string
		absent              []string
	}{
		{
			name: "default",
			files: map[string]string{
				"go.mod":                "module shop\n",
				"main.go":               `"shop/bootstrap"`,
				"bootstrap/service.go":  "return nil",
				"bootstrap/resource.go": "return nil",
				"conf.example/app.yaml": `appName: "shop"`,
			},
			absent: []string{
				"internal/infra", "internal/nats", "internal/http",
				"internal/model", "internal/repository",
				"openapi", "errorcode", "conf.example/gin.yaml", "conf.example/http.yaml",
			},
		},
		{
			name:     "http only",
			services: []string{"http"},
			files: map[string]string{
				"bootstrap/service.go":             `"shop/internal/http/router"`,
				"openapi/v1.go":                    "@title shop",
				"Makefile":                         "OPENAPI_MODULES ?= v1",
				"conf.example/gin.yaml":            "",
				"conf.example/http.yaml":           "",
				"internal/model/request/.gitkeep":  "",
				"internal/model/response/.gitkeep": "",
			},
			absent: []string{"internal/model/entity", "internal/repository"},
		},
		{
			name:      "mysql only",
			resources: []string{"mysql"},
			files: map[string]string{
				"bootstrap/resource.go":           `mysqlboot.Instances(mysql.DefaultResourceName)`,
				"bootstrap/service.go":            "return nil",
				"internal/infra/mysql/db.go":      `const DefaultResourceName = "default"`,
				"conf.example/mysql.default.yaml": "",
				"internal/model/entity/.gitkeep":  "",
				"internal/repository/.gitkeep":    "",
			},
			absent: []string{
				"internal/infra/redis", "internal/infra/mysql/.gitkeep",
				"internal/model/request", "internal/model/response",
				"internal/http", "openapi", "errorcode", "conf.example/gin.yaml", "conf.example/http.yaml",
			},
		},
		{
			name: "user", resources: []string{"mysql:biucards", "redis:biucards", "mysql:archive"},
			services: []string{"http", "cron"},
			files: map[string]string{
				"bootstrap/resource.go":           `mysqlboot.Instances(mysql.BiucardsResourceName, mysql.ArchiveResourceName)`,
				"conf.example/mysql.archive.yaml": "", "conf.example/redis.biucards.yaml": "",
				"internal/infra/mysql/db.go":    "func BiucardsMasterDB",
				"internal/infra/redis/.gitkeep": "",
				"bootstrap/service.go":          "cronboot.Service", "internal/http/router/http.go": "",
				"conf.example/cron.yaml": "jobs: []",
			},
		},
		{
			name: "mysql identifiers",
			resources: []string{
				"mysql:_default",
				"mysql",
				"mysql:read-replica",
				"mysql:read_replica",
				"mysql:42",
				"mysql:_",
			},
			files: map[string]string{
				"bootstrap/resource.go":      `mysqlboot.Instances(mysql.Default2ResourceName, mysql.DefaultResourceName, mysql.ReadReplicaResourceName, mysql.ReadReplica2ResourceName, mysql.Instance42ResourceName, mysql.InstanceResourceName)`,
				"internal/infra/mysql/db.go": `mysqlx.Named(ReadReplica2ResourceName).SlaveDB(ctx)`,
			},
		},
		{
			name:      "nats publisher only",
			resources: []string{"nats"},
			files: map[string]string{
				"internal/nats/publisher/.gitkeep": "",
				"conf.example/nats.default.yaml":   "",
			},
			absent: []string{
				"internal/nats/router", "internal/nats/consumer", "conf.example/nats-register.default.yaml",
				"internal/model", "internal/repository",
			},
		},
		{
			name:      "worker",
			resources: []string{"nats"},
			services:  []string{"nats-consumer:default"},
			files: map[string]string{
				"bootstrap/service.go":                    `ConsumerService("default", natsrouter.JetStream, natsrouter.Core)`,
				"conf.example/nats-register.default.yaml": "",
				"internal/nats/router/registry.go":        "package router",
				"internal/nats/consumer/.gitkeep":         "",
				"internal/nats/publisher/.gitkeep":        "",
				"internal/infra/nats/.gitkeep":            "",
				"README.md":                               "internal/nats/router/registry.go",
			},
			absent: []string{"internal/http", "internal/consumer", "openapi", "conf.example/gin.yaml"},
		},
		{
			name: "realtime", services: []string{"realtime:app", "realtime:admin"},
			files: map[string]string{
				"conf.example/realtime.admin.yaml": "127.0.0.1:8890", "conf.example/realtime.app.yaml": "127.0.0.1:8889",
				"internal/realtime/server.go": "Authenticate",
			},
		},
		{
			name:      "mixed Elasticsearch versions",
			resources: []string{"elasticsearch-v7:primary", "elasticsearch-v9:search", "elasticsearch-v7:archive"},
			files: map[string]string{
				"bootstrap/resource.go":                   `elasticsearchboot.Instances(v7.Named("primary"), v9.Named("search"), v7.Named("archive"))`,
				"conf.example/elasticsearch.archive.yaml": "", "conf.example/elasticsearch.search.yaml": "",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opt := Options{Name: "shop", Resources: tc.resources, Services: tc.services}
			p, err := newProject(opt)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err = p.render(dir, "../../../..", "v0.2.15"); err != nil {
				t.Fatal(err)
			}
			for path, want := range tc.files {
				b, err := os.ReadFile(filepath.Join(dir, path))
				if err != nil || !strings.Contains(string(b), want) {
					t.Errorf("%s missing %q: %v", path, want, err)
				}
			}
			for _, path := range tc.absent {
				if _, err := os.Stat(filepath.Join(dir, path)); !os.IsNotExist(err) {
					t.Errorf("unexpected %s (%v)", path, err)
				}
			}
			placeholder, err := os.ReadFile(filepath.Join(dir, "internal/service/.gitkeep"))
			if err != nil || len(placeholder) != 0 {
				t.Fatalf("expected an empty internal/service/.gitkeep, got %q (%v)", placeholder, err)
			}
		})
	}
}

func TestGORMResourceDirectories(t *testing.T) {
	for _, resource := range []string{"postgresql", "sqlite", "clickhouse"} {
		t.Run(resource, func(t *testing.T) {
			p, err := newProject(Options{Name: "shop", Resources: []string{resource}})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := p.render(dir, "../../../..", "v0.2.15"); err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{"internal/model/entity/.gitkeep", "internal/repository/.gitkeep"} {
				if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
					t.Errorf("%s: %v", file, err)
				}
			}
		})
	}
}

func TestInvalidSelection(t *testing.T) {
	for _, o := range []Options{
		{Name: "../escape"}, {Name: "control"}, {Name: "bad path"},
		{Name: "app", Resources: []string{"unknown"}}, {Name: "app", Resources: []string{"mysql:a/b"}},
		{Name: "app", Resources: []string{"redis", "redis:default"}}, {Name: "app", Services: []string{"cron:a"}},
		{Name: "app", Services: []string{"http", "http"}}, {Name: "app", Services: []string{"nats-consumer:orders"}, Resources: []string{"nats:other"}},
	} {
		if _, err := newProject(o); err == nil {
			t.Errorf("accepted %+v", o)
		}
	}
}

func TestCreateFailureLeavesDestinationIntact(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOMODCACHE", t.TempDir())
	opt := Options{Name: "worker"}
	if err := Create(t.Context(), dir, "v0.0.0", opt); err == nil {
		t.Fatal("expected module download failure")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("partial project after error: %v %v", entries, err)
	}
	if err := os.Mkdir(filepath.Join(dir, opt.Name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := Create(t.Context(), dir, "v0.0.0", opt); err == nil || !strings.Contains(err.Error(), "目标已存在") {
		t.Fatalf("existing directory: %v", err)
	}
}
