package guard

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// walkRepositoryFilesMatching 让守卫按自己的规则挑文件(多种扩展名、文件名或路径),
// 跳过构建产物、依赖目录与嵌套检出。
func walkRepositoryFilesMatching(root string, match func(rel string) bool, visit func(rel string, content []byte) error) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if skipGuardDir(root, path, entry) {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !match(rel) {
			return nil
		}
		content, err := os.ReadFile(path) //nolint:gosec // 守卫读的是自己从仓库根枚举出的源码。
		if err != nil {
			return err
		}
		return visit(rel, content)
	})
}

// skipGuardDir 说出哪些目录不进枚举:依赖与构建产物(node_modules、dist)之外,
// 点开头的目录与带 .git 标记的子目录是隔离工作区或另一个检出的根,里面的字节不属于本仓。
func skipGuardDir(root, path string, entry fs.DirEntry) bool {
	switch entry.Name() {
	case "node_modules", "dist":
		return true
	}
	if path == root {
		return false
	}
	if strings.HasPrefix(entry.Name(), ".") {
		return true
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}
