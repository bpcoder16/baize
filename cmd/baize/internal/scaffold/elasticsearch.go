package scaffold

import (
	"path"
	"strings"
)

func (p *project) addElasticsearch(groups []instanceGroup) {
	p.ResourceImports = append(p.ResourceImports, baizeModule+"/bootstrap/elasticsearchboot")
	calls := make([]string, 0, len(groups))
	for _, group := range groups {
		version := path.Base(group.spec.boot)
		versionPrefix := strings.ToUpper(version)
		instances := namedInstances(group.names)
		for i := range instances {
			instance := &instances[i]
			// 固定注册名和配置文件名，使它们在单版本与混合版本项目中一致。
			instance.Name = version + "-" + instance.Name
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
