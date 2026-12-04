package providerkey

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// keyFileName 是自动生成的主密钥在数据目录下的文件名。
const keyFileName = "secret.key"

// SourceKind 说明主密钥从哪里来。
type SourceKind string

const (
	// SourceConfig：来自 server.encryption_key 配置或环境变量。
	SourceConfig SourceKind = "config"
	// SourceFile：来自数据目录下的 secret.key（自动生成或之前生成的）。
	SourceFile SourceKind = "file"
)

// Source 是主密钥的来源，后台概览据此显示「部署配置」还是「自动生成的密钥文件」。
// Path 只在 Kind == SourceFile 时有值。
type Source struct {
	Kind SourceKind
	Path string
}

// ErrKeyMissing：库里已经有密钥校验值，但配置和文件都找不到密钥。这时生成新密钥会让已有
// 密文永远打不开，所以直接失败。
var ErrKeyMissing = errors.New("providerkey: the database already has encrypted data for a key that is not configured")

// Resolve 按来源顺序确定主密钥：显式配置 → 数据目录下的 secret.key → 都没有且库里还没有
// 校验值时生成一把写进 secret.key（0600）。生成失败时不退化成「没有密钥」，而是报错说明
// 目录要可写或显式配置密钥。错误里只有路径，没有密钥内容。
func Resolve(configured string, old []string, dataDir string, hasCheck bool) (*Keys, Source, error) {
	path := filepath.Join(dataDir, keyFileName)
	if strings.TrimSpace(configured) != "" {
		keys, err := ParseKeys(configured, old...)
		if err != nil {
			return nil, Source{}, err
		}
		return keys, Source{Kind: SourceConfig}, nil
	}

	keys, found, err := loadKeyFile(path, old)
	if err != nil {
		return nil, Source{}, err
	}
	if found {
		return keys, Source{Kind: SourceFile, Path: path}, nil
	}
	if hasCheck {
		return nil, Source{}, fmt.Errorf("%w; restore %s or set server.encryption_key", ErrKeyMissing, path)
	}
	keys, err = generateKeyFile(path, old)
	if err != nil {
		return nil, Source{}, err
	}
	return keys, Source{Kind: SourceFile, Path: path}, nil
}

// loadKeyFile 读并解析主密钥文件。found=false 表示文件不存在（不是错误）。
func loadKeyFile(path string, old []string) (keys *Keys, found bool, err error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("providerkey: read key file %s: %w", path, err)
	}
	keys, err = ParseKeys(string(raw), old...)
	if err != nil {
		return nil, false, fmt.Errorf("providerkey: key file %s: %w", path, err)
	}
	if keys == nil {
		return nil, false, fmt.Errorf("providerkey: key file %s: %w", path, ErrInvalidKey)
	}
	return keys, true, nil
}

// generateKeyFile 生成一把随机主密钥并以 O_EXCL 写进 path：文件已经出现（另一个副本先写
// 下了）时读它，不覆盖。
func generateKeyFile(path string, old []string) (*Keys, error) {
	master := make([]byte, keySize)
	if _, err := rand.Read(master); err != nil {
		return nil, fmt.Errorf("providerkey: read random key: %w", err)
	}
	encoded := base64.StdEncoding.EncodeToString(master)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, keyWriteError(path, err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		keys, found, readErr := loadKeyFile(path, old)
		if readErr != nil {
			return nil, readErr
		}
		if !found {
			return nil, keyWriteError(path, fs.ErrNotExist)
		}
		return keys, nil
	}
	if err != nil {
		return nil, keyWriteError(path, err)
	}
	_, writeErr := f.WriteString(encoded + "\n")
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		// 半截文件下次会被当成无效密钥，删掉让下次重新生成。
		_ = os.Remove(path)
		return nil, keyWriteError(path, errors.Join(writeErr, closeErr))
	}

	keys, err := ParseKeys(encoded, old...)
	if err != nil {
		return nil, err
	}
	return keys, nil
}

// keyWriteError 说清出路：目录可写，或者显式配置密钥。
func keyWriteError(path string, err error) error {
	return fmt.Errorf("providerkey: cannot write key file %s; make the data directory writable or set server.encryption_key: %w", path, err)
}

var defaultSource atomic.Pointer[Source]

// SetDefaultSource 记下本次启动用的密钥来源，供后台概览显示（由启动装配调用）。
func SetDefaultSource(s Source) { defaultSource.Store(&s) }

// DefaultSource 交回 SetDefaultSource 记下的来源；没记过时是零值。
func DefaultSource() Source {
	if s := defaultSource.Load(); s != nil {
		return *s
	}
	return Source{}
}
