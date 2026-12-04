package session

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 句柄是 sid 的摘要：同一个 sid 永远给出同一个值（后续任务靠它指明要结束哪一条会话）。
func TestHandle_GivenTheSameSID_ThenTheSameHandle(t *testing.T) {
	sid := "8Kd2mQ9vXbL0rT4wY6cA1nZ3sF5hJ7pE"

	assert.Equal(t, Handle(sid), Handle(sid))
}

// 句柄是 16 个小写十六进制字符，且与原 sid 毫无字面关系——它只是摘要。
func TestHandle_IsSixteenHexCharsAndOpaque(t *testing.T) {
	sid := "8Kd2mQ9vXbL0rT4wY6cA1nZ3sF5hJ7pE"
	handle := Handle(sid)

	assert.Regexp(t, regexp.MustCompile(`^[0-9a-f]{16}$`), handle)
	assert.NotEqual(t, sid, handle)
	assert.False(t, strings.Contains(sid, handle), "句柄不能是 sid 的一段")
}

// 两条不同的会话给出两个不同的句柄，否则清单上分不出该结束哪一条。
func TestHandle_GivenDifferentSIDs_ThenDifferentHandles(t *testing.T) {
	assert.NotEqual(t, Handle("sid-a"), Handle("sid-b"))
}

// 已知值钉死摘要算法与截取位置：换成别的摘要或别的长度，这里会红。
func TestHandle_MatchesSHA256Prefix(t *testing.T) {
	// echo -n abc | sha256sum → ba7816bf8f01cfea...
	assert.Equal(t, "ba7816bf8f01cfea", Handle("abc"))
}
