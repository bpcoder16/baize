// Package scaffold 生成独立的 Baize 宿主工程。
package scaffold

import (
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bpcoder16/baize/internal/namepart"
	"golang.org/x/mod/module"
)

const baizeModule = "github.com/bpcoder16/baize"

// Options 声明要生成的项目及其启动组件。
type Options struct {
	Name      string   // 同时用于项目目录、Go 模块和二进制。
	Resources []string // 格式为“类型[:实例名]”，实例名省略时使用 default。
	Services  []string // 按类型选择服务，命名服务使用“类型:实例名”。列表为空时按一次性任务装配。
}

// resourceSpec 将 CLI 资源选项映射到启动装配包和示例配置。
// Elasticsearch 各主版本使用不同的 selector，共用同一个资源步骤。
type resourceSpec struct {
	selector   string // --resource 接受的类型名，例如 elasticsearch-v8。
	Kind       string // 启动清单中的资源类型，也是实例配置的文件名前缀。
	boot       string // 相对于 Baize bootstrap 的装配包路径。
	sample     string // Baize conf.example 中的模板文件名，省略 .yaml 后缀。
	TypeName   string // 客户端注释中的类型名，也是数据库会话入口的前缀。
	ClientPath string // 相对于 Pixiu infra 的客户端包路径。留空时使用数据库模板并生成仓储会话。
}

var resourceTypes = []resourceSpec{
	{"mysql", "mysql", "mysqlboot", "mysql.default", "MySQL", ""},
	{"redis", "redis", "redisboot", "redis.default", "Redis", "redisx"},
	{"nats", "nats", "natsboot", "nats.default", "NATS", "natsx"},
	{"httpcall", "httpcall", "httpcallboot", "httpcall.default", "HTTP 下游", "httpcall"},
	{"postgresql", "postgresql", "postgresqlboot", "postgresql.default", "PostgreSQL", ""},
	{"clickhouse", "clickhouse", "clickhouseboot", "clickhouse.default", "ClickHouse", ""},
	{"sqlite", "sqlite", "sqliteboot", "sqlite.default", "SQLite", ""},
	{"elasticsearch-v7", "elasticsearch", "elasticsearchboot/v7", "elasticsearch.default", "Elasticsearch", "elasticsearchx"},
	{"elasticsearch-v8", "elasticsearch", "elasticsearchboot/v8", "elasticsearch.default", "Elasticsearch", "elasticsearchx"},
	{"elasticsearch-v9", "elasticsearch", "elasticsearchboot/v9", "elasticsearch.default", "Elasticsearch", "elasticsearchx"},
	{"aliyunossx", "aliyunossx", "aliyunossboot", "aliyunossx.default", "OSS", "aliyun/ossx"},
	{"aliyunstsx", "aliyunstsx", "aliyunstsboot", "aliyunstsx.oss", "STS", "aliyun/stsx"},
	{"aliyunesx", "aliyunesx", "aliyunesboot", "aliyunesx.search-control", "阿里云 ES 管理端", "aliyun/esx"},
}

type resourceInstances struct {
	resourceSpec
	Instances []namedInstance
}

func (r resourceInstances) ClientPackage() string { return path.Base(r.ClientPath) }

func (r resourceInstances) SingleDB() bool {
	return r.Kind == "clickhouse" || r.Kind == "sqlite"
}

// serviceSpec 定义 CLI 支持的服务类型及其参数校验规则。
type serviceSpec struct {
	kind     string // --service 接受的服务类型名，也是独立模板的目录名。
	named    bool   // 为 true 时必须指定实例名，为 false 时省略实例名。
	requires string // 依赖的资源类型。非空时必须选择同名资源实例。
}

var serviceTypes = []serviceSpec{
	{"http", false, ""},
	{"cron", false, ""},
	{"pprof", false, ""},
	{"prometheus", false, ""},
	{"nats-consumer", true, "nats"},
	{"realtime", true, ""},
}

func ResourceChoices() string {
	var names []string
	for _, r := range resourceTypes {
		names = append(names, r.selector)
	}
	return strings.Join(names, ", ")
}

func ServiceChoices() string {
	var names []string
	for _, s := range serviceTypes {
		name := s.kind
		if s.named {
			name += ":<实例>"
		}
		if s.requires != "" {
			name += " (需要 " + s.requires + ":<同名实例>)"
		}
		names = append(names, name)
	}
	return strings.Join(names, ", ")
}

