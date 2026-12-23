package activity_svc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

// usagePeer 按页回答；pages 用完后重复最后一页（扮演停不下来的对端用 next）。
type usagePeer struct {
	requests []*agentrewire.UsageRollupRequest
	pages    []*agentrewire.UsageRollupResponse
	next     func(n int) *agentrewire.UsageRollupResponse
	errAt    int // 第几次调用（从 1 起）返回错误
	onCall   func()
}

func (p *usagePeer) UsageRollup(
	_ context.Context, req *agentrewire.UsageRollupRequest,
) (*agentrewire.UsageRollupResponse, error) {
	p.requests = append(p.requests, req)
	n := len(p.requests)
	if p.onCall != nil {
		p.onCall()
	}
	if n == p.errAt {
		return nil, errors.New("relay down")
	}
	if p.next != nil {
		return p.next(n), nil
	}
	return p.pages[min(n, len(p.pages))-1], nil
}

func zoneName() string {
	name, _ := activitystats.ServerZone()
	return name
}

var enabledSettings = user_entity.Settings{
	UserID: testUserID, ActivityStatsEnabled: true, ActivityStatsEnabledAt: 100,
}

// expectStart 铺好拉取开头读的三样：开关设置、游标，以及存着的最后一天。
func expectStart(
	f *fixture, settings user_entity.Settings, cursor activity_entity.TokenCursor,
	lastDay ...*activity_entity.TokenDailyBucket,
) {
	f.settings.EXPECT().Get(gomock.Any(), testUserID).Return(settings, nil)
	f.tokens.EXPECT().GetCursor(gomock.Any(), testUserID, testFingerprint).Return(cursor, nil)
	f.tokens.EXPECT().ListLastDay(gomock.Any(), testUserID, testFingerprint).Return(lastDay, nil)
}

// expectRecheck 铺好落库事务里带锁的复核。
func expectRecheck(f *fixture, settings user_entity.Settings) {
	f.db.ExpectBegin()
	f.settings.EXPECT().ActivityStatsEnabledForUpdate(gomock.Any(), testUserID).
		Return(settings.ActivityStatsEnabled, nil)
	if settings.ActivityStatsEnabled {
		f.settings.EXPECT().Get(gomock.Any(), testUserID).Return(settings, nil)
	}
	f.db.ExpectCommit()
}

func captureSave(f *fixture, got *activity_entity.TokenCursor) {
	f.tokens.EXPECT().SaveCursor(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, c *activity_entity.TokenCursor) error { *got = *c; return nil })
}

func TestPullTokens_DisabledNeverAsksTheMachine(t *testing.T) {
	f := setup(t)
	peer := &usagePeer{}
	f.settings.EXPECT().Get(gomock.Any(), testUserID).Return(user_entity.Settings{UserID: testUserID}, nil)

	changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Empty(t, peer.requests)
}

