// Package providerkey 持有 server 的主加密密钥，并按用途派生子密钥（规格 2026-11-25
// 「组织成员与执行位置解耦」›「凭据 › server」、2026-12-03「加密密钥」）：主密钥来自
// server 配置（server.encryption_key 与 encryption_old_keys），不进数据库——只拿到库
// 的人读不出任何一把 key。
//
// 每种用途（目前是供应商 API key）用 HKDF-SHA256 从主密钥派生出自己的 32 字节子密钥，
// 一段密文只在派生它的用途下打得开。密文以 AES-256-GCM 加密后存进 sync_objects 的
// llm_provider 载荷。
//
// 存着的值是 "enc:v1:" + 密钥编号 + ":" + base64(nonce || 密文)。编号由主密钥单向算出
// （与用途无关），启动检查据此认出「这段密文要的密钥没配」，轮换据此认出还在用旧主密钥
// 的内容。新密文只用当前密钥，旧密钥只用来解密。没有信封的非空值不是本包写下的，按数据
// 损坏处理。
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
	"crypto/hkdf"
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

// keyIDLabel 把「算编号」与「加密」这两种用途隔开：编号是以主密钥为 HMAC 密钥对这个固定
// 标签算出的摘要的前几字节，反推不出密钥。
const keyIDLabel = "agentre-server/provider-key/key-id"

// hkdfInfoPrefix 是子密钥派生时的用途标签前缀：info = 前缀 + 用途名。
const hkdfInfoPrefix = "agentre-server/"

// keyCheckPurpose 是「密钥校验值」这一用途的标签：它只用来算校验值，不加密任何数据。
const keyCheckPurpose Purpose = "key-check"

// checkValueLabel 是校验值的摘要消息，与用途标签分开写：前者是 HMAC 的消息，后者是
// HKDF 的 info，混用会让两个用途的取值能互相对上。
const checkValueLabel = "agentre-server/key-check"

// Purpose 是一类加密用途。同一把主密钥按用途派生不同子密钥，一段密文只在派生它的用途下
// 打得开。
type Purpose string

// PurposeProviderAPIKey 是供应商 API key 落库前的加密用途。
const PurposeProviderAPIKey Purpose = "provider-api-key"

// PurposeGitUpstreamToken 是托管 git 仓库上游访问令牌落库前的加密用途。
const PurposeGitUpstreamToken Purpose = "git-upstream-token"

// PurposeAutomationWebhook 是自动化 Webhook 的地址 token 与签名密钥落库前的加密用途。
// 与供应商 key 各用一条子密钥：拿到其中一段密文的人推不出另一条用途下的任何东西。
const PurposeAutomationWebhook Purpose = "automation-webhook"

// 密文的**对象类别**：同一个用途下，不同类别的密文互不相通（它进 GCM 的附加数据）。
const (
	// RefObjectProviderAPIKey 是供应商 key 的对象类别，也是 Ref 零值的那一类——既有
	// 密文用的就是这串标签，改名会让库里的 key 全部打不开。
	RefObjectProviderAPIKey = "llm_provider/api_key"
	// RefObjectAutomationWebhook 是自动化 Webhook 那一行的对象类别。
	RefObjectAutomationWebhook = "automation_webhook"
)

var (
	// ErrNotConfigured：server 没配加密密钥，却要写入一把非空 key 或读出一段密文。
	// 不退回明文存储。
	ErrNotConfigured = errors.New("providerkey: encryption key is not configured")
	// ErrInvalidKey：配置里的主密钥不是 base64 编码的 32 字节。
	ErrInvalidKey = errors.New("providerkey: encryption key must be 32 bytes, standard base64-encoded")
	// ErrCurrentKeyMissing：配了旧密钥却没配当前密钥——没有一把能写新密文的密钥。
	ErrCurrentKeyMissing = errors.New("providerkey: old encryption keys are configured without a current key")
	// ErrUnopenable：存着的值解不出 key——它不是密文、信封残缺、所用的密钥没配、密文被
	// 改过，或它不属于这个（账号, 供应商）。
	ErrUnopenable = errors.New("providerkey: stored value cannot be opened with the configured keys")
)