// configFile 描述如何从 Baize 的配置示例生成项目配置。
type configFile struct {
	sample string // Baize conf.example 中的模板文件名，省略 .yaml 后缀。
	name   string // 生成到项目 conf.example 中的文件名，省略 .yaml 后缀。
	port   int    // 分配给 Realtime 实例的监听端口，仅用于 Realtime 配置。
}

// realtimeInstance 让网关和应用配置共用脚手架分配的端口。
type realtimeInstance struct {
	namedInstance
	Port int
}

// project 汇总校验后的项目选项和生成文件所需的数据。
type project struct {
	Options                               // 项目名和传入的组件选项。
	dirs              []string            // 需要写入 .gitkeep 的预留目录。
	ResourceKinds     []string            // 去重后的资源类型，保留首次出现的顺序。
	Features          map[string]bool     // 已选的资源和服务类型，用于按需生成代码和文件。
	ResourceImports   []string            // 资源装配需要导入的 Go 包路径。
	ResourceCalls     []string            // 写入启动清单的资源构造调用。
	Databases         []resourceInstances // 按类型生成数据库访问函数和仓储会话。
	clients           []resourceInstances // 每类资源生成一份命名客户端访问文件。
	RealtimeInstances []realtimeInstance  // 生成 Realtime 实例的工厂、路由和访问函数。
	ServiceNames      []string            // 服务在启动清单中的名称，命名服务带实例名。
	ServiceCalls      []string            // 写入启动清单的服务构造调用。
	configs           []configFile        // 按选择生成的组件配置。
}

func newProject(o Options) (*project, error) {
	if !namepart.Valid(o.Name) || o.Name[0] == '-' || !filepath.IsLocal(o.Name) {
		return nil, fmt.Errorf("无效的项目名 %q", o.Name)
	}
	// 项目名同时用于部署包的 bin/ 和 Go 模块导入路径。
	if strings.EqualFold(o.Name, "control") || strings.EqualFold(o.Name, "supervise") {
		return nil, fmt.Errorf("项目名 %q 与部署包的程序名冲突", o.Name)
	}
	switch o.Name {
	case "vendor", "go", "toolchain", "all", "std", "cmd":
		return nil, fmt.Errorf("项目名 %q 在 Go 模块或包路径中有特殊含义", o.Name)
	}
	if err := module.CheckImportPath(o.Name); err != nil {
		return nil, err
	}
	p := &project{
		Options:  o,
		Features: make(map[string]bool),
		dirs: []string{
			"internal/constant",
			"internal/service",
		},
	}
	resources, err := p.selectResources(o.Resources)
	if err != nil {
		return nil, err
	}
	if err = p.selectServices(o.Services, resources); err != nil {
		return nil, err
	}
	if len(p.Databases) != 0 {
		p.dirs = append(p.dirs, "internal/model/entity")
	}
	if p.Features["http"] {
		p.dirs = append(p.dirs,
			"internal/model/request",
			"internal/model/response",
		)
	}
	if p.Features["cron"] {
		p.dirs = append(p.dirs, "internal/cron/handler")
	}
	if p.Features["nats"] {
		p.dirs = append(p.dirs, "internal/nats/publisher")
	}
	if p.Features["nats-consumer"] {
		p.dirs = append(p.dirs, "internal/nats/consumer")
	}
	if p.Features["realtime"] {
		p.dirs = append(p.dirs, "internal/realtime/handler")
	}
	return p, nil
}

type instanceGroup struct {
	spec  resourceSpec
	names []string
}