// 分页：续页带 page_from_day 与第一页的游标；全部取齐后一次替换，再记游标。
func TestPullTokens_CollectsEveryPageThenReplacesOnce(t *testing.T) {
	f := setup(t)
	settings := enabledSettings
	settings.ActivityBackfillFrom = "2026-09-01"
	expectStart(f, settings, activity_entity.TokenCursor{})
	peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{
		{
			RecordCursor: 9, FromDay: "2026-09-01", NextPageFromDay: "2026-09-08",
			Buckets: []*agentrewire.UsageDailyBucket{{
				Day: "2026-09-01", AgentSyncId: "a", BackendType: "codex", ProviderKey: "p", ModelKey: "m",
				ProjectSyncId: "j", Subagent: true, InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3,
				CacheWrite_5MTokens: 4, CacheWrite_1HTokens: 5,
			}},
		},
		{
			RecordCursor: 9, FromDay: "2026-09-01",
			Buckets: []*agentrewire.UsageDailyBucket{{Day: "2026-09-08", InputTokens: 7}},
		},
	}}
	expectRecheck(f, settings)
	var rows []*activity_entity.TokenDailyBucket
	var saved activity_entity.TokenCursor
	f.tokens.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "2026-09-01", gomock.Any()).
		DoAndReturn(func(_ context.Context, _ int64, _, _ string, b []*activity_entity.TokenDailyBucket) error {
			rows = b
			return nil
		})
	captureSave(f, &saved)

	changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

	require.NoError(t, err)
	assert.True(t, changed)
	require.Len(t, peer.requests, 2)
	first, second := peer.requests[0], peer.requests[1]
	assert.Equal(t, []any{"2026-09-01", zoneName(), int64(0), int64(0), ""}, []any{
		first.GetSinceDay(), first.GetTimeZone(), first.GetAfterRecordId(), first.GetThroughRecordId(), first.GetPageFromDay()})
	assert.Equal(t, []any{"2026-09-01", zoneName(), int64(0), int64(9), "2026-09-08"}, []any{
		second.GetSinceDay(), second.GetTimeZone(), second.GetAfterRecordId(), second.GetThroughRecordId(), second.GetPageFromDay()})
	require.Len(t, rows, 2)
	got := *rows[0]
	assert.NotZero(t, got.Createtime)
	got.Createtime, got.Updatetime = 0, 0
	assert.Equal(t, activity_entity.TokenDailyBucket{
		Day: "2026-09-01", AgentSyncID: "a", BackendType: "codex", ProviderKey: "p", ModelKey: "m", ProjectSyncID: "j",
		Subagent: true, InputTokens: 1, OutputTokens: 2, CacheReadTokens: 3, CacheWrite5mTokens: 4, CacheWrite1hTokens: 5,
	}, got)
	assert.Equal(t, []any{testUserID, testFingerprint, int64(9), "2026-09-01", zoneName()},
		[]any{saved.UserID, saved.PeerFingerprint, saved.RecordCursor, saved.SinceDay, saved.TimeZone})
	assert.NoError(t, f.db.ExpectationsWereMet())
}

// unchanged：数字不动，只记游标。
func TestPullTokens_UnchangedOnlyStoresTheCursor(t *testing.T) {
	f := setup(t)
	// 「没变」的答复不带 from_day，有下界的账号也不能因此拒收。
	settings := enabledSettings
	settings.ActivityBackfillFrom = "2026-09-01"
	expectStart(f, settings, activity_entity.TokenCursor{RecordCursor: 9, SinceDay: "2026-09-01", TimeZone: zoneName()})
	peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 12, Unchanged: true}}}
	expectRecheck(f, settings)
	var saved activity_entity.TokenCursor
	captureSave(f, &saved)

	changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

	require.NoError(t, err)
	assert.False(t, changed)
	assert.Equal(t, int64(9), peer.requests[0].GetAfterRecordId())
	assert.Equal(t, int64(12), saved.RecordCursor)
}

