package device_token_entity

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDeviceToken_IsRevoked(t *testing.T) {
	assert.False(t, (&DeviceToken{}).IsRevoked())
	assert.True(t, (&DeviceToken{RevokedAt: 12345}).IsRevoked())
}

func TestDeviceToken_IsExpired(t *testing.T) {
	now := time.Now().UnixMilli()
	assert.False(t, (&DeviceToken{RefreshExpiresAt: now + 1000}).IsExpired(now))
	assert.True(t, (&DeviceToken{RefreshExpiresAt: now - 1}).IsExpired(now))
}

// access token 的到期时刻是签发那一刻写进这一行的值（unix 毫秒），不在每次检查时按
// 当下的 AccessTTL 现算：之后改设置既不能给它续命，也不会让它提前作废。
func TestDeviceToken_AccessValidAt(t *testing.T) {
	tok := &DeviceToken{Createtime: 1_000_000, AccessExpiresAt: 1_060_000, RevokedAt: 1_000_500}
	assert.True(t, tok.AccessValidAt(1_059_999), "轮换过的行在过期前仍有效")
	assert.False(t, tok.AccessValidAt(1_060_000), "到点即失效")
	assert.False(t, (*DeviceToken)(nil).AccessValidAt(1_000_000), "没有行就没有令牌")
}
