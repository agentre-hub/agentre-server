// Package providerkey 是供应商 API key 的应用层加密（规格 2026-11-25「组织成员与执行
// 位置解耦」›「凭据 › server」）：key 以 AES-256-GCM 加密后存进 sync_objects 的
// llm_provider 载荷，加密密钥来自 server 配置（server.provider_key_encryption_key），
// 不进数据库——只拿到库的人读不出任何一把 key。
//
// 存着的值带版本化信封 "enc:v1:" + base64(nonce || 密文)，于是明文与密文一眼可分：
// 升级迁移据此只加密还是明文的那些（幂等），读路径据此认出迁移之前的明文并原样交回。
//
// 密文绑定在它所属的（账号, 供应商同步标识）上（GCM 的附加数据）：把一段密文搬到另一个
// 账号或另一个供应商名下就打不开。否则拿到库的人可以把别人的密文推进自己的账号，再借
// 桌面端下行让 server 替他解开。
//
// 它住在 internal/pkg：sync_svc（上行加密、下行解密）、engine_svc（控制台读写）与升级
// 迁移用的是同一份实现，不 import 任何 service / repository。
package providerkey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
)

// sealedPrefix 是 v1 信封的前缀。换算法或换密钥编号时另起一个版本号，旧版本照旧可读。
const sealedPrefix = "enc:v1:"

// keySize 是 AES-256 的密钥长度。
const keySize = 32

var (
	// ErrNotConfigured：server 没配加密密钥，却要写入一把非空 key 或读出一段密文。
	// 不退回明文存储。
	ErrNotConfigured = errors.New("providerkey: encryption key is not configured")
	// ErrInvalidKey：配置里的加密密钥不是 base64 编码的 32 字节。
	ErrInvalidKey = errors.New("providerkey: encryption key must be 32 bytes, standard base64-encoded")
	// ErrUnopenable：这段密文用当前密钥打不开——密钥换了、密文被改过、或它不属于这个
	// （账号, 供应商）。
	ErrUnopenable = errors.New("providerkey: sealed value cannot be opened with the configured key")
)

// Ref 是一段密文所属的那个供应商：账号与它的同步标识（provider_key）。
type Ref struct {
	UserID int64
	SyncID string
}

func (r Ref) additionalData() []byte {
	return []byte("agentre-server/llm_provider/api_key\x00" + strconv.FormatInt(r.UserID, 10) + "\x00" + r.SyncID)
}

// Cipher 持有一把加密密钥。nil 表示 server 没配密钥：空值照常进出，非空的写入与
// 密文的读出都报 ErrNotConfigured。
type Cipher struct {
	aead cipher.AEAD
}

// ParseKey 从配置里的取值构造 Cipher：标准 base64 编码的 32 字节
// （`openssl rand -base64 32`）。空串（去掉首尾空白后）= 没配，返回 nil, nil。
// 错误里不回显取值。
func ParseKey(encoded string) (*Cipher, error) {
	encoded = strings.TrimSpace(encoded)
	if encoded == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != keySize {
		return nil, ErrInvalidKey
	}
	return New(key)
}

// New 用 32 字节的原始密钥构造 Cipher。
func New(key []byte) (*Cipher, error) {
	if len(key) != keySize {
		return nil, ErrInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("providerkey: new aes cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("providerkey: new gcm: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// IsSealed 报告 v 是不是一段本包写下的密文（带信封）。
func IsSealed(v string) bool {
	return strings.HasPrefix(v, sealedPrefix)
}

// Seal 把 plaintext 加密成带信封的密文，每次取新的随机 nonce。空串原样交回（没填 key
// 不需要密钥）。传进来的值一律当明文：长得像密文的值也会再加一层，打开后还原成那串
// 字面量。
func (c *Cipher) Seal(ref Ref, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if c == nil {
		return "", ErrNotConfigured
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("providerkey: read nonce: %w", err)
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), ref.additionalData())
	return sealedPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Open 解开 Seal 写下的密文。没有信封的值是升级迁移之前的明文，原样交回——它本来就是
// 那把 key。错误里不带密文或明文。
func (c *Cipher) Open(ref Ref, stored string) (string, error) {
	if !IsSealed(stored) {
		return stored, nil
	}
	if c == nil {
		return "", ErrNotConfigured
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, sealedPrefix))
	if err != nil || len(raw) < c.aead.NonceSize()+c.aead.Overhead() {
		return "", ErrUnopenable
	}
	nonce, body := raw[:c.aead.NonceSize()], raw[c.aead.NonceSize():]
	plain, err := c.aead.Open(nil, nonce, body, ref.additionalData())
	if err != nil {
		return "", ErrUnopenable
	}
	return string(plain), nil
}

var defaultCipher atomic.Pointer[Cipher]

// SetDefault 装配进程内的那一份 Cipher，由 bootstrap.RegisterDefaults 按配置调用
// （没配密钥时装 nil）。
func SetDefault(c *Cipher) { defaultCipher.Store(c) }

// Default 交回 SetDefault 装的那一份；没装或没配密钥时是 nil。
func Default() *Cipher { return defaultCipher.Load() }
