// Package scaffold 生成独立的 Baize 宿主工程。
package scaffold

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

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
	selector     string // --resource 接受的类型名，例如 elasticsearch-v8。
	kind         string // 启动清单中的资源类型，也是实例配置的文件名前缀。
	boot         string // 相对于 Baize bootstrap 的装配包路径。
	sample       string // Baize conf.example 中的模板文件名，省略 .yaml 后缀。
	databaseType string // 非空时用于生成数据库访问函数和仓储会话。
}

var resourceTypes = []resourceSpec{
	{"mysql", "mysql", "mysqlboot", "mysql.default", "MySQL"},
	{"redis", "redis", "redisboot", "redis.default", ""},
	{"nats", "nats", "natsboot", "nats.default", ""},
	{"postgresql", "postgresql", "postgresqlboot", "postgresql.default", "PostgreSQL"},
	{"elasticsearch-v7", "elasticsearch", "elasticsearchboot/v7", "elasticsearch.default", ""},
	{"elasticsearch-v8", "elasticsearch", "elasticsearchboot/v8", "elasticsearch.default", ""},
	{"elasticsearch-v9", "elasticsearch", "elasticsearchboot/v9", "elasticsearch.default", ""},
	{"aliyunossx", "aliyunossx", "aliyunossboot", "aliyunossx.default", ""},
	{"aliyunstsx", "aliyunstsx", "aliyunstsboot", "aliyunstsx.oss", ""},
	{"aliyunesx", "aliyunesx", "aliyunesboot", "aliyunesx.search-control", ""},
}

// serviceSpec 定义 CLI 支持的服务类型及其参数校验规则。
type serviceSpec struct {
	kind     string // --service 接受的服务类型名。
	named    bool   // 为 true 时必须指定实例名，为 false 时省略实例名。
	requires string // 依赖的资源类型。非空时必须选择同名资源实例。
}

