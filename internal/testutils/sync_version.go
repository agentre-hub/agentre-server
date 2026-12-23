package testutils

import (
	"net/http"
	"strings"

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
	"POST " + syncwire.PathDeviceSelfPluginToolAllow,
	"POST " + syncwire.PathDeviceSelfPluginPeople,
	"GET " + syncwire.PathModelCatalog,
	"GET " + syncwire.PathUsageOverview,
	"GET " + syncwire.PathUsageBill,
}

// SetSyncVersion 只给 SyncVersionRoutes 里的请求带上本仓的同步版本。别的端点一律不带：
// 给它们误装了版本检查时，各自现有的用例会当场得到 426。
func SetSyncVersion(req *http.Request) {
	for _, route := range SyncVersionRoutes {
		method, pattern, ok := strings.Cut(route, " ")
		if !ok || method != req.Method {
			continue
		}
		if matchRoutePattern(pattern, req.URL.Path) {
			req.Header.Set(syncwire.HeaderContractVersion, syncwire.ContractVersion)
			return
		}
	}
}

func matchRoutePattern(pattern, actual string) bool {
	if pattern == actual {
		return true
	}
	pSegs := strings.Split(pattern, "/")
	aSegs := strings.Split(actual, "/")
	if len(pSegs) != len(aSegs) {
		return false
	}
	for i := range pSegs {
		if strings.HasPrefix(pSegs[i], ":") {
			if aSegs[i] == "" {
				return false
			}
			continue
		}
		if pSegs[i] != aSegs[i] {
			return false
		}
	}
	return true
}
