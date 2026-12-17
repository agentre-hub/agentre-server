package attachment_entity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsValidSHA256(t *testing.T) {
	valid := strings.Repeat("a1b2c3d4", 8)
	assert.True(t, IsValidSHA256(valid))
	assert.True(t, IsValidSHA256(strings.Repeat("0", 64)))
	assert.True(t, IsValidSHA256(strings.Repeat("f", 64)))

	// 大写、长度不对、含路径分隔符或非十六进制字符都必须拒绝。
	assert.False(t, IsValidSHA256(strings.ToUpper(valid)))
	assert.False(t, IsValidSHA256(valid[:63]))
	assert.False(t, IsValidSHA256(valid+"0"))
	assert.False(t, IsValidSHA256(""))
	assert.False(t, IsValidSHA256("../"+valid[3:]))
	assert.False(t, IsValidSHA256(strings.Repeat("g", 64)))
}
