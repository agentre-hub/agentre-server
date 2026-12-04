package sync_entity

import (
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/dispatch"
	"github.com/stretchr/testify/assert"
)

// 派发、组织页与 agrctl 都从这张表解析生效引擎：表里只能有存活且类型对得上的行。
func TestBuildAccountEngines_GivenRowsThatCannotSupplyAnEngine_ThenResolveSkipsThem(t *testing.T) {
	profile := func(id int64, syncID, payload string) *SyncObject {
		return &SyncObject{ID: id, Version: id, Kind: syncwire.KindEngineProfile, SyncID: syncID, Payload: payload}
	}
	department := func(syncID, payload string) *SyncObject {
		return &SyncObject{Kind: KindDepartment, SyncID: syncID, Payload: payload}
	}
	deleted := profile(3, "p-deleted", `{"account_default":true}`)
	deleted.DeletedAt = 1
	deletedDept := department("d-deleted", `{"default_engine_profile_sync_id":"p-dept"}`)
	deletedDept.DeletedAt = 1

	engines := BuildAccountEngines([]*SyncObject{
		profile(1, "p-default", `{"account_default":true}`),
		profile(2, "p-dept", `{}`),
		deleted,
		{ID: 4, Kind: KindAgent, SyncID: "a-1", Payload: `{"default_engine_profile_sync_id":"p-dept"}`},
		department("d-own", `{"default_engine_profile_sync_id":"p-dept"}`),
		department("d-child", `{"parent_sync_id":"d-own"}`),
		department("d-gone-profile", `{"default_engine_profile_sync_id":"p-deleted","parent_sync_id":"d-own"}`),
		department("d-broken", `{"parent_sync_id":"d-own"`),
		department("d-under-broken", `{"parent_sync_id":"d-broken"}`),
		department("d-loop-a", `{"parent_sync_id":"d-loop-b"}`),
		department("d-loop-b", `{"parent_sync_id":"d-loop-a"}`),
		deletedDept,
	})

	for name, tc := range map[string]struct {
		refs   dispatch.MemberRefs[string]
		want   string
		source dispatch.EngineSource
	}{
		"own profile":                          {dispatch.MemberRefs[string]{Profile: "p-dept"}, "p-dept", dispatch.EngineSourceMember},
		"own profile deleted":                  {dispatch.MemberRefs[string]{Profile: "p-deleted"}, "p-default", dispatch.EngineSourceAccountDefault},
		"own profile is another kind":          {dispatch.MemberRefs[string]{Profile: "a-1"}, "p-default", dispatch.EngineSourceAccountDefault},
		"parent department":                    {dispatch.MemberRefs[string]{Department: "d-child"}, "p-dept", dispatch.EngineSourceDepartment},
		"department profile deleted":           {dispatch.MemberRefs[string]{Department: "d-gone-profile"}, "p-dept", dispatch.EngineSourceDepartment},
		"department payload damaged":           {dispatch.MemberRefs[string]{Department: "d-broken"}, "p-default", dispatch.EngineSourceAccountDefault},
		"parent department payload damaged":    {dispatch.MemberRefs[string]{Department: "d-under-broken"}, "p-default", dispatch.EngineSourceAccountDefault},
		"department deleted":                   {dispatch.MemberRefs[string]{Department: "d-deleted"}, "p-default", dispatch.EngineSourceAccountDefault},
		"department reference is another kind": {dispatch.MemberRefs[string]{Department: "a-1"}, "p-default", dispatch.EngineSourceAccountDefault},
		"department cycle":                     {dispatch.MemberRefs[string]{Department: "d-loop-a"}, "p-default", dispatch.EngineSourceAccountDefault},
	} {
		t.Run(name, func(t *testing.T) {
			got := engines.Resolve(tc.refs)
			if assert.NotNil(t, got.Profile) {
				assert.Equal(t, tc.want, got.Profile.SyncID)
			}
			assert.Equal(t, tc.source, got.Source)
		})
	}
}
