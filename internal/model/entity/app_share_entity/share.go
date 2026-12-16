// Package app_share_entity 定义应用分享及其网页内容快照的领域实体与业务规则。
package app_share_entity

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// KindWeb 表示网页应用分享，HTML 内容存放在 server 上，设备关机也可打开。
	KindWeb = "web"
	// KindProgram 表示程序应用分享，server 按映射把访客请求转发到所属设备。
	KindProgram = "program"

	// StatusOn 表示分享已开启。
	StatusOn = "on"
	// StatusOff 表示分享已关闭，原地址保留但不对外提供访问。
	StatusOff = "off"

	// MaxContentBytes 是网页应用分享内容的字节上限（1 MiB）。
	MaxContentBytes = 1 << 20
	// MinPasswordRunes 是分享密码的最短字符数。
	MinPasswordRunes = 6
	// MaxPasswordBytes 是 bcrypt 能完整处理的密码字节上限。
	MaxPasswordBytes = 72
	// MaxTitleLen / MaxRefLen / MaxFingerprintLen 对齐表结构列宽。
	MaxTitleLen       = 255
	MaxRefLen         = 255
	MaxFingerprintLen = 255

	// Expiry* 是对外允许的有效期枚举。
	Expiry1d      = "1d"
	Expiry7d      = "7d"
	Expiry30d     = "30d"
	ExpiryForever = "forever"

	// PrefixTag 与 PrefixRandomLength 定义分享子域标签的固定形状（s- + 20 位小写 base32）。
	// 端口转发前缀是 12 位纯小写 base32，不含连字符且长度不同，两者集合完全不相交。
	PrefixTag          = "s-"
	PrefixRandomLength = 20
	prefixAlphabet     = "abcdefghijklmnopqrstuvwxyz234567"
)

// AppShare 是一条应用分享记录，对应 app_shares 表。
// 同一个 (user_id, kind, ref, device_fingerprint) 最多只有一条记录。
type AppShare struct {
	ID                int64  `gorm:"column:id;primaryKey;autoIncrement"`
	UserID            int64  `gorm:"column:user_id"`
	Kind              string `gorm:"column:kind"`
	Ref               string `gorm:"column:ref"`
	DeviceFingerprint string `gorm:"column:device_fingerprint"`
	MappingID         int64  `gorm:"column:mapping_id"`
	Prefix            string `gorm:"column:prefix"`
	Status            string `gorm:"column:status"`
	PasswordHash      string `gorm:"column:password_hash"`
	PasswordVersion   int64  `gorm:"column:password_version"`
	ExpiresAt         int64  `gorm:"column:expires_at"`
	OpenCount         int64  `gorm:"column:open_count"`
	VisitorAware      bool   `gorm:"column:visitor_aware"`
	UsesAgents        bool   `gorm:"column:uses_agents"`
	AgentAck          bool   `gorm:"column:agent_ack"`
	Title             string `gorm:"column:title"`
	ContentSHA256     string `gorm:"column:content_sha256"`
	Createtime        int64  `gorm:"column:createtime"`
	Updatetime        int64  `gorm:"column:updatetime"`
}

func (AppShare) TableName() string { return "app_shares" }

// AppShareContent 存网页应用分享的 HTML 快照，对应 app_share_contents 表。
// 关闭或删除分享时同步删除，不在表里留存旧内容。
type AppShareContent struct {
	ID         int64  `gorm:"column:id;primaryKey;autoIncrement"`
	ShareID    int64  `gorm:"column:share_id"`
	UserID     int64  `gorm:"column:user_id"`
	HTML       string `gorm:"column:html"`
	Updatetime int64  `gorm:"column:updatetime"`
}

func (AppShareContent) TableName() string { return "app_share_contents" }

// IsValidPrefix 判定子域标签是否满足分享前缀的形状（s- + 20 位小写 base32）。
func IsValidPrefix(label string) bool {
	if !strings.HasPrefix(label, PrefixTag) {
		return false
	}
	body := strings.TrimPrefix(label, PrefixTag)
	if len(body) != PrefixRandomLength {
		return false
	}
	for _, r := range body {
		if !strings.ContainsRune(prefixAlphabet, r) {
			return false
		}
	}
	return true
}

// ValidKind 判定分享种类是否合法。
func ValidKind(kind string) bool {
	return kind == KindWeb || kind == KindProgram
}

// ValidStatus 判定分享开关状态是否合法。
func ValidStatus(status string) bool {
	return status == StatusOn || status == StatusOff
}

// ExpiryDuration 把有效期枚举换算成相对时长；"forever" 或空串返回 0 表示永不过期。
func ExpiryDuration(expiry string) (time.Duration, bool) {
	switch expiry {
	case "", ExpiryForever:
		return 0, true
	case Expiry1d:
		return 24 * time.Hour, true
	case Expiry7d:
		return 7 * 24 * time.Hour, true
	case Expiry30d:
		return 30 * 24 * time.Hour, true
	default:
		return 0, false
	}
}

// ValidatePassword 判定分享密码是否满足最短字符数与 bcrypt 字节上限。
func ValidatePassword(password string) bool {
	return utf8.RuneCountInString(password) >= MinPasswordRunes && len(password) <= MaxPasswordBytes
}

// IsExpired 判定分享在 nowMs（Unix 毫秒）时刻是否已过期。
func (s *AppShare) IsExpired(nowMs int64) bool {
	return s != nil && s.ExpiresAt > 0 && nowMs >= s.ExpiresAt
}

// IsActive 判定分享在 nowMs 时刻是否处于开启且未过期状态。
func (s *AppShare) IsActive(nowMs int64) bool {
	return s != nil && s.Status == StatusOn && !s.IsExpired(nowMs)
}

// HasPassword 返回该分享是否设置了访问密码。
func (s *AppShare) HasPassword() bool {
	return s != nil && s.PasswordHash != ""
}

// RequiresAgentAck 返回该分享是否需要用户显式确认「访客可能调用 agent」。
// 仅适用于未声明区分访客且使用 agent 的程序应用。
func (s *AppShare) RequiresAgentAck() bool {
	return s != nil && s.Kind == KindProgram && !s.VisitorAware && s.UsesAgents
}