func (p *project) selectResources(selection []string) (map[string]string, error) {
	groups := make(map[string][]instanceGroup)
	resourceReferences := make(map[string]string)
	selectedNames := make(map[string]bool)
	for _, raw := range selection {
		selector, name, named := strings.Cut(raw, ":")
		if !named {
			name = "default"
		}
		i := slices.IndexFunc(resourceTypes, func(r resourceSpec) bool {
			return r.selector == selector
		})
		if i < 0 || !namepart.Valid(name) {
			return nil, fmt.Errorf("无效的资源 %q，可选 %s", raw, ResourceChoices())
		}
		r := resourceTypes[i]
		key := r.selector + "." + name
		// 生成物可能在不区分大小写的文件系统上使用。
		folded := strings.ToLower(key)
		if selectedNames[folded] {
			return nil, fmt.Errorf("资源配置重名 %q", key)
		}
		selectedNames[folded] = true
		// 同版本 ES 声明合并到首次出现的组，组内保留实例的输入顺序。
		variants := groups[r.Kind]
		groupIndex := slices.IndexFunc(variants, func(group instanceGroup) bool { return group.spec == r })
		if groupIndex < 0 {
			groupIndex = len(variants)
			variants = append(variants, instanceGroup{spec: r})
		}
		variants[groupIndex].names = append(variants[groupIndex].names, name)
		groups[r.Kind] = variants
		if !slices.Contains(p.ResourceKinds, r.Kind) {
			p.ResourceKinds = append(p.ResourceKinds, r.Kind)
		}
		p.Features[r.Kind] = true
		if r.Kind != "elasticsearch" {
			p.configs = append(p.configs, configFile{sample: r.sample, name: r.Kind + "." + name})
		}
	}
	for _, kind := range p.ResourceKinds {
		if kind == "elasticsearch" {
			p.addElasticsearch(groups[kind])
			continue
		}
		group := groups[kind][0]
		boot := group.spec.boot
		p.ResourceImports = append(p.ResourceImports, baizeModule+"/bootstrap/"+boot)
		resource := resourceInstances{resourceSpec: group.spec, Instances: namedInstances(group.names)}
		if resource.ClientPath == "" {
			p.Databases = append(p.Databases, resource)
		} else {
			p.clients = append(p.clients, resource)
		}
		args := namedInstanceArguments(kind, resource.Instances)
		for i, name := range group.names {
			resourceReferences[kind+":"+name] = args[i]
		}
		p.ResourceCalls = append(p.ResourceCalls, formatResourceCall(path.Base(boot)+".Instances", args))
	}
	return resourceReferences, nil
}

func realtimePort(index int) int {
	port := 8881 + index
	// 始终为 pprof 和 Prometheus 保留端口，增减这两项不影响 Realtime 的分配。
	if port >= 18880 {
		port += 2
	}
	return port
}

func (p *project) selectServices(selection []string, resourceReferences map[string]string) error {
	realtimePrefixes := map[string]bool{"default": true}
	for _, raw := range selection {
		kind, name, named := strings.Cut(raw, ":")
		i := slices.IndexFunc(serviceTypes, func(s serviceSpec) bool {
			return s.kind == kind
		})
		if i < 0 || serviceTypes[i].named != named || named && !namepart.Valid(name) {
			return fmt.Errorf("无效的服务 %q，可选 %s", raw, ServiceChoices())
		}
		if slices.ContainsFunc(p.ServiceNames, func(s string) bool {
			return strings.EqualFold(s, raw)
		}) {
			return fmt.Errorf("服务重名 %q", raw)
		}
		dep := serviceTypes[i].requires
		resourceReference := resourceReferences[dep+":"+name]
		if dep != "" && resourceReference == "" {
			return fmt.Errorf("%s 需要 --resource %s:%s", raw, dep, name)
		}
		p.ServiceNames = append(p.ServiceNames, raw)
		p.Features[kind] = true
		var call string
		switch kind {
		case "http":
			call = `httpboot.Gin(router.Register,
	ginx.OpenAPIModule{Name: "v1", Title: "V1"},
)`
			p.configs = append(p.configs, configFile{sample: "http", name: "http"}, configFile{sample: "gin", name: "gin"})
		case "cron":
			call = "cronboot.Service(cronrouter.Registry)"
			p.configs = append(p.configs, configFile{sample: "cron", name: "cron"})
		case "pprof", "prometheus":
			call = kind + "boot.Service()"
			p.configs = append(p.configs, configFile{sample: kind, name: kind})
		case "nats-consumer":
			call = fmt.Sprintf("natsboot.ConsumerService(%s, natsrouter.JetStream, natsrouter.Core)", resourceReference)
			p.configs = append(p.configs, configFile{sample: "nats-register.default", name: "nats-register." + name})
		case "realtime":
			port := realtimePort(len(p.RealtimeInstances))
			if port > 65535 {
				return fmt.Errorf("Realtime 实例超过可分配的端口数")
			}
			// 路由文件名使用小写前缀，避免大小写不敏感的文件系统上重名。
			instance := nextInstance(name, realtimePrefixes, true)
			p.RealtimeInstances = append(p.RealtimeInstances, realtimeInstance{namedInstance: instance, Port: port})
			call = fmt.Sprintf("realtimeboot.Service(realtimeinfra.%sName, realtime.New%sServer)", instance.Prefix, instance.Prefix)
			p.configs = append(p.configs, configFile{sample: "realtime.app", name: "realtime." + name, port: port})
		}
		p.ServiceCalls = append(p.ServiceCalls, call)
	}
	return nil
}
