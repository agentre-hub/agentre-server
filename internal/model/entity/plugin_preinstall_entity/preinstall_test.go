package plugin_preinstall_entity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPluginPreinstall_TableName(t *testing.T) {
	assert.Equal(t, "plugin_preinstalls", (&PluginPreinstall{}).TableName())
}
