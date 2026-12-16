package device

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
)

func TestDevicePluginWriteRoutesMatchTheSyncwireContract(t *testing.T) {
	path, method := routeOf(&PluginToolAllowRequest{})
	assert.Equal(t, syncwire.PathDeviceSelfPluginToolAllow, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&PluginBindPersonRequest{})
	assert.Equal(t, syncwire.PathDeviceSelfPluginPeople, path)
	assert.Equal(t, "POST", method)
}
