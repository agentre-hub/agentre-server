package session

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// 两条不同的会话给出两个不同的句柄，否则清单上分不出该结束哪一条。
func TestHandle_GivenDifferentSIDs_ThenDifferentHandles(t *testing.T) {
	assert.NotEqual(t, Handle("sid-a"), Handle("sid-b"))
}

// 已知值钉死摘要算法与截取位置：换成别的摘要或别的长度，这里会红。
func TestHandle_MatchesSHA256Prefix(t *testing.T) {
	// echo -n abc | sha256sum → ba7816bf8f01cfea...
	assert.Equal(t, "ba7816bf8f01cfea", Handle("abc"))
}
