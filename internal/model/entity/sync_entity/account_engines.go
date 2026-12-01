package sync_entity

import (
	"encoding/json"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
)

// AccountEngines 是一次读出的账号引擎数据：给一批成员逐个解析时不再读取（共享规则见
// dispatch.AccountEngines）。
type AccountEngines = dispatch.AccountEngines[string, SyncObject]

// BuildAccountEngines 把一批同步行整理成生效引擎规则的查找表：只收存活、类型对得上的行。
// 账号默认仍由 AccountDefaultEngineProfile 决定（唯一一处选择规则）。解不开的部门不放进
// 表里，跟随链在那里断掉，与逐级读取时的处理一致。
func BuildAccountEngines(rows []*SyncObject) AccountEngines {
	a := AccountEngines{
		Profiles:    map[string]*SyncObject{},
		Departments: map[string]dispatch.DepartmentRefs[string]{},
	}
	for _, row := range rows {
		if row.IsDeleted() {
			continue
		}
		switch row.Kind {
		case syncwire.KindEngineProfile:
			a.Profiles[row.SyncID] = row
		case KindDepartment:
			var p syncwire.DepartmentPayload
			if json.Unmarshal([]byte(row.Payload), &p) != nil {
				continue
			}
			a.Departments[row.SyncID] = dispatch.DepartmentRefs[string]{
				Parent: p.ParentSyncID, Profile: p.DefaultEngineProfileSyncID,
			}
		}
	}
	a.Default = AccountDefaultEngineProfile(rows)
	return a
}
