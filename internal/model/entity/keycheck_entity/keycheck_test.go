package keycheck_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// server_key_checks 一个用途一行：purpose 是唯一自然键，行身份仍是自增 id。
func TestKeyCheck_TableNameAndPurpose(t *testing.T) {
	assert.Equal(t, "server_key_checks", (&KeyCheck{}).TableName())
	assert.Equal(t, "master", PurposeMaster)
}
