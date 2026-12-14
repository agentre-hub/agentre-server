package app_share_entity

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestIsValidPrefix(t *testing.T) {
	valid := "s-abcdefghijklmnopqrst"
	assert.True(t, IsValidPrefix(valid))
	assert.True(t, IsValidPrefix("s-a234567bcdefghijklmn"))

	cases := []string{
		"",
		"abcdefghijkl",            // 端口转发的 12 位前缀，不得落入分享分支
		"s-short",                 // 长度不足
		"s-abcdefghijklmnopqrstu", // 超过 20 位随机段
		"s-ABCDEFGHIJKLMNOPQRST",  // 大写不合法
		"s-abcdefghijklmnopqr01",  // 0 / 1 不在 RFC 4648 base32 字母表
		"x-abcdefghijklmnopqrst",  // 非 s- 前缀
		"s-abcdef-hijklmnopqrst",  // 随机段内含非法字符
	}
	for _, c := range cases {
		assert.Falsef(t, IsValidPrefix(c), "label %q should be rejected", c)
	}
}

func TestAppShare_IsActiveAndExpired(t *testing.T) {
	now := int64(1_700_000_000_000)

	var nilShare *AppShare
	assert.False(t, nilShare.IsActive(now))
	assert.False(t, nilShare.HasPassword())
	assert.False(t, nilShare.RequiresAgentAck())

	s := &AppShare{Status: StatusOn, ExpiresAt: 0}
	assert.True(t, s.IsActive(now))
	assert.False(t, s.IsExpired(now))

	s.ExpiresAt = now + 1
	assert.True(t, s.IsActive(now))
	assert.False(t, s.IsExpired(now))

	s.ExpiresAt = now
	assert.False(t, s.IsActive(now))
	assert.True(t, s.IsExpired(now))

	s.ExpiresAt = 0
	s.Status = StatusOff
	assert.False(t, s.IsActive(now))
}

func TestAppShare_RequiresAgentAck(t *testing.T) {
	assert.True(t, (&AppShare{Kind: KindProgram, VisitorAware: false, UsesAgents: true}).RequiresAgentAck())
	assert.False(t, (&AppShare{Kind: KindProgram, VisitorAware: true, UsesAgents: true}).RequiresAgentAck())
	assert.False(t, (&AppShare{Kind: KindProgram, VisitorAware: false, UsesAgents: false}).RequiresAgentAck())
	assert.False(t, (&AppShare{Kind: KindWeb, VisitorAware: false, UsesAgents: true}).RequiresAgentAck())
}

func TestExpiryDuration(t *testing.T) {
	d, ok := ExpiryDuration(Expiry1d)
	assert.True(t, ok)
	assert.Equal(t, 24*time.Hour, d)

	d, ok = ExpiryDuration(Expiry7d)
	assert.True(t, ok)
	assert.Equal(t, 7*24*time.Hour, d)

	d, ok = ExpiryDuration(Expiry30d)
	assert.True(t, ok)
	assert.Equal(t, 30*24*time.Hour, d)

	d, ok = ExpiryDuration(ExpiryForever)
	assert.True(t, ok)
	assert.Equal(t, time.Duration(0), d)

	d, ok = ExpiryDuration("")
	assert.True(t, ok)
	assert.Equal(t, time.Duration(0), d)

	_, ok = ExpiryDuration("2d")
	assert.False(t, ok)
}

func TestValidatePassword(t *testing.T) {
	assert.False(t, ValidatePassword(""))
	assert.False(t, ValidatePassword("12345"))
	assert.True(t, ValidatePassword("123456"))
	assert.True(t, ValidatePassword("中文密码六位"))
	assert.False(t, ValidatePassword("中文密码五"))
	assert.False(t, ValidatePassword(strings.Repeat("a", 73)))
	assert.True(t, ValidatePassword(strings.Repeat("a", 72)))
	assert.True(t, ValidatePassword(strings.Repeat("密", 24)))  // 24 runes = 72 bytes
	assert.False(t, ValidatePassword(strings.Repeat("密", 25))) // 25 runes = 75 bytes > 72
}
