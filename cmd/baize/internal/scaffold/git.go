package scaffold

import (
	"context"
	"fmt"
	"os/exec"
	"slices"
	"strings"
)

func initGitRepository(ctx context.Context, dir string) error {
	query := exec.CommandContext(ctx, "git", "rev-parse", "--local-env-vars")
	query.Dir = dir
	queryOutput, queryErr := query.Output()
	if queryErr != nil {
		return fmt.Errorf("读取 Git 仓库环境变量: %w", queryErr)
	}

	// 从父仓库的 Git hook 等环境启动时，子命令仍只操作新项目。
	localVars := strings.Fields(string(queryOutput))
	env := slices.DeleteFunc(query.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(localVars, name)
	})

	for _, args := range [][]string{
		{"init", "--initial-branch=main"},
		// 此时目录中只有脚手架文件，保留可能被用户全局忽略规则排除的占位文件。
		{"add", "--all", "--force"},
		{"commit", "-m", "初始化完成 Baize 骨架代码"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = env
		if commandOutput, commandErr := cmd.CombinedOutput(); commandErr != nil {
			return fmt.Errorf("git %s: %w\n%s", args[0], commandErr, strings.TrimSpace(string(commandOutput)))
		}
	}
	return nil
}
