// Package drainprobe 读取部署控制脚本维护的本机摘流标记。
package drainprobe

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Ready 在标记不存在时允许接流。control 在部署根目录以实际程序名启动进程，
// 即使打包时自定义了 BINARY_NAME，探针和控制脚本也使用同一目录。
func Ready() bool {
	marker := filepath.Join("status", filepath.Base(os.Args[0]), "drain")
	_, err := os.Lstat(marker)
	return errors.Is(err, fs.ErrNotExist)
}
