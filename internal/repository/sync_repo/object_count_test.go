package sync_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 后台账号详情只报「供应商个数」，因此只数行、不读载荷：把每一家的名字、地址和 key
// 读上来看一眼再丢掉，正是 Hard invariant 要避免的那种读（规格 2026-12-03「账号」）。
const countLiveByKindSQL = "SELECT count(*) FROM `sync_objects` " +
	"WHERE user_id=? AND kind=? AND deleted_at=0"

func TestCountLiveByKind_CountsOnlyLiveRowsOfThatKind(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(countLiveByKindSQL)).
		WithArgs(int64(7), "llm_provider").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))

	n, err := NewSyncObject().CountLiveByKind(ctx, 7, "llm_provider")
	require.NoError(t, err)
	assert.Equal(t, int64(3), n)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestCountLiveByKind_PropagatesQueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(countLiveByKindSQL)).WillReturnError(broken)

	_, err := NewSyncObject().CountLiveByKind(ctx, 7, "llm_provider")
	assert.ErrorIs(t, err, broken)
	assert.NoError(t, mock.ExpectationsWereMet())
}