// 最后一天总会重新取：机器只按新记的账判「没变」，已经记下的那几笔改了归属（如合并项目）它不说。
// 重取的只有这一天起，更早的日子不问也不动；游标取第一份的，两次之间新记的留给下一次。
func TestPullTokens_TheLastStoredDayIsAlwaysTakenAgain(t *testing.T) {
	stored := &activity_entity.TokenDailyBucket{
		ID: 5, UserID: testUserID, Day: "2026-09-08", PeerFingerprint: testFingerprint, AgentSyncID: "a", ModelKey: "m",
		ProjectSyncID: "merged-away", Subagent: true, InputTokens: 7, OutputTokens: 1, Createtime: 1, DimsHash: []byte{1},
	}
	lastDay := func(project string) *agentrewire.UsageDailyBucket {
		return &agentrewire.UsageDailyBucket{
			Day: "2026-09-08", AgentSyncId: "a", ModelKey: "m", ProjectSyncId: project, Subagent: true, InputTokens: 7, OutputTokens: 1,
		}
	}
	unchanged := &agentrewire.UsageRollupResponse{RecordCursor: 12, Unchanged: true}
	newer := &agentrewire.UsageRollupResponse{RecordCursor: 12, FromDay: "2026-09-10",
		Buckets: []*agentrewire.UsageDailyBucket{{Day: "2026-09-10", InputTokens: 2}}}
	for name, tc := range map[string]struct {
		first       *agentrewire.UsageRollupResponse
		again       []*agentrewire.UsageDailyBucket
		wantChanged bool
	}{
		"project merged, nothing new":    {unchanged, []*agentrewire.UsageDailyBucket{lastDay("kept")}, true},
		"nothing changed":                {unchanged, []*agentrewire.UsageDailyBucket{lastDay("merged-away")}, false},
		"project merged, then new usage": {newer, []*agentrewire.UsageDailyBucket{lastDay("kept"), {Day: "2026-09-10", InputTokens: 2}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			settings := enabledSettings
			settings.ActivityBackfillFrom = "2026-09-01"
			expectStart(f, settings, activity_entity.TokenCursor{RecordCursor: 9, SinceDay: "2026-09-01", TimeZone: zoneName()}, stored)
			peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{
				tc.first, {RecordCursor: 13, FromDay: "2026-09-08", Buckets: tc.again},
			}}
			expectRecheck(f, settings)
			if tc.wantChanged {
				f.tokens.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "2026-09-08", gomock.Len(len(tc.again))).Return(nil)
			}
			var saved activity_entity.TokenCursor
			captureSave(f, &saved)

			changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

			require.NoError(t, err)
			assert.Equal(t, tc.wantChanged, changed)
			require.Len(t, peer.requests, 2)
			second := peer.requests[1]
			assert.Equal(t, []any{"2026-09-08", zoneName(), int64(0), int64(0), ""}, []any{
				second.GetSinceDay(), second.GetTimeZone(), second.GetAfterRecordId(), second.GetThroughRecordId(), second.GetPageFromDay()})
			assert.Equal(t, []any{int64(12), "2026-09-01"}, []any{saved.RecordCursor, saved.SinceDay})
		})
	}
}

// 第一份答复已经盖到最后一天，或者下界挪到了它之后：不必再问。
func TestPullTokens_TheLastStoredDayIsNotAskedForTwiceOrBelowTheFloor(t *testing.T) {
	stored := &activity_entity.TokenDailyBucket{Day: "2026-09-08", InputTokens: 7}
	for name, tc := range map[string]struct {
		floor string
		first *agentrewire.UsageRollupResponse
	}{
		"already covered": {"2026-09-01", &agentrewire.UsageRollupResponse{RecordCursor: 12, FromDay: "2026-09-08",
			Buckets: []*agentrewire.UsageDailyBucket{{Day: "2026-09-08", InputTokens: 9}}}},
		"before the floor": {"2026-09-09", &agentrewire.UsageRollupResponse{RecordCursor: 12, Unchanged: true}},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			settings := enabledSettings
			settings.ActivityBackfillFrom = tc.floor
			expectStart(f, settings, activity_entity.TokenCursor{RecordCursor: 9, SinceDay: "2026-09-01", TimeZone: zoneName()}, stored)
			peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{tc.first}}
			expectRecheck(f, settings)
			if !tc.first.Unchanged {
				f.tokens.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "2026-09-08", gomock.Len(1)).Return(nil)
			}
			f.tokens.EXPECT().SaveCursor(gomock.Any(), gomock.Any()).Return(nil)

			_, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

			require.NoError(t, err)
			assert.Len(t, peer.requests, 1)
		})
	}
}

