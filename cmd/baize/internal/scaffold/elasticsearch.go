package scaffold

import (
	"path"
	"strconv"
	"strings"
)

func (p *project) addElasticsearch(groups []instanceGroup) {
	// 各主版本共用注册表和配置文件前缀。先保留所有原名，再为跨版本同名实例分配注册名。
	namesInUse := make(map[string]int)
	for _, group := range groups {
		for _, name := range group.names {
			namesInUse[strings.ToLower(name)]++
		}
	}

	p.ResourceImports = append(p.ResourceImports, baizeModule+"/bootstrap/elasticsearchboot")
	calls := make([]string, 0, len(groups))
	for _, group := range groups {
		version := path.Base(group.spec.boot)
		versionPrefix := strings.ToUpper(version)
		instances := namedInstances(group.names)
		for i := range instances {
			instance := &instances[i]
			if namesInUse[strings.ToLower(instance.Name)] > 1 {
				base := version + "-" + instance.Name
				instance.Name = base
				for suffix := 2; namesInUse[strings.ToLower(instance.Name)] != 0; suffix++ {
					instance.Name = base + strconv.Itoa(suffix)
				}
				namesInUse[strings.ToLower(instance.Name)] = 1
			}
			instance.Prefix = versionPrefix + instance.Prefix
			p.configs = append(p.configs, configFile{sample: group.spec.sample, name: "elasticsearch." + instance.Name})
		}
		p.ElasticsearchInstances = append(p.ElasticsearchInstances, instances...)
		p.ResourceImports = append(p.ResourceImports, baizeModule+"/bootstrap/"+group.spec.boot)
		args := namedInstanceArguments("elasticsearch", instances)
		calls = append(calls, version+".Named("+strings.Join(args, ", ")+")")
	}
	p.ResourceCalls = append(p.ResourceCalls, "elasticsearchboot.Instances("+strings.Join(calls, ", ")+")")
}
