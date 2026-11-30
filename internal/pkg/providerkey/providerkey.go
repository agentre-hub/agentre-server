// Package providerkey 是供应商 API key 的应用层加密（规格 2026-11-25「组织成员与执行
// 位置解耦」›「凭据 › server」、2026-11-30「首个版本基线」›「加密密钥」）：key 以
// AES-256-GCM 加密后存进 sync_objects 的 llm_provider 载荷，加密密钥来自 server 配置
// （server.provider_key_encryption_key 与 provider_key_encryption_old_keys），不进
// 数据库——只拿到库的人读不出任何一把 key。
//
// 存着的值是 "enc:v1:" + 密钥编号 + ":" + base64(nonce || 密文)。编号由密钥单向算出，
// 启动检查据此认出「这段密文要的密钥没配」，轮换据此认出还在用旧密钥的内容。新密文只用
// 当前密钥，旧密钥只用来解密。没有信封的非空值不是本包写下的，按数据损坏处理。
//
// 密文绑定在它所属的（账号, 供应商同步标识）上（GCM 的附加数据）：把一段密文搬到另一个
// 账号或另一个供应商名下就打不开。否则拿到库的人可以把别人的密文推进自己的账号，再借
// 桌面端下行让 server 替他解开。
//
// 它住在 internal/pkg：sync_svc（上行加密、下行解密）与 engine_svc（控制台读写、启动
// 检查与重新加密）用的是同一份实现，不 import 任何 service / repository。
package providerkey

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
)

// sealedPrefix 是 v1 信封的前缀。换算法时另起一个版本号。
const sealedPrefix = "enc:v1:"

// keySize 是 AES-256 的密钥长度。
const keySize = 32

// keyIDBytes 是密钥编号的字节数，写进信封时是两倍长的小写十六进制。
const keyIDBytes = 8

// keyIDLabel 把「算编号」与「加密」这两种用途隔开：编号是以密钥为 HMAC 密钥对这个固定
// 标签算出的摘要的前几字节，反推不出密钥。
const keyIDLabel = "agentre-server/provider-key/key-id"

var (
	// ErrNotConfigured：server 没配加密密钥，却要写入一把非空 key 或读出一段密文。
	// 不退回明文存储。
	ErrNotConfigured = errors.New("providerkey: encryption key is not configured")
	// ErrInvalidKey：配置里的加密密钥不是 base64 编码的 32 字节。
	ErrInvalidKey = errors.New("providerkey: encryption key must be 32 bytes, standard base64-encoded")
	// ErrCurrentKeyMissing：配了旧密钥却没配当前密钥——没有一把能写新密文的密钥。
	ErrCurrentKeyMissing = errors.New("providerkey: old encryption keys are configured without a current key")
	// ErrUnopenable：存着的值解不出 key——它不是密文、信封残缺、所用的密钥没配、密文被
	// 改过，或它不属于这个（账号, 供应商）。
	ErrUnopenable = errors.New("providerkey: stored value cannot be opened with the configured keys")
)

// Ref 是一段密文所属的那个供应商：账号与它的同步标识（provider_key）。
type Ref struct {
	UserID int64
	SyncID string
}

func (r Ref) additionalData() []byte {
	return []byte("agentre-server/llm_provider/api_key\x00" + strconv.FormatInt(r.UserID, 10) + "\x00" + r.SyncID)
}

// Cipher 持有当前密钥与只用来解密的旧密钥。nil 表示 server 没配密钥：空值照常进出，
// 非空的写入与密文的读出都报 ErrNotConfigured。
type Cipher struct {
	// currentID 是当前密钥的编号；aeads 里除它以外都是旧密钥。
	currentID string
	aeads     map[string]cipher.AEAD
}