// 最后一天没取到，整次作废：原有的数字与游标都不动，下一次再取。
func TestPullTokens_FailingToTakeTheLastDayAgainWritesNothing(t *testing.T) {
	f := setup(t)
	expectStart(f, enabledSettings, activity_entity.TokenCursor{RecordCursor: 9, TimeZone: zoneName()},
		&activity_entity.TokenDailyBucket{Day: "2026-09-08", InputTokens: 7})
	peer := &usagePeer{errAt: 2, pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 12, Unchanged: true}}}

	changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

	require.Error(t, err)
	assert.False(t, changed)
	assert.NoError(t, f.db.ExpectationsWereMet())
}

// 账本还是空的机器没有游标可带，每次都答一份空的完整答复：什么都没变，不该每分钟通知一次页面。
// 有过游标的机器答空，则是存着的行真的被删掉了。
func TestPullTokens_AnEmptyAnswerIsAChangeOnlyIfSomethingHadBeenStored(t *testing.T) {
	for name, tc := range map[string]struct {
		stored activity_entity.TokenCursor
		want   bool
	}{
		"empty ledger":        {activity_entity.TokenCursor{TimeZone: zoneName()}, false},
		"stored rows removed": {activity_entity.TokenCursor{RecordCursor: 9, TimeZone: zoneName()}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			expectStart(f, enabledSettings, tc.stored)
			peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{{RecordCursor: tc.stored.RecordCursor}}}
			expectRecheck(f, enabledSettings)
			f.tokens.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "", gomock.Len(0)).Return(nil)
			f.tokens.EXPECT().SaveCursor(gomock.Any(), gomock.Any()).Return(nil)

			changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

			require.NoError(t, err)
			assert.Equal(t, tc.want, changed)
		})
	}
}

// 时区变了或下界提前了，旧游标作废。
func TestPullTokens_DropsTheCursorWhenTheZoneChangedOrTheFloorMovedEarlier(t *testing.T) {
	for _, tc := range []struct {
		name, floor, storedFloor, storedZone string
		wantAfter                            int64
	}{
		{"same", "2026-09-05", "2026-09-05", "", 9},
		{"floor moved later", "2026-09-06", "2026-09-05", "", 9},
		{"floor set after none", "2026-09-05", "", "", 9},
		{"floor moved earlier", "2026-09-04", "2026-09-05", "", 0},
		{"floor removed", "", "2026-09-05", "", 0},
		{"zone changed", "", "", "Pacific/Chatham", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			settings := enabledSettings
			settings.ActivityBackfillFrom = tc.floor
			zone := tc.storedZone
			if zone == "" {
				zone = zoneName()
			}
			expectStart(f, settings, activity_entity.TokenCursor{RecordCursor: 9, SinceDay: tc.storedFloor, TimeZone: zone})
			peer := &usagePeer{errAt: 1}

			_, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

			require.Error(t, err)
			assert.Equal(t, tc.wantAfter, peer.requests[0].GetAfterRecordId())
		})
	}
}

// 中途任何一页失败，已收到的全部丢弃：没有任何写入。
func TestPullTokens_AFailedPageDiscardsEverything(t *testing.T) {
	f := setup(t)
	expectStart(f, enabledSettings, activity_entity.TokenCursor{})
	peer := &usagePeer{errAt: 2, pages: []*agentrewire.UsageRollupResponse{{
		RecordCursor: 9, NextPageFromDay: "2026-09-08",
		Buckets: []*agentrewire.UsageDailyBucket{{Day: "2026-09-01", InputTokens: 1}},
	}}}

	changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

	require.Error(t, err)
	assert.False(t, changed)
	assert.NoError(t, f.db.ExpectationsWereMet())
}

