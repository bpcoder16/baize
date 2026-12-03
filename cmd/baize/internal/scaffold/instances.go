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
	return i.Prefix + "Client"
}

func namedInstances(names []string) []namedInstance {
	// Default 始终留给名为 default 的实例。其他名称转换后重名时按声明顺序加后缀。
	used := map[string]bool{"Default": true}
	instances := make([]namedInstance, 0, len(names))
	for _, name := range names {
		instances = append(instances, nextInstance(name, used, false))
	}
	return instances
}

func nextInstance(name string, used map[string]bool, foldCase bool) namedInstance {
	base := instancePrefix(name)
	key := base
	if foldCase {
		key = strings.ToLower(base)
	}
	suffix := ""
	if name != "default" {
		for n := 2; used[key+suffix]; n++ {
			suffix = strconv.Itoa(n)
		}
	}
	used[key+suffix] = true
	return namedInstance{Name: name, Prefix: base + suffix}
}

func instancePrefix(name string) string {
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
	return prefix
}

func namedInstanceArguments(kind string, instances []namedInstance) []string {
	args := make([]string, 0, len(instances))
	for _, instance := range instances {
		args = append(args, kind+"."+instance.Prefix+"ResourceName")
	}
	return args
}