// Ref 是一段密文所属的那个对象：账号、它的同步标识，以及它属于哪一类对象。
//
// Object 为零值时按供应商 key 那一类处理：那条绑定串与加入 Object 之前逐字节相同，
// 库里既有的密文因此照旧打得开。
type Ref struct {
	UserID int64
	SyncID string
	// Object 是对象类别（RefObject* 之一）。它进 GCM 的附加数据，所以同一用途下把
	// 一段密文搬到另一类对象名下也打不开。
	Object string
}

func (r Ref) additionalData() []byte {
	object := r.Object
	if object == "" {
		object = RefObjectProviderAPIKey
	}
	return []byte("agentre-server/" + object + "\x00" + strconv.FormatInt(r.UserID, 10) + "\x00" + r.SyncID)
}

// additionalDataFor 给出 purpose 用途下这段密文的附加数据。Ref 声明了对象类别（自动化
// Webhook）就绑定对象类别；没有声明的，供应商 key 用途沿用既有的供应商类别标签，其余
// 用途（托管 git 上游令牌）绑定用途名——每一类都与它已经落库的密文逐字节一致。
func (r Ref) additionalDataFor(purpose Purpose) []byte {
	if r.Object != "" || purpose == "" || purpose == PurposeProviderAPIKey {
		return r.additionalData()
	}
	return []byte("agentre-server/" + string(purpose) + "\x00" + strconv.FormatInt(r.UserID, 10) + "\x00" + r.SyncID)
}

// Cipher 持有某一种用途的子密钥（由主密钥派生）与只用来解密的旧密钥。nil 表示 server
// 没配密钥：空值照常进出，非空的写入与密文的读出都报 ErrNotConfigured。
type Cipher struct {
	purpose Purpose
	// currentID 是当前主密钥的编号；aeads 里除它以外都是旧密钥派生的。
	currentID string
	aeads     map[string]cipher.AEAD
	// keys 指向派生出这份 Cipher 的主密钥集，供 SetDefault 保持 Default 与 CipherFor 同源。
	keys *Keys
}

// Keys 是 server 的主密钥集：当前密钥用来写新密文，旧密钥只用来解密。nil 表示没配。
type Keys struct {
	currentID string
	// masters 按编号存主密钥本身，当前的与旧的都在这里。
	masters map[string][]byte
}

// ParseKeys 从配置里的取值构造主密钥集：current 是当前主密钥，old 是只用来解密的旧主密钥，
// 都是标准 base64 编码的 32 字节（`openssl rand -base64 32`）。去掉首尾空白后为空的条目
// = 没配；全都没配时返回 nil, nil。与当前密钥相同的旧密钥不算旧密钥。错误里不回显取值。
func ParseKeys(current string, old ...string) (*Keys, error) {
	k := &Keys{masters: make(map[string][]byte, 1+len(old))}
	for i, encoded := range append([]string{current}, old...) {
		encoded = strings.TrimSpace(encoded)
		if encoded == "" {
			continue
		}
		id, master, err := parseMaster(encoded)
		if err != nil {
			return nil, err
		}
		if i == 0 {
			k.currentID = id
		}
		k.masters[id] = master
	}
	switch {
	case len(k.masters) == 0:
		return nil, nil
	case k.currentID == "":
		return nil, ErrCurrentKeyMissing
	}
	return k, nil
}

// ParseKey 是 ParseKeys(...).Cipher(PurposeProviderAPIKey) 的简写，供只关心供应商 key
// 用途的调用方使用。
func ParseKey(current string, old ...string) (*Cipher, error) {
	keys, err := ParseKeys(current, old...)
	if err != nil {
		return nil, err
	}
	return keys.Cipher(PurposeProviderAPIKey), nil
}

// Cipher 派生出 purpose 用途的子密钥，交回带 Seal/Open 的那份 Cipher。没配主密钥时是 nil。
// 派生是纯操作，不改任何包级全局状态；要安装进进程请显式调用 SetDefaultKeys。
func (k *Keys) Cipher(purpose Purpose) *Cipher {
	if k == nil {
		return nil
	}
	c := &Cipher{
		purpose:   purpose,
		currentID: k.currentID,
		aeads:     make(map[string]cipher.AEAD, len(k.masters)),
		keys:      k,
	}
	for id, master := range k.masters {
		c.aeads[id] = purposeAEAD(master, purpose)
	}
	return c
}

