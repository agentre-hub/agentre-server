package admin_svc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

// stubAudit 顶替审计服务，只记下这一层交给它的筛选条件与分页窗口。
type stubAudit struct {
	audit_svc.AuditSvc
	filter    audit_svc.Filter
	entries   []audit_svc.Entry
	total     int64
	actors    []audit_svc.Actor
	listErr   error
	actorsErr error
}

func (s *stubAudit) List(_ context.Context, f audit_svc.Filter) ([]audit_svc.Entry, int64, error) {
	s.filter = f
	return s.entries, s.total, s.listErr
}

func (s *stubAudit) Actors(context.Context) ([]audit_svc.Actor, error) {
	return s.actors, s.actorsErr
}

func TestAuditList_MapsFiltersAndEntriesAndActors(t *testing.T) {
	stub := &stubAudit{
		entries: []audit_svc.Entry{{
			ID: 11, Createtime: 1700000000000, ActorID: 7, ActorName: "Ada",
			ActorEmail: "ada@example.com", Action: audit_svc.ActionBan,
			ObjectType: audit_svc.ObjectAccount, ObjectID: "42", ObjectName: "bob",
			IP: "203.0.113.9", Detail: json.RawMessage(`{"reason":"spam"}`),
		}},
		total:  3,
		actors: []audit_svc.Actor{{ID: 7, Name: "Ada"}},
	}

	page, err := New(stub, nil).AuditList(context.Background(), AuditQuery{
		ActorID: 7, Action: audit_svc.ActionBan, SinceMs: 1000, Q: " bob ", Page: 2, Size: 25,
	})
	require.NoError(t, err)

	assert.Equal(t, audit_svc.Filter{
		ActorID: 7, Action: audit_svc.ActionBan, SinceMs: 1000, Q: " bob ", Page: 2, Size: 25,
	}, stub.filter)
	require.Len(t, page.Items, 1)
	assert.Equal(t, AuditItem{
		ID: 11, CreatedAt: 1700000000000, ActorID: 7, ActorName: "Ada",
		ActorEmail: "ada@example.com", Action: audit_svc.ActionBan,
		ObjectType: audit_svc.ObjectAccount, ObjectID: "42", ObjectName: "bob",
		IP: "203.0.113.9", Detail: json.RawMessage(`{"reason":"spam"}`),
	}, page.Items[0])
	assert.Equal(t, int64(3), page.Total)
	assert.Equal(t, []AuditActor{{ID: 7, Name: "Ada"}}, page.Actors)
}

// 分页的缺省与上限在这一层就夹好：调用方给 0 / 超大值时，落到审计查询上的窗口
// 只有一个答案。
func TestAuditList_DefaultsPageAndCapsSize(t *testing.T) {
	for _, c := range []struct {
		name             string
		page, size       int
		wantPage, wantSz int
	}{
		{"缺省", 0, 0, 1, 50},
		{"超出上限", 3, 500, 3, 100},
		{"负数页", -2, 10, 1, 10},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub := &stubAudit{}
			_, err := New(stub, nil).AuditList(context.Background(), AuditQuery{Page: c.page, Size: c.size})
			require.NoError(t, err)
			assert.Equal(t, c.wantPage, stub.filter.Page)
			assert.Equal(t, c.wantSz, stub.filter.Size)
		})
	}
}

func TestAuditList_PropagatesErrors(t *testing.T) {
	listErr := errors.New("db down")
	_, err := New(&stubAudit{listErr: listErr}, nil).AuditList(context.Background(), AuditQuery{})
	assert.ErrorIs(t, err, listErr)

	actorsErr := errors.New("actors down")
	_, err = New(&stubAudit{actorsErr: actorsErr}, nil).AuditList(context.Background(), AuditQuery{})
	assert.ErrorIs(t, err, actorsErr)
}

// 没有记录时 Items/Actors 是空切片而不是 nil：前端对它们是直接 map 的，null 会让
// 整页白屏。
func TestAuditList_EmptyResultIsEmptySlices(t *testing.T) {
	page, err := New(&stubAudit{}, nil).AuditList(context.Background(), AuditQuery{})
	require.NoError(t, err)
	assert.NotNil(t, page.Items)
	assert.NotNil(t, page.Actors)
}
