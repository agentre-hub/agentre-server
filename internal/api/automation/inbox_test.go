package automation

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/stretchr/testify/assert"
)

// 收件箱三个端点的路径同样归共享契约所有：gin 标签写不了常量引用，这里逐字对上 syncwire
// 的常量，桌面端与网页端照常量发请求，两边不各写一份字面量。
func TestAutomationInboxRoutesMatchTheSyncwireContract(t *testing.T) {
	path, method := routeOf(&RunRequest{})
	assert.Equal(t, syncwire.PathAutomationRun, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&InboxClaimRequest{})
	assert.Equal(t, syncwire.PathAutomationInboxClaim, path)
	assert.Equal(t, "POST", method)

	path, method = routeOf(&InboxAckRequest{})
	assert.Equal(t, syncwire.PathAutomationInboxAck, path)
	assert.Equal(t, "POST", method)
}