var serviceTypes = []serviceSpec{
	{"http", false, ""},
	{"cron", false, ""},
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

// project 汇总校验后的项目选项和生成文件所需的数据。
type project struct {
	Options                                   // 项目名和传入的组件选项。
	dirs                   []string           // 需要写入 .gitkeep 的预留目录。
	ResourceKinds          []string           // 去重后的资源类型，保留首次出现的顺序。
	Features               map[string]bool    // 已选的资源和服务类型，用于按需生成代码和文件。
	ResourceImports        []string           // 资源装配需要导入的 Go 包路径。
	ResourceCalls          []string           // 写入启动清单的资源构造调用。
	Databases              []databaseResource // 按类型生成数据库访问函数和仓储会话。
	RedisInstances         []namedInstance    // 生成 Redis 实例常量和客户端访问函数。
	NATSInstances          []namedInstance    // 生成 NATS 实例常量和客户端访问函数。
	ElasticsearchInstances []namedInstance    // 生成带主版本前缀的 Elasticsearch 客户端访问函数。
	AliyunOSSInstances     []namedInstance    // 生成 OSS 实例常量和客户端访问函数。
	AliyunSTSInstances     []namedInstance    // 生成 STS 实例常量和客户端访问函数。
	AliyunESInstances      []namedInstance    // 生成阿里云 ES 管理端实例常量和客户端访问函数。
	RealtimeInstances      []namedInstance    // 生成 Realtime 实例的工厂、路由和访问函数。
	ServiceNames           []string           // 服务在启动清单中的名称，命名服务带实例名。
	ServiceCalls           []string           // 写入启动清单的服务构造调用。
	configs                []configFile       // 按选择生成的组件配置。
}

var namePart = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func newProject(o Options) (*project, error) {
	if !namePart.MatchString(o.Name) || o.Name[0] == '-' || !filepath.IsLocal(o.Name) ||
		slices.Contains([]string{"control", "supervise"}, o.Name) {
		return nil, fmt.Errorf("无效的项目名 %q", o.Name)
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
		if i < 0 || !namePart.MatchString(name) {
			return nil, fmt.Errorf("无效的资源 %q，可选 %s", raw, ResourceChoices())
		}
		r := resourceTypes[i]
		key := r.selector + "." + name
		// 生成物可能在不区分大小写的文件系统上使用。
		if selectedNames[strings.ToLower(key)] {
			return nil, fmt.Errorf("资源配置重名 %q", key)
		}
		selectedNames[strings.ToLower(key)] = true
		// 同版本 ES 声明合并到首次出现的组，组内保留实例的输入顺序。
		variants := groups[r.kind]
		groupIndex := slices.IndexFunc(variants, func(group instanceGroup) bool { return group.spec == r })
		if groupIndex < 0 {
			groupIndex = len(variants)
			variants = append(variants, instanceGroup{spec: r})
		}
		variants[groupIndex].names = append(variants[groupIndex].names, name)
		groups[r.kind] = variants
		if !slices.Contains(p.ResourceKinds, r.kind) {
			p.ResourceKinds = append(p.ResourceKinds, r.kind)
		}
		p.Features[r.kind] = true
		if r.kind != "elasticsearch" {
			p.configs = append(p.configs, configFile{sample: r.sample, name: r.kind + "." + name})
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
		var args []string
		switch {
		case group.spec.databaseType != "":
			args = p.databaseArguments(group.spec, group.names)
		case kind == "redis":
			p.RedisInstances = namedInstances(group.names)
			args = namedInstanceArguments(kind, p.RedisInstances)
		case kind == "nats":
			p.NATSInstances = namedInstances(group.names)
			args = namedInstanceArguments(kind, p.NATSInstances)
		case kind == "aliyunossx":
			p.AliyunOSSInstances = namedInstances(group.names)
			args = namedInstanceArguments(kind, p.AliyunOSSInstances)
		case kind == "aliyunstsx":
			p.AliyunSTSInstances = namedInstances(group.names)
			args = namedInstanceArguments(kind, p.AliyunSTSInstances)
		case kind == "aliyunesx":
			p.AliyunESInstances = namedInstances(group.names)
			args = namedInstanceArguments(kind, p.AliyunESInstances)
		default:
			for _, name := range group.names {
				args = append(args, strconv.Quote(name))
			}
		}
		for i, name := range group.names {
			resourceReferences[kind+":"+name] = args[i]
		}
		p.ResourceCalls = append(p.ResourceCalls, formatResourceCall(path.Base(boot)+".Instances", args))
	}
	return resourceReferences, nil
}

func (p *project) selectServices(selection []string, resourceReferences map[string]string) error {
	port := 8889
	realtimePrefixes := map[string]bool{"default": true}
	for _, raw := range selection {
		kind, name, named := strings.Cut(raw, ":")
		i := slices.IndexFunc(serviceTypes, func(s serviceSpec) bool {
			return s.kind == kind
		})
		if i < 0 || serviceTypes[i].named != named || named && !namePart.MatchString(name) {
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
		case "nats-consumer":
			call = fmt.Sprintf("natsboot.ConsumerService(%s, natsrouter.JetStream, natsrouter.Core)", resourceReference)
			p.configs = append(p.configs, configFile{sample: "nats-register.default", name: "nats-register." + name})
		case "realtime":
			if port > 65535 {
				return fmt.Errorf("Realtime 实例超过可分配的端口数")
			}
			prefix := instancePrefix(name)
			// 路由文件名使用小写前缀，避免大小写不敏感的文件系统上重名。
			if name != "default" {
				for base, suffix := prefix, 2; realtimePrefixes[strings.ToLower(prefix)]; suffix++ {
					prefix = base + strconv.Itoa(suffix)
				}
			}
			realtimePrefixes[strings.ToLower(prefix)] = true
			p.RealtimeInstances = append(p.RealtimeInstances, namedInstance{Name: name, Prefix: prefix})
			call = fmt.Sprintf("realtimeboot.Service(realtimeinfra.%sName, realtime.New%sServer)", prefix, prefix)
			p.configs = append(p.configs, configFile{sample: "realtime.app", name: "realtime." + name, port: port})
			port++
		}
		p.ServiceCalls = append(p.ServiceCalls, call)
	}
	return nil
}