// HasOldKeys 报告除了当前主密钥之外还配没配旧主密钥。
func (k *Keys) HasOldKeys() bool { return k != nil && len(k.masters) > 1 }

// HasOldKeys 报告这份用途密钥里除了当前主密钥之外还配没配旧主密钥。
func (c *Cipher) HasOldKeys() bool { return c.OldKeyCount() > 0 }

// OldKeyCount 交出手里只用来解密的旧主密钥把数：0 表示只有当前密钥（或没配密钥）。
// 后台概览据此显示「旧密钥 N 把，可以移除」，不暴露任何密钥内容。
func (c *Cipher) OldKeyCount() int {
	if c == nil || len(c.aeads) == 0 {
		return 0
	}
	return len(c.aeads) - 1
}

// parseMaster 解出一把主密钥与它的编号。
func parseMaster(encoded string) (id string, master []byte, err error) {
	master, err = base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(master) != keySize {
		return "", nil, ErrInvalidKey
	}
	return keyID(master), master, nil
}

// keyID 由主密钥单向算出编号；用途不影响编号，轮换据此认出是哪一把主密钥。
func keyID(master []byte) string {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte(keyIDLabel))
	return hex.EncodeToString(mac.Sum(nil)[:keyIDBytes])
}

// purposeAEAD 按 HKDF-SHA256(master, salt=nil, info="agentre-server/"+purpose) 派生子密钥。
func purposeAEAD(master []byte, purpose Purpose) cipher.AEAD {
	return mustAEAD(deriveSubkey(master, purpose))
}

// deriveSubkey 派生 purpose 用途的 32 字节子密钥。
func deriveSubkey(master []byte, purpose Purpose) []byte {
	subkey, err := hkdf.Key(sha256.New, master, nil, hkdfInfoPrefix+string(purpose), keySize)
	if err != nil {
		// 输出长度是定值，HKDF 不会在这里失败。
		panic(fmt.Sprintf("providerkey: derive %q subkey: %v", purpose, err))
	}
	return subkey
}

// CheckValue 交回当前主密钥的校验值；没配主密钥时是空串。校验值是
// hex(HMAC-SHA256(HKDF(master, "key-check"), "agentre-server/key-check"))，单向算不出密钥。
func (k *Keys) CheckValue() string {
	if k == nil {
		return ""
	}
	master, ok := k.masters[k.currentID]
	if !ok {
		return ""
	}
	return checkValue(master)
}

// MatchCheck 判定库里的校验值 v 属于当前密钥还是某把旧密钥。两个都为 false = 不符：
// 调用方必须拒绝启动，既不生成新密钥也不改写库里的值。
func (k *Keys) MatchCheck(v string) (current bool, old bool) {
	if k == nil || v == "" {
		return false, false
	}
	for id, master := range k.masters {
		if !hmac.Equal([]byte(checkValue(master)), []byte(v)) {
			continue
		}
		if id == k.currentID {
			return true, false
		}
		old = true
	}
	return false, old
}

// checkValue 由一把主密钥单向算出校验值。
func checkValue(master []byte) string {
	mac := hmac.New(sha256.New, deriveSubkey(master, keyCheckPurpose))
	mac.Write([]byte(checkValueLabel))
	return hex.EncodeToString(mac.Sum(nil))
}

func mustAEAD(key []byte) cipher.AEAD {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(fmt.Sprintf("providerkey: new aes cipher: %v", err))
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		panic(fmt.Sprintf("providerkey: new gcm: %v", err))
	}
	return aead
}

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
	sealed := aead.Seal(nonce, nonce, []byte(plaintext), ref.additionalDataFor(c.purpose))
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
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], ref.additionalDataFor(c.purpose))
	if err != nil {
		return "", ErrUnopenable
	}
	return string(plain), nil
}

