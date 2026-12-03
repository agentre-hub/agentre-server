package audit_svc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/model/entity/audit_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/audit_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/audit_repo/mock_audit_repo"
)

func setupAuditTest(t *testing.T) (*mock_audit_repo.MockAuditRepo, context.Context) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	m := mock_audit_repo.NewMockAuditRepo(ctrl)
	audit_repo.RegisterAudit(m)
	t.Cleanup(func() { audit_repo.RegisterAudit(nil) })
	return m, context.Background()
}

// Record 把调用方的 ctx 原样交给仓储：db.Ctx(ctx) 认的是这个 ctx 里挂着的事务，
// 一旦这里换成 context.Background()，审计就会落到事务之外，被审计的改动回滚了而日志留下。
func TestRecord_WritesThroughTheCallersContext(t *testing.T) {
	m, ctx := setupAuditTest(t)
	type ctxKey struct{}
	ctx = context.WithValue(ctx, ctxKey{}, "caller")

	var got *audit_entity.Entry
	m.EXPECT().Create(gomock.Any(), gomock.Any()).DoAndReturn(
		func(inner context.Context, e *audit_entity.Entry) error {
			assert.Equal(t, "caller", inner.Value(ctxKey{}), "ctx 必须原样透传")
			got = e
			return nil
		})

	require.NoError(t, Audit().Record(ctx, Entry{
		ActorID: 7, ActorName: "Ada", ActorEmail: "ada@example.com", IP: "203.0.113.9",
		Action: ActionBan, ObjectType: ObjectAccount, ObjectID: "42", ObjectName: "bob@example.com",
		Detail: json.RawMessage(`{"reason":"spam"}`),
	}))
	require.NotNil(t, got)
	assert.NotZero(t, got.Createtime, "写入时刻由服务端定，调用方给不了也改不了")
	assert.Equal(t, int64(7), got.ActorID)
	assert.Equal(t, ActionBan, got.Action)
	assert.JSONEq(t, `{"reason":"spam"}`, string(got.Detail))
}

// 记不下就把仓储的错误原样交回去，让调用方的整个事务回滚（决策 17）。
func TestRecord_ReturnsTheRepositoryErrorUnchanged(t *testing.T) {
	m, ctx := setupAuditTest(t)
	m.EXPECT().Create(gomock.Any(), gomock.Any()).Return(assert.AnError)

	assert.ErrorIs(t, Audit().Record(ctx, Entry{ActorID: 7, Action: ActionBan}), assert.AnError)
}

func TestRecord_RejectsBadEntriesBeforeWriting(t *testing.T) {
	m, ctx := setupAuditTest(t)
	m.EXPECT().Create(gomock.Any(), gomock.Any()).Times(0)

	assert.ErrorIs(t, Audit().Record(ctx, Entry{ActorID: 7, Action: "explode"}), ErrActionInvalid)
	assert.ErrorIs(t, Audit().Record(ctx, Entry{Action: ActionBan}), ErrActorMissing)
}

func TestList_CapsPaging(t *testing.T) {
	cases := []struct {
		name       string
		page, size int
		wantOffset int
		wantLimit  int
	}{
		{"没给分页取默认", 0, 0, 0, DefaultPageSize},
		{"超过上限按上限", 1, 500, 0, MaxPageSize},
		{"负数按默认", -1, -5, 0, DefaultPageSize},
		{"第二页", 2, 20, 20, 20},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, ctx := setupAuditTest(t)
			var got audit_repo.ListQuery
			m.EXPECT().List(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, q audit_repo.ListQuery) ([]*audit_entity.Entry, int64, error) {
					got = q
					return nil, 0, nil
				})

			entries, total, err := Audit().List(ctx, Filter{Page: c.page, Size: c.size})
			require.NoError(t, err)
			assert.Zero(t, total)
			assert.Empty(t, entries)
			assert.Equal(t, c.wantOffset, got.Offset)
			assert.Equal(t, c.wantLimit, got.Limit)
		})
	}
}

func TestList_PassesFiltersAndMapsRows(t *testing.T) {
	m, ctx := setupAuditTest(t)
	m.EXPECT().List(gomock.Any(), audit_repo.ListQuery{
		ActorID: 7, Action: ActionBan, SinceMs: 1_000, Q: "bob", Offset: 0, Limit: 50,
	}).Return([]*audit_entity.Entry{{
		ID: 3, ActorID: 7, Action: ActionBan, ObjectName: "bob@example.com",
	}}, int64(1), nil)

	entries, total, err := Audit().List(ctx, Filter{
		ActorID: 7, Action: ActionBan, SinceMs: 1_000, Q: " bob ", Page: 1, Size: 0,
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), total)
	require.Len(t, entries, 1)
	assert.Equal(t, int64(3), entries[0].ID)
	assert.Equal(t, "bob@example.com", entries[0].ObjectName)
}

func TestActors_MapsTheFilterOptions(t *testing.T) {
	m, ctx := setupAuditTest(t)
	m.EXPECT().Actors(gomock.Any()).Return(
		[]audit_repo.Actor{{ID: 7, Name: "Ada"}}, nil)

	got, err := Audit().Actors(ctx)
	require.NoError(t, err)
	assert.Equal(t, []Actor{{ID: 7, Name: "Ada"}}, got)
}
