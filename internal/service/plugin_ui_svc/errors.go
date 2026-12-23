package plugin_ui_svc

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/agentre-hub/agentre/pkg/pluginspec"
	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// 本包的错误文字都会进日志：不带来源地址、git 输出与清单内容。
var (
	errInvalidRequest   = errors.New("invalid plugin source request")
	errUnavailable      = errors.New("plugin source unavailable")
	errChecksumMismatch = errors.New("plugin archive checksum mismatch")
	errPreviewStale     = errors.New("plugin source changed since preview")
	errStorageFull      = errors.New("plugin UI storage quota exceeded")

	// ErrInvalidHash 表示请求的 sha256 不是 64 位小写十六进制。
	ErrInvalidHash = errors.New("invalid plugin UI file sha256")
	// ErrFileNotFound 表示当前账号下不存在该界面文件。
	ErrFileNotFound = errors.New("plugin UI file not found")
)

// ManifestError 表示取到的内容不是一个合法的插件，Problem 指出是哪一项。
type ManifestError struct {
	Problem syncwire.PluginManifestProblem
}

func (e *ManifestError) Error() string { return "invalid plugin manifest" }

func manifestProblem(path, field, detail string) *ManifestError {
	return &ManifestError{Problem: syncwire.PluginManifestProblem{Path: path, Field: field, Detail: detail}}
}

// specProblem 把清单解析的错误换成 ManifestError；file 是没有指明文件时的那一份清单。
func specProblem(err error, file string) *ManifestError {
	var spec *pluginspec.SpecError
	if !errors.As(err, &spec) {
		if errors.Is(err, fs.ErrNotExist) {
			return manifestProblem(file, "", "file does not exist")
		}
		return manifestProblem(file, "", "unreadable")
	}
	path := spec.Path
	if path == "" || filepath.IsAbs(path) {
		path = file
	}
	detail := spec.Sentinel.Error()
	// 绝对路径是服务端的临时目录，与插件作者无关。
	if spec.Detail != "" && !strings.HasPrefix(spec.Detail, "/") {
		detail += ": " + spec.Detail
	}
	return manifestProblem(path, spec.Field, detail)
}
