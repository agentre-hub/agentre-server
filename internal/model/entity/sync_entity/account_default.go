package sync_entity

import (
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// AccountDefaultEngineProfile 从 rows 里挑出账号默认的那份存活引擎配置；没有时 nil。
//
// 账号默认在桌面端是唯一标记，但两台离线桌面端可以各自建出第一份配置、都带着标记推上来，
// 于是 server 上可能同时有几行带标记。桌面端按版本序拉取，后到的那份经 SetAccountDefault
// 清掉别的标记胜出；这里取同一份——版本号最大的（平局取行 id 大的），与行序无关。
func AccountDefaultEngineProfile(rows []*SyncObject) *SyncObject {
	var best *SyncObject
	for _, row := range rows {
		if row.IsDeleted() || row.Kind != syncwire.KindEngineProfile {
			continue
		}
		var p struct {
			AccountDefault bool `json:"account_default"`
		}
		if json.Unmarshal([]byte(row.Payload), &p) != nil || !p.AccountDefault {
			continue
		}
		if best == nil || row.Version > best.Version || (row.Version == best.Version && row.ID > best.ID) {
			best = row
		}
	}
	return best
}