// 取数期间开关关了、账号删了（复核读不到行 = 关），或关了又开（开启时刻变了）：丢弃，不算错误。
func TestPullTokens_AResultFromBeforeTheSwitchChangedIsDiscarded(t *testing.T) {
	reEnabled := enabledSettings
	reEnabled.ActivityStatsEnabledAt = 200
	for name, later := range map[string]user_entity.Settings{
		"off or account deleted": {UserID: testUserID},
		"off then on again":      reEnabled,
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			expectStart(f, enabledSettings, activity_entity.TokenCursor{RecordCursor: 9, TimeZone: zoneName()})
			peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 12, Unchanged: true}}}
			expectRecheck(f, later)

			changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

			require.NoError(t, err)
			assert.False(t, changed)
			assert.NoError(t, f.db.ExpectationsWereMet())
		})
	}
}

// 停不下来的对端、非法维度与负数：整份答复拒收，一行都不写。
func TestPullTokens_RejectsInvalidAnswers(t *testing.T) {
	bucket := func(mutate func(*agentrewire.UsageDailyBucket)) []*agentrewire.UsageDailyBucket {
		b := &agentrewire.UsageDailyBucket{Day: "2026-09-08", InputTokens: 1}
		mutate(b)
		return []*agentrewire.UsageDailyBucket{b}
	}
	one := func(r *agentrewire.UsageRollupResponse) []*agentrewire.UsageRollupResponse {
		return []*agentrewire.UsageRollupResponse{r}
	}
	long := strings.Repeat("x", 256)
	page := func(next string) *agentrewire.UsageRollupResponse {
		return &agentrewire.UsageRollupResponse{RecordCursor: 9, NextPageFromDay: next}
	}
	cases := map[string]*usagePeer{
		"negative input":     {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.InputTokens = -1 })})},
		"negative output":    {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.OutputTokens = -1 })})},
		"negative cache":     {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.CacheReadTokens = -1 })})},
		"negative 5m":        {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.CacheWrite_5MTokens = -1 })})},
		"negative 1h":        {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.CacheWrite_1HTokens = -1 })})},
		"bad day":            {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.Day = "2026-9-8" })})},
		"long agent":         {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.AgentSyncId = long })})},
		"long backend":       {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.BackendType = strings.Repeat("x", 65) })})},
		"long provider":      {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.ProviderKey = long })})},
		"long model":         {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.ModelKey = long })})},
		"long project":       {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Buckets: bucket(func(b *agentrewire.UsageDailyBucket) { b.ProjectSyncId = long })})},
		"negative cursor":    {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: -1})},
		"bad from day":       {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, FromDay: "yesterday"})},
		"day before from":    {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, FromDay: "2026-09-09", Buckets: bucket(func(*agentrewire.UsageDailyBucket) {})})},
		"unchanged from 0":   {pages: one(&agentrewire.UsageRollupResponse{RecordCursor: 9, Unchanged: true})},
		"next not a day":     {pages: one(page("soon"))},
		"next not advancing": {pages: []*agentrewire.UsageRollupResponse{page("2026-09-08"), page("2026-09-08")}},
		"never stops": {next: func(n int) *agentrewire.UsageRollupResponse {
			return page(fmt.Sprintf("%04d-01-01", 2000+n))
		}},
		"cursor moves":             {pages: []*agentrewire.UsageRollupResponse{page("2026-09-08"), {RecordCursor: 10}}},
		"from day moves":           {pages: []*agentrewire.UsageRollupResponse{page("2026-09-08"), {RecordCursor: 9, FromDay: "2026-09-08"}}},
		"page repeats earlier day": {pages: []*agentrewire.UsageRollupResponse{page("2026-09-09"), {RecordCursor: 9, Buckets: bucket(func(*agentrewire.UsageDailyBucket) {})}}},
		"day beyond next page":     {pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 9, NextPageFromDay: "2026-09-08", Buckets: bucket(func(*agentrewire.UsageDailyBucket) {})}, {RecordCursor: 9}}},
	}
	for name, peer := range cases {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			expectStart(f, enabledSettings, activity_entity.TokenCursor{})

			changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

			require.ErrorIs(t, err, errInvalidUsageAnswer)
			assert.False(t, changed)
			assert.LessOrEqual(t, len(peer.requests), maxUsagePages)
		})
	}
}