// ParseKey 从配置里的取值构造 Cipher：current 是当前密钥，old 是只用来解密的旧密钥，
// 都是标准 base64 编码的 32 字节（`openssl rand -base64 32`）。去掉首尾空白后为空的条目
// = 没配；全都没配时返回 nil, nil。与当前密钥相同的旧密钥不算旧密钥。错误里不回显取值。
func ParseKey(current string, old ...string) (*Cipher, error) {
	c := &Cipher{aeads: make(map[string]cipher.AEAD, 1+len(old))}
	for i, encoded := range append([]string{current}, old...) {
		encoded = strings.TrimSpace(encoded)
		if encoded == "" {
			continue
		}
		id, aead, err := parseKey(encoded)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			c.currentID = id
		}
		c.aeads[id] = aead
	}
	switch {
	case len(c.aeads) == 0:
		return nil, nil
	case c.currentID == "":
		return nil, ErrCurrentKeyMissing
	}
	return c, nil
}

func parseKey(encoded string) (id string, aead cipher.AEAD, err error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != keySize {
		return "", nil, ErrInvalidKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", nil, fmt.Errorf("providerkey: new aes cipher: %w", err)
	}
	aead, err = cipher.NewGCM(block)
	if err != nil {
		return "", nil, fmt.Errorf("providerkey: new gcm: %w", err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(keyIDLabel))
	return hex.EncodeToString(mac.Sum(nil)[:keyIDBytes]), aead, nil
}

// HasOldKeys 报告除了当前密钥之外还配没配旧密钥。
func (c *Cipher) HasOldKeys() bool { return c != nil && len(c.aeads) > 1 }

// hasKey 报告 keyID 是不是一把配置了的密钥（当前的或旧的）。
func (c *Cipher) hasKey(keyID string) bool {
	if c == nil {
		return false
	}
	_, ok := c.aeads[keyID]
	return ok
}

// splitEnvelope 把存着的值拆成密钥编号与正文。ok=false：它不是密文，或信封残缺到读不出
// 编号——两者都是数据损坏，与配了哪些密钥无关。
func splitEnvelope(stored string) (keyID, body string, ok bool) {
	rest, ok := strings.CutPrefix(stored, sealedPrefix)
	if !ok {
		return "", "", false
	}
	keyID, body, ok = strings.Cut(rest, ":")
	if !ok || len(keyID) != hex.EncodedLen(keyIDBytes) || strings.Trim(keyID, "0123456789abcdef") != "" {
		return "", "", false
	}
	return keyID, body, true
}

// IsSealed 报告 v 是不是一段本包写下的密文（带完整的信封）。
func IsSealed(v string) bool {
	_, _, ok := splitEnvelope(v)
	return ok
}

// Seal 用当前密钥把 plaintext 加密成带信封的密文，每次取新的随机 nonce。空串原样交回
// （没填 key 不需要密钥）。传进来的值一律当明文：长得像密文的值也会再加一层，打开后还原
// 成那串字面量。
func (c *Cipher) Seal(ref Ref, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if c == nil {
		return "", ErrNotConfigured
	}
	aead := c.aeads[c.currentID]
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("providerkey: read nonce: %w", err)
	}
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), ref.additionalData())
	return sealedPrefix + c.currentID + ":" + base64.StdEncoding.EncodeToString(sealed), nil
}

// Open 用信封里的编号所指的那把密钥解开 Seal 写下的密文。空串原样交回（没填 key）；别的
// 没有信封的值不是密文，报 ErrUnopenable 而不是把它当 key 交出去。错误里不带密文或明文。
func (c *Cipher) Open(ref Ref, stored string) (string, error) {
	if stored == "" {
		return "", nil
	}
	keyID, body, ok := splitEnvelope(stored)
	if !ok {
		return "", ErrUnopenable
	}
	if c == nil {
		return "", ErrNotConfigured
	}
	aead, ok := c.aeads[keyID]
	if !ok {
		return "", ErrUnopenable
	}
	raw, err := base64.StdEncoding.DecodeString(body)
	if err != nil || len(raw) < aead.NonceSize()+aead.Overhead() {
		return "", ErrUnopenable
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], ref.additionalData())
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
