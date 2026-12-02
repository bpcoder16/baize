package scaffold

import (
	"go/token"
	"strconv"
	"strings"
)

type databaseInstance struct {
	Name   string
	Prefix string
}

func databaseInstances(names []string) []databaseInstance {
	// Default 始终留给名为 default 的实例。其他名称转换后重名时按声明顺序加后缀。
	used := map[string]bool{"Default": true}
	instances := make([]databaseInstance, 0, len(names))
	for _, name := range names {
		parts := strings.FieldsFunc(name, func(r rune) bool {
			return r == '-' || r == '_'
		})
		for i, part := range parts {
			parts[i] = strings.ToUpper(part[:1]) + part[1:]
		}
		prefix := strings.Join(parts, "")
		if !token.IsExported(prefix) {
			prefix = "Instance" + prefix
		}
		if name != "default" {
			prefix = reservePrefix(used, prefix)
		}
		instances = append(instances, databaseInstance{Name: name, Prefix: prefix})
	}
	return instances
}

func reservePrefix(used map[string]bool, base string) string {
	prefix := base
	for suffix := 2; used[prefix]; suffix++ {
		prefix = base + strconv.Itoa(suffix)
	}
	used[prefix] = true
	return prefix
}

type sessionInstance struct {
	databaseInstance
	Kind     string
	TypeName string
}

func (p *project) selectSessions(groups map[string][]instanceGroup) {
	// 优先保留 MySQL 主从访问函数的实例前缀，再按资源类型的声明顺序分配。
	for _, instance := range p.MySQLInstances {
		p.SessionInstances = append(p.SessionInstances, sessionInstance{instance, "mysql", "MySQL"})
	}
	typeNames := map[string]string{
		"postgresql": "PostgreSQL",
		"sqlite":     "SQLite",
		"clickhouse": "ClickHouse",
	}
	for _, kind := range p.ResourceKinds {
		typeName, ok := typeNames[kind]
		if !ok {
			continue
		}
		p.SessionDrivers = append(p.SessionDrivers, kind)
		for _, instance := range databaseInstances(groups[kind][0].names) {
			p.SessionInstances = append(p.SessionInstances, sessionInstance{instance, kind, typeName})
		}
	}

	// 先保留原有名称，避免带数据库类型的备用名称占用其他实例的名称。
	used := make(map[string]bool)
	var conflicts []*sessionInstance
	for i := range p.SessionInstances {
		instance := &p.SessionInstances[i]
		if used[instance.Prefix] {
			conflicts = append(conflicts, instance)
		}
		used[instance.Prefix] = true
	}
	for _, instance := range conflicts {
		instance.Prefix = reservePrefix(used, instance.TypeName+instance.Prefix)
	}
}
