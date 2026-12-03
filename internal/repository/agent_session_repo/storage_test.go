package agent_session_repo

import (
	"errors"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hubtest "github.com/agentre-hub/agentre-server/internal/testutils"
)

// 保存的对话占用 = 属于「已保存名单」的那些对话的帧载荷字节（规格 2026-12-03「账号」
// 「用量」）。帧表里可能有没进名单的对话，JOIN agent_session_saves 把它们排除在外。
const savedBytesSQL = "SELECT f.user_id AS user_id, COALESCE(SUM(LENGTH(f.payload)),0) AS bytes " +
	"FROM agent_session_durable_frames AS f " +
	"JOIN agent_session_saves AS s ON s.user_id = f.user_id AND s.conversation_id = f.conversation_id " +
	"WHERE f.user_id IN (?,?) GROUP BY f.user_id"

func TestSavedSessionBytesByUsers_SumsFramesOfSavedConversations(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	mock.ExpectQuery(regexp.QuoteMeta(savedBytesSQL)).
		WithArgs(int64(7), int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "bytes"}).
			AddRow(int64(7), int64(500)).
			AddRow(int64(9), int64(700)))

	got, err := NewDurableFrame().SavedSessionBytesByUsers(ctx, []int64{7, 9})
	require.NoError(t, err)
	assert.Equal(t, map[int64]int64{7: 500, 9: 700}, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSavedSessionBytesByUsers_GivenNoAccounts_ThenNoQuery(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)

	got, err := NewDurableFrame().SavedSessionBytesByUsers(ctx, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}

func TestSavedSessionBytesByUsers_QueryError(t *testing.T) {
	ctx, _, mock := hubtest.Database(t)
	broken := errors.New("库读不出来")
	mock.ExpectQuery(regexp.QuoteMeta(savedBytesSQL)).WillReturnError(broken)

	got, err := NewDurableFrame().SavedSessionBytesByUsers(ctx, []int64{7, 9})
	assert.ErrorIs(t, err, broken)
	assert.Nil(t, got)
	assert.NoError(t, mock.ExpectationsWereMet())
}
