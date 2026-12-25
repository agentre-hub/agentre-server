package plugin_ui_entity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPluginUIFile_TableName(t *testing.T) {
	assert.Equal(t, "plugin_ui_files", (&PluginUIFile{}).TableName())
}

func TestIsValidSHA256(t *testing.T) {
	cases := map[string]bool{
		strings.Repeat("a", 64):                      true,
		"0123456789abcdef" + strings.Repeat("0", 48): true,
		strings.Repeat("A", 64):                      false,
		strings.Repeat("a", 63):                      false,
		strings.Repeat("a", 65):                      false,
		strings.Repeat("g", 64):                      false,
		"":                                           false,
	}
	for input, want := range cases {
		assert.Equal(t, want, IsValidSHA256(input), "input=%q", input)
	}
}
