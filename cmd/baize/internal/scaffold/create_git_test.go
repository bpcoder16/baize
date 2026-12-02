package scaffold

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCreateGitRepository(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell fixture for the go command")
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is unavailable")
	}

	baizeDir, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	moduleInfo, err := json.Marshal(map[string]string{"Dir": baizeDir})
	if err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	fakeGo := `#!/bin/sh
set -eu
case "$1 $2" in
	"mod download") printf '%s\n' "$BAIZE_TEST_MODULE_INFO" ;;
	"mod tidy") printf 'test checksum\n' > go.sum ;;
	*) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(fakeGo), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("BAIZE_TEST_MODULE_INFO", string(moduleInfo))

	gitConfig := filepath.Join(t.TempDir(), "gitconfig")
	ignore := filepath.Join(t.TempDir(), "ignore")
	if err := os.WriteFile(ignore, []byte(".gitkeep\n"), 0644); err != nil {
		t.Fatal(err)
	}
	config := "[user]\n\tname = Baize Test\n\temail = baize@example.com\n[init]\n\tdefaultBranch = other\n[core]\n\texcludesFile = " + ignore + "\n"
	if err := os.WriteFile(gitConfig, []byte(config), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", gitConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	cleanEnv := os.Environ()

	t.Run("initial commit", func(t *testing.T) {
		git := func(dir string, args ...string) string {
			t.Helper()
			cmd := exec.CommandContext(t.Context(), gitPath, args...)
			cmd.Dir = dir
			cmd.Env = cleanEnv
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, output)
			}
			return strings.TrimSpace(string(output))
		}

		parent := t.TempDir()
		git(parent, "init")
		t.Setenv("GIT_DIR", filepath.Join(parent, ".git"))
		t.Setenv("GIT_WORK_TREE", parent)
		t.Setenv("GIT_INDEX_FILE", filepath.Join(parent, "parent-index"))

		if err := Create(t.Context(), parent, "v0.2.15", Options{Name: "shop"}); err != nil {
			t.Fatal(err)
		}
		project := filepath.Join(parent, "shop")
		if branch := git(project, "branch", "--show-current"); branch != "main" {
			t.Fatalf("branch = %q, want main", branch)
		}
		if subject := git(project, "log", "-1", "--format=%s"); subject != "初始化完成 Baize 骨架代码" {
			t.Fatalf("unexpected commit subject %q", subject)
		}
		if count := git(project, "rev-list", "--count", "HEAD"); count != "1" {
			t.Fatalf("commit count = %s, want 1", count)
		}
		for _, file := range []string{"go.mod", "go.sum", "main.go", "internal/service/.gitkeep"} {
			git(project, "cat-file", "-e", "HEAD:"+file)
		}
		if status := git(project, "status", "--porcelain"); status != "" {
			t.Fatalf("unexpected working tree changes: %s", status)
		}
		if branch := git(parent, "branch", "--show-current"); branch != "other" {
			t.Fatalf("unexpected parent branch %q", branch)
		}
		if _, err := os.Stat(filepath.Join(parent, "parent-index")); !os.IsNotExist(err) {
			t.Fatalf("parent index should be untouched: %v", err)
		}
	})

	t.Run("commit failure", func(t *testing.T) {
		hooks := t.TempDir()
		if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\necho fixture-rejected-commit >&2\nexit 1\n"), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(gitConfig, []byte(config+"\thooksPath = "+hooks+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		parent := t.TempDir()
		err := Create(t.Context(), parent, "v0.2.15", Options{Name: "shop"})
		if err == nil || !strings.Contains(err.Error(), "fixture-rejected-commit") {
			t.Fatalf("expected commit error, got %v", err)
		}
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 0 {
			t.Fatalf("project was published or staging directory was left behind: %v (%v)", entries, err)
		}
	})
}
