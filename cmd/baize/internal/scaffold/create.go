package scaffold

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"golang.org/x/mod/module"
)

func goCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GOWORK=off")
	return cmd
}

// Create 在目标父目录暂存完整工程，依赖解析成功后一次性发布。
func Create(ctx context.Context, parent, version string, opts Options) (err error) {
	p, err := newProject(opts)
	if err != nil {
		return err
	}
	target := filepath.Join(parent, p.Name)
	if _, statErr := os.Lstat(target); statErr == nil {
		return fmt.Errorf("目标已存在 %s", target)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	if module.CanonicalVersion(version) != version || version == "" {
		return fmt.Errorf("当前 CLI 缺少可用的 Baize 模块版本，请通过 go install %s/cmd/baize@版本或提交 安装后重试", baizeModule)
	}
	if versionErr := module.Check(baizeModule, version); versionErr != nil {
		return versionErr
	}
	stage, err := os.MkdirTemp(parent, ".baize-new-")
	if err != nil {
		return err
	}
	defer func() {
		if cleanupErr := os.RemoveAll(stage); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("清理暂存目录 %q: %w", stage, cleanupErr))
		}
	}()
	// 暂存目录可能位于其他模块中。先建立模块边界，避免下载命令读写上级 go.sum。
	if writeErr := writeFile(stage, "go.mod", []byte("module "+p.Name+"\n")); writeErr != nil {
		return writeErr
	}
	cmd := goCommand(
		ctx,
		stage,
		"mod",
		"download",
		"-json",
		baizeModule+"@"+version,
	)
	cmd.Stderr = os.Stderr
	info, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("读取 Baize %s: %w\n%s", version, err, info)
	}
	var mod struct {
		Dir string
	}
	if decodeErr := json.Unmarshal(info, &mod); decodeErr != nil {
		return decodeErr
	}
	if mod.Dir == "" {
		return fmt.Errorf("无法定位 Baize %s 的模块目录", version)
	}
	if renderErr := p.render(stage, mod.Dir, version); renderErr != nil {
		return renderErr
	}
	tidy := goCommand(ctx, stage, "mod", "tidy")
	tidy.Stderr = os.Stderr
	if tidyErr := tidy.Run(); tidyErr != nil {
		return fmt.Errorf("go mod tidy: %w", tidyErr)
	}
	if gitErr := initGitRepository(ctx, stage); gitErr != nil {
		return gitErr
	}
	return os.Rename(stage, target)
}
