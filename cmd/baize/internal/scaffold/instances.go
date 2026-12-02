package scaffold

import (
	"go/token"
	"strconv"
	"strings"
)

type namedInstance struct {
	Name   string
	Prefix string
}

func (i namedInstance) ClientName() string {
	if i.Name == "default" {
		return "Client"
	}
	return i.Prefix + "Client"
}

func namedInstances(names []string) []namedInstance {
	// Default 始终留给名为 default 的实例。其他名称转换后重名时按声明顺序加后缀。
	used := map[string]bool{"Default": true}
	instances := make([]namedInstance, 0, len(names))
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
			base := prefix
			for suffix := 2; used[prefix]; suffix++ {
				prefix = base + strconv.Itoa(suffix)
			}
		}
		used[prefix] = true
		instances = append(instances, namedInstance{Name: name, Prefix: prefix})
	}
	return instances
}

func namedInstanceArguments(kind string, instances []namedInstance) []string {
	args := make([]string, 0, len(instances))
	for _, instance := range instances {
		args = append(args, kind+"."+instance.Prefix+"ResourceName")
	}
	return args
}