// 下界之前的日子不属于这次统计：答复覆盖到下界之前就拒收（否则会删掉、写入不该有的历史）。
func TestPullTokens_RejectsAnAnswerReachingBeforeTheFloor(t *testing.T) {
	for _, from := range []string{"", "2026-08-01"} {
		f := setup(t)
		settings := enabledSettings
		settings.ActivityBackfillFrom = "2026-09-01"
		expectStart(f, settings, activity_entity.TokenCursor{})
		peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 9, FromDay: from}}}

		_, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

		require.ErrorIs(t, err, errInvalidUsageAnswer)
	}
}

// 写库失败：整个事务回滚，游标不前进。
func TestPullTokens_AFailedWriteRollsBack(t *testing.T) {
	f := setup(t)
	expectStart(f, enabledSettings, activity_entity.TokenCursor{})
	peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 9}}}
	f.db.ExpectBegin()
	f.settings.EXPECT().ActivityStatsEnabledForUpdate(gomock.Any(), testUserID).Return(true, nil)
	f.settings.EXPECT().Get(gomock.Any(), testUserID).Return(enabledSettings, nil)
	f.tokens.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "", gomock.Len(0)).
		Return(errors.New("boom"))
	f.db.ExpectRollback()

	changed, err := Activity().PullTokens(f.ctx, testUserID, peer, testFingerprint)

	require.Error(t, err)
	assert.False(t, changed)
	assert.NoError(t, f.db.ExpectationsWereMet())
}

// 落库是「先删一段、再插入」。默认的 REPEATABLE READ 下，删除会锁住相邻的空隙，几个账号同时
// 落库就互相死锁，取回来的答复白白作废；READ COMMITTED 不锁空隙。会话数与用量同一条规矩。
func TestPulls_StoreAtReadCommittedSoAccountsDoNotDeadlock(t *testing.T) {
	for name, pull := range map[string]func(context.Context, *fixture) error{
		"tokens": func(ctx context.Context, f *fixture) error {
			f.tokens.EXPECT().GetCursor(gomock.Any(), testUserID, testFingerprint).Return(activity_entity.TokenCursor{}, nil)
			f.tokens.EXPECT().ListLastDay(gomock.Any(), testUserID, testFingerprint).Return(nil, nil)
			f.tokens.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "", gomock.Len(0)).Return(nil)
			f.tokens.EXPECT().SaveCursor(gomock.Any(), gomock.Any()).Return(nil)
			peer := &usagePeer{pages: []*agentrewire.UsageRollupResponse{{RecordCursor: 9}}}
			_, err := Activity().PullTokens(ctx, testUserID, peer, testFingerprint)
			return err
		},
		"sessions": func(ctx context.Context, f *fixture) error {
			f.daily.EXPECT().LatestDay(gomock.Any(), testUserID, testFingerprint).Return("", nil)
			f.daily.EXPECT().ReplaceBucketsFrom(gomock.Any(), testUserID, testFingerprint, "", gomock.Len(0)).Return(nil)
			f.settings.EXPECT().TouchActivityPull(gomock.Any(), testUserID, gomock.Any()).Return(nil)
			peer := &stubPeer{response: &agentrewire.ActivityRollupResponse{}}
			return Activity().Pull(ctx, testUserID, peer, testFingerprint)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			ctx, tx := testutils.TxDatabase(t)
			f.settings.EXPECT().Get(gomock.Any(), testUserID).Return(enabledSettings, nil).Times(2)
			f.settings.EXPECT().ActivityStatsEnabledForUpdate(gomock.Any(), testUserID).Return(true, nil)

			require.NoError(t, pull(ctx, f))

			assert.Equal(t, []string{testutils.TxBegin, testutils.TxCommit}, tx.Events())
			assert.Equal(t, []sql.IsolationLevel{sql.LevelReadCommitted}, tx.Isolations())
		})
	}
}
