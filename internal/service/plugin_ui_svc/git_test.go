package plugin_ui_svc

import (
	"archive/tar"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tar 读到结束标记就停，git 却可能还在写后面补齐的零；不读完的话两边会互相等到超时。
func TestExtract_GivenGitIsStillPaddingTheArchive_ThenItSucceeds(t *testing.T) {
	dir := t.TempDir()
	archive := filepath.Join(dir, "tree.tar")
	file, err := os.Create(archive) //nolint:gosec // 测试自己的临时目录
	require.NoError(t, err)
	tw := tar.NewWriter(file)
	require.NoError(t, tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "plugin.json", Mode: 0o600, Size: 2}))
	_, err = tw.Write([]byte("{}"))
	require.NoError(t, err)
	require.NoError(t, tw.Close())
	require.NoError(t, file.Close())
	git := "#!/bin/sh\nset -e\ncat '" + archive + "'\nhead -c 1000000 /dev/zero\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "git"), []byte(git), 0o700)) //nolint:gosec // 要能执行
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	dst := filepath.Join(dir, "work", "plugin")
	require.NoError(t, os.MkdirAll(dst, 0o700))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	repo := &gitRepo{ctx: ctx, dir: dir, env: os.Environ(), limits: defaultLimits}
	require.NoError(t, repo.extract("c0ffee", "", dst))
	assert.FileExists(t, filepath.Join(dst, "plugin.json"))
}
