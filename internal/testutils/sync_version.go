package testutils

import (
	"net/http"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// SyncVersionRoutes 是要求同步契约版本的全部端点（「方法 路径」）。
var SyncVersionRoutes = []string{
	"POST /v1/sync/push",
	"GET /v1/sync/pull",
	"POST /v1/sync/local-paths",
	"POST /v1/sync/avatars",
	"GET /v1/sync/avatars",
	"GET " + syncwire.PathEngineSnapshot,
	"POST " + syncwire.PathProviderLease,
	"POST " + syncwire.PathDeviceFacts,
}

// SetSyncVersion 只给 SyncVersionRoutes 里的请求带上本仓的同步版本。别的端点一律不带：
// 给它们误装了版本检查时，各自现有的用例会当场得到 426。
func SetSyncVersion(req *http.Request) {
	for _, route := range SyncVersionRoutes {
		if route == req.Method+" "+req.URL.Path {
			req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
			return
		}
	}
}
