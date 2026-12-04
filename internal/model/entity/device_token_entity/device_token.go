// Package device_token_entity 维护 device refresh token 持久化条目。
package device_token_entity

type DeviceToken struct {
	ID               int64  `gorm:"column:id;primaryKey;autoIncrement"`
	DeviceID         int64  `gorm:"column:device_id"`
	RefreshTokenHash string `gorm:"column:refresh_token_hash"`
	// AccessTokenHash 是这一行签发的 access token 明文的 sha256 十六进制。明文只出现在
	// 签发那一次响应里，server 从不保存它。
	AccessTokenHash  string `gorm:"column:access_token_hash;default:''"`
	RefreshExpiresAt int64  `gorm:"column:refresh_expires_at;default:0"`
	// AccessExpiresAt 是这一行签发的 access token 失效的时刻（unix 毫秒）：签发那一刻
	// 按当时生效的 AccessTTL 算好写进来，判定只读它。
	AccessExpiresAt int64   `gorm:"column:access_expires_at;default:0"`
	RevokedAt       int64   `gorm:"column:revoked_at;default:0"`
	UserAgent       string  `gorm:"column:user_agent;default:''"`
	IP              *string `gorm:"column:ip"`
	Createtime      int64   `gorm:"column:createtime;default:0"`
}

func (*DeviceToken) TableName() string { return "device_tokens" }

func (t *DeviceToken) IsRevoked() bool { return t != nil && t.RevokedAt > 0 }
func (t *DeviceToken) IsExpired(nowMs int64) bool {
	return t != nil && t.RefreshExpiresAt > 0 && t.RefreshExpiresAt < nowMs
}

// AccessValidAt 判定这一行的 access token 在 nowMs 是否还在有效期内，到点即失效。
//
// 只读行上签发时记下的 access_expires_at：之后把访问令牌有效期改大或改小，都不能改变
// 已经签发出去的这一枚（规格 2026-12-03「设置」）。
//
// revoked_at 刻意不参与：Refresh 轮换时会置位它，而轮换出的旧 access token 在过期前
// 照常可用。让一台设备名下的令牌立即失效的是设备撤销，不是这一格。
func (t *DeviceToken) AccessValidAt(nowMs int64) bool {
	return t != nil && nowMs < t.AccessExpiresAt
}