// Inspect 判定单个存着的值能不能由 c 打开、用的是哪把密钥。不改任何东西。
// 空串表示未填，返回零值 Inspection。
func (c *Cipher) Inspect(ref Ref, stored string) Inspection {
	if stored == "" {
		return Inspection{}
	}
	keyID, _, ok := splitEnvelope(stored)
	if !ok {
		return Inspection{Damaged: true}
	}
	if !c.hasKey(keyID) {
		return Inspection{MissingKeyID: keyID}
	}
	var out Inspection
	if keyID != c.currentID {
		out.UsesOldKey = true
	}
	if _, err := c.Open(ref, stored); err != nil {
		out.Damaged = true
	}
	return out
}

// Reseal 把用旧密钥加密且打得开的值换成用当前密钥加密，交回新密文与是否换过。
// 空串、当前密钥的密文、不是密文、打不开或编号不认识的值都原样交回且 changed=false。
func (c *Cipher) Reseal(ref Ref, stored string) (string, bool, error) {
	if stored == "" {
		return "", false, nil
	}
	keyID, _, ok := splitEnvelope(stored)
	if !ok || !c.hasKey(keyID) || keyID == c.currentID {
		return stored, false, nil
	}
	plain, err := c.Open(ref, stored)
	if err != nil {
		return stored, false, nil
	}
	sealed, err := c.Seal(ref, plain)
	if err != nil {
		return stored, false, err
	}
	return sealed, true, nil
}

type installedState struct {
	keys   *Keys
	cipher *Cipher
}

// installed 是进程内显式装配的那一套主密钥与供应商 key 用途的默认 Cipher。
// 两份放进同一个原子指针，安装与清空永远同进同退，不会出现 Default 为 nil 而 CipherFor 非空。
var installed atomic.Pointer[installedState]

// SetDefaultKeys 显式装配进程内的主密钥集，同时装好 PurposeProviderAPIKey 用途的默认 Cipher。
// 由 engine_svc.InstallMasterKey 在校验通过后调用一次；传 nil 同时清空两处。
func SetDefaultKeys(k *Keys) {
	if k == nil {
		installed.Store(nil)
		return
	}
	installed.Store(&installedState{
		keys:   k,
		cipher: k.Cipher(PurposeProviderAPIKey),
	})
}

// SetDefault 装配进程内的默认 Cipher（PurposeProviderAPIKey 用途），同时把派生出它的
// 主密钥集一并装配；传 nil 同时清空默认 Cipher 与主密钥集。
func SetDefault(c *Cipher) {
	if c == nil {
		installed.Store(nil)
		return
	}
	installed.Store(&installedState{
		keys:   c.keys,
		cipher: c,
	})
}

// Default 交回当前装配的 PurposeProviderAPIKey 用途 Cipher；未装配或未配密钥时是 nil。
func Default() *Cipher {
	if s := installed.Load(); s != nil {
		return s.cipher
	}
	return nil
}

// DefaultKeys 交回当前装配的主密钥集（与 Default 同进同退）；未装配或未配密钥时是 nil。
func DefaultKeys() *Keys {
	if s := installed.Load(); s != nil {
		return s.keys
	}
	return nil
}

// CipherFor 交回在**已装好的那套主密钥**上按 purpose 派生的 Cipher；未装配主密钥集时
// nil，与没配加密密钥同义。每次调用现派生一份，代价是几次 HKDF，不必缓存。
func CipherFor(purpose Purpose) *Cipher {
	if s := installed.Load(); s != nil {
		return s.keys.Cipher(purpose)
	}
	return nil
}

// defaultGitUpstreamCipher 是进程内显式装配的托管 git 上游令牌用途（PurposeGitUpstreamToken）
// 的 Cipher，与 installed 由 engine_svc.InstallMasterKey 在主密钥校验通过后一并装配。
var defaultGitUpstreamCipher atomic.Pointer[Cipher]

// SetDefaultGitUpstream 装配托管 git 上游令牌专用的 PurposeGitUpstreamToken Cipher。
func SetDefaultGitUpstream(c *Cipher) { defaultGitUpstreamCipher.Store(c) }

// DefaultGitUpstream 交回托管 git 上游令牌专用的 Cipher；未配置时为 nil。
func DefaultGitUpstream() *Cipher { return defaultGitUpstreamCipher.Load() }
