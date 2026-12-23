package scaffold

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

//go:embed templates
var templates embed.FS

func writeFile(dir, name string, data []byte) error {
	dest := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		return err
	}
	return os.WriteFile(dest, data, 0644)
}

func (p *project) render(dir, baizeDir, version string) error {
	// 从目标版本的模块读取示例配置和 Go 指令，保持配置键与依赖一致。
	mod, err := os.ReadFile(filepath.Join(baizeDir, "go.mod"))
	if err != nil {
		return err
	}
	bm, err := modfile.ParseLax("go.mod", mod, nil)
	if err != nil {
		return err
	}
	if bm.Go == nil {
		return fmt.Errorf("Baize go.mod 缺少 Go 版本")
	}
	gomod := fmt.Sprintf("module %s\n\ngo %s\n\nrequire %s %s\n", p.Name, bm.Go.Version, baizeModule, version)
	if writeErr := writeFile(dir, "go.mod", []byte(gomod)); writeErr != nil {
		return writeErr
	}
	for _, file := range append([]configFile{{sample: "app", name: "app"}}, p.configs...) {
		data, configErr := os.ReadFile(filepath.Join(baizeDir, "conf.example", file.sample+".yaml"))
		if configErr != nil {
			return configErr
		}
		content := string(data)
		switch file.sample {
		case "app":
			content, configErr = replaceSetting(content, `appName: "example"`, "appName: "+strconv.Quote(p.Name))
		case "realtime.app":
			content, configErr = replaceSetting(content, "127.0.0.1:8889", fmt.Sprintf("127.0.0.1:%d", file.port))
			if configErr == nil {
				content, configErr = replaceSetting(content, `"/ws/app"`, strconv.Quote("/ws/"+strings.TrimPrefix(file.name, "realtime.")))
			}
		}
		if configErr != nil {
			return fmt.Errorf("%s.yaml: %w", file.sample, configErr)
		}
		if writeErr := writeFile(dir, "conf.example/"+file.name+".yaml", []byte(content)); writeErr != nil {
			return writeErr
		}
	}
	for _, name := range p.dirs {
		if writeErr := writeFile(dir, name+"/.gitkeep", nil); writeErr != nil {
			return writeErr
		}
	}
	if renderErr := p.renderTree(dir, "base"); renderErr != nil {
		return renderErr
	}
	if p.Features["http"] || p.Features["realtime"] {
		// 网关文件与示例配置取自同一版本，随应用打包、单独部署。
		source := os.DirFS(filepath.Join(baizeDir, "build/service/openresty"))
		doc, err := fs.ReadFile(source, "README.md")
		if err != nil {
			return err
		}
		if err := writeFile(dir, "deploy/openresty/README.md", doc); err != nil {
			return err
		}
		// 沿用 Qilin 示例的目录结构，只替换路径中的项目名，公共配置和探针清单由网关维护。
		for _, name := range []string{
			"conf.d/10-example-service.conf",
			"conf.d/baize/example-service/upstream.conf",
			"conf.d/baize/example-service/location.conf",
			"lua/lib/example-service/healthcheck.lua",
		} {
			dest := strings.ReplaceAll(name, "example-service", p.Name)
			if err := renderFile(source, dir, name+".tmpl", "deploy/openresty/"+dest, p); err != nil {
				return err
			}
		}
	}
	for _, database := range p.Databases {
		group, file := "database", "db.go"
		switch database.Kind {
		case "clickhouse":
			group, file = "clickhouse", "client.go"
		case "sqlite":
			group = "sqlite"
		}
		src := path.Join("templates", group, file+".tmpl")
		dest := path.Join("internal/infra", database.Kind, file)
		if renderErr := renderFile(templates, dir, src, dest, database); renderErr != nil {
			return renderErr
		}
	}
	if len(p.Databases) != 0 {
		if renderErr := p.renderTree(dir, "sessions"); renderErr != nil {
			return renderErr
		}
	}
	for _, client := range p.clients {
		src := "templates/client/client.go.tmpl"
		if client.Kind == "redis" || client.Kind == "httpcall" {
			src = path.Join("templates", client.Kind, "client.go.tmpl")
		}
		dest := path.Join("internal/infra", client.Kind, "client.go")
		if renderErr := renderFile(templates, dir, src, dest, client); renderErr != nil {
			return renderErr
		}
	}
	for _, s := range serviceTypes {
		// pprof 已由基础模板装配，配置也已复制，无需生成独立的业务代码。
		if !p.Features[s.kind] || s.kind == "pprof" {
			continue
		}
		if renderErr := p.renderTree(dir, s.kind); renderErr != nil {
			return renderErr
		}
	}
	for _, instance := range p.RealtimeInstances {
		stem := strings.ToLower(instance.Prefix)
		// 保留实例名及 Go 符号，只给 Windows 设备名对应的路由文件添加后缀。
		if module.CheckFilePath(stem+".go") != nil {
			stem += "_handlers"
		}
		dest := path.Join("internal/realtime/router", stem+".go")
		if renderErr := renderFile(templates, dir, "templates/realtime-router/handlers.go.tmpl", dest, instance); renderErr != nil {
			return renderErr
		}
	}
	return nil
}

// 仅规范化项目名前缀，保留实例名以区分 foo-bar 和 foo_bar。
func (p *project) UpstreamPrefix() string {
	return strings.ReplaceAll(p.Name, "-", "_")
}

func formatResourceCall(name string, args []string) string {
	if len(args) <= 1 {
		return name + "(" + strings.Join(args, ", ") + ")"
	}
	return name + "(\n" + strings.Join(args, ",\n") + ",\n)"
}

func replaceSetting(content, from, to string) (string, error) {
	if strings.Count(content, from) != 1 {
		return "", fmt.Errorf("示例配置需要唯一的 %q", from)
	}
	return strings.Replace(content, from, to, 1), nil
}

func (p *project) renderTree(dir, group string) error {
	root := path.Join("templates", group)
	return fs.WalkDir(templates, root, func(src string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		dest := strings.TrimSuffix(strings.TrimPrefix(src, root+"/"), ".tmpl")
		if dest == "gitignore" {
			dest = ".gitignore"
		}
		return renderFile(templates, dir, src, dest, p)
	})
}

func renderFile(source fs.FS, dir, src, dest string, values any) error {
	data, err := fs.ReadFile(source, src)
	if err != nil {
		return err
	}
	t, err := template.New(src).Delims("[[", "]]").Parse(string(data))
	if err != nil {
		return err
	}
	var out bytes.Buffer
	if executeErr := t.Execute(&out, values); executeErr != nil {
		return executeErr
	}
	data = out.Bytes()
	if strings.HasSuffix(dest, ".go") {
		data, err = format.Source(data)
		if err != nil {
			return fmt.Errorf("格式化 %s: %w", dest, err)
		}
	}
	return writeFile(dir, dest, data)
}
