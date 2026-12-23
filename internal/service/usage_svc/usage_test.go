package usage_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/cago-frame/cago/pkg/consts"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo/mock_activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo/mock_device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo/mock_sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/activity_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc/mock_model_catalog_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_price_svc/mock_model_price_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

const testUserID = int64(7)

// world 是一个账号：库里有什么、谁在线，以及读取触发了几次后台拉取。
type world struct {
	ctx       context.Context
	tx        *testutils.TxLog
	svc       *usageSvc
	enabled   bool
	usage     []*activity_entity.TokenDailyBucket
	cursors   []*activity_entity.TokenCursor
	objects   []*sync_entity.SyncObject
	devices   map[string]*device_entity.Device
	online    map[string]bool
	catalog   usagekit.Catalog
	custom    []usagekit.CustomPrice
	triggered []int64
	// queries 是读过的区间。
	queries []activity_repo.DailyQuery
}

type presence struct {
	relay_svc.RelaySvc
	online map[string]bool
}

func (p presence) DaemonsOnline(_ context.Context, userID int64, fingerprints []string) ([]bool, error) {
	out := make([]bool, len(fingerprints))
	for i, fp := range fingerprints {
		out[i] = userID == testUserID && p.online[fp]
	}
	return out, nil
}

func (w *world) Trigger(_ context.Context, userID int64) { w.triggered = append(w.triggered, userID) }
func (w *world) Stop(context.Context)                    {}

// newWorld 摆好一个开着活跃统计、今天是 today 的空账号。仓储照 SQL 的语义作答：按区间过滤，
// 只交出要的维度；账号不是 testUserID 的读取一律是测试失败。
func newWorld(t *testing.T, today string) *world {
	t.Helper()
	ctrl := gomock.NewController(t)
	w := &world{enabled: true, devices: map[string]*device_entity.Device{}, online: map[string]bool{}}
	w.ctx, w.tx = testutils.TxDatabase(t)
	w.svc = &usageSvc{now: func() time.Time { return time.UnixMilli(noon(t, today)) }}

	settings := mock_user_repo.NewMockSettingsRepo(ctrl)
	tokens := mock_activity_repo.NewMockTokenDailyRepo(ctrl)
	objects := mock_sync_repo.NewMockSyncObjectRepo(ctrl)
	devices := mock_device_repo.NewMockDeviceRepo(ctrl)
	catalog := mock_model_catalog_svc.NewMockModelCatalogSvc(ctrl)
	prices := mock_model_price_svc.NewMockModelPriceSvc(ctrl)
	user_repo.RegisterSettings(settings)
	activity_repo.RegisterTokenDaily(tokens)
	sync_repo.RegisterSyncObject(objects)
	device_repo.RegisterDevice(devices)
	prevCatalog, prevPrices, prevRefresher := model_catalog_svc.ModelCatalog(), model_price_svc.ModelPrice(), activity_svc.Refresher()
	model_catalog_svc.SetDefault(catalog)
	model_price_svc.SetDefault(prices)
	activity_svc.SetRefresher(w)
	relay_svc.SetDefault(presence{online: w.online})
	t.Cleanup(func() {
		user_repo.RegisterSettings(nil)
		activity_repo.RegisterTokenDaily(nil)
		sync_repo.RegisterSyncObject(nil)
		device_repo.RegisterDevice(nil)
		model_catalog_svc.SetDefault(prevCatalog)
		model_price_svc.SetDefault(prevPrices)
		activity_svc.SetRefresher(prevRefresher)
		relay_svc.SetDefault(nil)
	})

	inTx := func(ctx context.Context) {
		t.Helper()
		assert.True(t, testutils.InTransaction(ctx), "用量的几次读取要出自同一个快照")
	}
	settings.EXPECT().Get(gomock.Any(), testUserID).DoAndReturn(func(ctx context.Context, _ int64) (user_entity.Settings, error) {
		inTx(ctx)
		return user_entity.Settings{UserID: testUserID, ActivityStatsEnabled: w.enabled}, nil
	}).AnyTimes()
	tokens.EXPECT().FirstDay(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, q activity_repo.DailyQuery) (string, error) {
		inTx(ctx)
		first := ""
		for _, b := range w.within(t, q) {
			if first == "" || b.Day < first {
				first = b.Day
			}
		}
		return first, nil
	}).AnyTimes()
	tokens.EXPECT().SumByDims(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, q activity_repo.DailyQuery, dims ...activity_repo.Dim) ([]*activity_entity.TokenDailyBucket, error) {
			inTx(ctx)
			w.queries = append(w.queries, q)
			return groupBy(w.within(t, q), dims), nil
		}).AnyTimes()
	tokens.EXPECT().ListCursors(gomock.Any(), testUserID).DoAndReturn(func(ctx context.Context, _ int64) ([]*activity_entity.TokenCursor, error) {
		inTx(ctx)
		return w.cursors, nil
	}).AnyTimes()
	objects.EXPECT().ListByKinds(gomock.Any(), testUserID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, kinds []string) ([]*sync_entity.SyncObject, error) {
			var out []*sync_entity.SyncObject
			for _, o := range w.objects {
				for _, k := range kinds {
					if o.Kind == k {
						out = append(out, o)
					}
				}
			}
			return out, nil
		}).AnyTimes()
	devices.EXPECT().FindByFingerprint(gomock.Any(), testUserID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ int64, fp string) (*device_entity.Device, error) { return w.devices[fp], nil }).AnyTimes()
	catalog.EXPECT().Current(gomock.Any()).DoAndReturn(func(context.Context) (usagekit.Catalog, error) { return w.catalog, nil }).AnyTimes()
	prices.EXPECT().CustomPrices(gomock.Any(), testUserID).DoAndReturn(func(context.Context, int64) ([]usagekit.CustomPrice, error) { return w.custom, nil }).AnyTimes()
	return w
}

func (w *world) within(t *testing.T, q activity_repo.DailyQuery) []*activity_entity.TokenDailyBucket {
	t.Helper()
	require.Equal(t, testUserID, q.UserID)
	var out []*activity_entity.TokenDailyBucket
	for _, b := range w.usage {
		if b.Day >= q.FromDay && (q.ToDay == "" || b.Day <= q.ToDay) {
			out = append(out, b)
		}
	}
	return out
}

// groupBy 照 SQL 的 GROUP BY 求和：没要的维度在结果里是零值，读取方多用了一个就会算错。
func groupBy(rows []*activity_entity.TokenDailyBucket, dims []activity_repo.Dim) []*activity_entity.TokenDailyBucket {
	index := map[string]*activity_entity.TokenDailyBucket{}
	var out []*activity_entity.TokenDailyBucket
	for _, b := range rows {
		var group activity_entity.TokenDailyBucket
		for _, d := range dims {
			switch d {
			case activity_repo.DimDay:
				group.Day = b.Day
			case activity_repo.DimAgent:
				group.AgentSyncID = b.AgentSyncID
			case activity_repo.DimProvider:
				group.ProviderKey = b.ProviderKey
			case activity_repo.DimModel:
				group.ModelKey = b.ModelKey
			case activity_repo.DimProject:
				group.ProjectSyncID = b.ProjectSyncID
			case activity_repo.DimMachine:
				group.PeerFingerprint = b.PeerFingerprint
			case activity_repo.DimSubagent:
				group.Subagent = b.Subagent
			}
		}
		raw, _ := json.Marshal(group)
		sum := index[string(raw)]
		if sum == nil {
			sum = &group
			index[string(raw)] = sum
			out = append(out, sum)
		}
		sum.InputTokens += b.InputTokens
		sum.OutputTokens += b.OutputTokens
		sum.CacheReadTokens += b.CacheReadTokens
		sum.CacheWrite5mTokens += b.CacheWrite5mTokens
		sum.CacheWrite1hTokens += b.CacheWrite1hTokens
	}
	return out
}

// noon 是 server 时区里那一天的正午。
func noon(t *testing.T, day string) int64 {
	t.Helper()
	_, loc := activitystats.ServerZone()
	d, err := time.ParseInLocation(time.DateOnly, day, loc)
	require.NoError(t, err)
	return d.Add(12 * time.Hour).UnixMilli()
}

func object(t *testing.T, kind, syncID string, payload any) *sync_entity.SyncObject {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	return &sync_entity.SyncObject{UserID: testUserID, Kind: kind, SyncID: syncID, Payload: string(raw)}
}

func (w *world) addDevice(t *testing.T, fp, name, reportedThrough string) {
	t.Helper()
	w.devices[fp] = &device_entity.Device{UserID: testUserID, Fingerprint: fp, Name: name, Kind: device_entity.KindDesktop, Status: consts.ACTIVE}
	w.cursors = append(w.cursors, &activity_entity.TokenCursor{PeerFingerprint: fp, Updatetime: noon(t, reportedThrough)})
}

// caseWorld 把两端共用的样例摆成这个账号。
func caseWorld(t *testing.T) *world {
	t.Helper()
	var in syncwiretest.UsageCaseInput
	require.NoError(t, json.Unmarshal([]byte(syncwiretest.UsageCase), &in))
	w := newWorld(t, in.Today)
	require.NoError(t, json.Unmarshal(in.Catalog, &w.catalog))
	w.custom, w.catalog.Custom = w.catalog.Custom, nil
	for _, a := range in.Agents {
		w.objects = append(w.objects, object(t, syncwire.KindAgent, a.Key, syncwire.AgentPayload{
			Name: a.Name, AvatarColor: a.AvatarColor, AvatarIcon: a.AvatarIcon, AvatarHash: a.AvatarHash,
		}))
	}
	for _, p := range in.Projects {
		w.objects = append(w.objects, object(t, syncwire.KindProject, p.Key, syncwire.ProjectPayload{Name: p.Name}))
	}
	for _, p := range in.Providers {
		w.objects = append(w.objects, object(t, syncwire.KindLLMProvider, p.Key, map[string]any{"name": p.Name, "api_key": "sealed"}))
	}
	for _, d := range in.Devices {
		w.addDevice(t, d.Key, d.Name, d.Device.ReportedThrough)
		w.devices[d.Key].Kind = d.Device.Kind
		w.online[d.Key] = d.Device.Online
	}
	for _, u := range in.Usage {
		w.usage = append(w.usage, &activity_entity.TokenDailyBucket{
			UserID: testUserID, Day: u.Day, PeerFingerprint: u.DeviceKey, AgentSyncID: u.AgentSyncID, ProjectSyncID: u.ProjectSync,
			ProviderKey: u.ProviderKey, ModelKey: u.Model, Subagent: u.Subagent, InputTokens: u.Input, OutputTokens: u.Output,
			CacheReadTokens: u.CacheRead, CacheWrite5mTokens: u.CacheWrite5m, CacheWrite1hTokens: u.CacheWrite1h,
		})
	}
	return w
}

// assertSample 逐字节比对（只去掉样例的排版）：字段、次序、金额与 null / [] 都是契约。
func assertSample(t *testing.T, sample string, answer any) {
	t.Helper()
	got, err := json.Marshal(answer)
	require.NoError(t, err)
	var want bytes.Buffer
	require.NoError(t, json.Compact(&want, []byte(sample)))
	if want.String() != string(got) {
		assert.JSONEq(t, sample, string(got))
		assert.Equal(t, want.String(), string(got))
	}
}

// Given 两端共用的那批用量, Then 总览与账单逐字节等于契约样例，读取触发一次后台拉取。
func TestTheSharedUsageCaseIsAnsweredVerbatim(t *testing.T) {
	w := caseWorld(t)

	overview, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRange30Days)
	require.NoError(t, err)
	require.NoError(t, overview.Check())
	assertSample(t, syncwiretest.UsageOverview, overview)
	assert.Equal(t, []int64{testUserID}, w.triggered)

	for _, month := range []string{"2026-12", ""} {
		bill, err := w.svc.Bill(w.ctx, testUserID, month)
		require.NoError(t, err)
		require.NoError(t, bill.Check())
		assertSample(t, syncwiretest.UsageBill, bill)
	}
	assert.Equal(t, []int64{testUserID, testUserID, testUserID}, w.triggered)
}

func TestGivenStatsOff_ThenBothReadsSayNotEnabledAndNothingIsPulled(t *testing.T) {
	w := caseWorld(t)
	w.enabled = false

	overview, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRangeAll)
	require.NoError(t, err)
	assertSample(t, syncwiretest.UsageNotEnabled, overview)
	bill, err := w.svc.Bill(w.ctx, testUserID, "")
	require.NoError(t, err)
	assertSample(t, syncwiretest.UsageNotEnabled, bill)

	assert.Empty(t, w.triggered)
	assert.Empty(t, w.queries, "没开启就不读任何用量")
}

func sumTokens[T any](rows []T, of func(T) syncwire.UsageTokens) syncwire.UsageTokens {
	var out syncwire.UsageTokens
	for _, r := range rows {
		out = addTokens(out, of(r))
	}
	return out
}

// 每个范围内，days 与四个排行各自的合计都是同一个数，也等于逐行相加；今天之后的不算。
func TestOverview_EveryDimensionAddsUpToTheSameTotal(t *testing.T) {
	for usageRange, from := range map[string]string{
		syncwire.UsageRange7Days: "2026-12-16", syncwire.UsageRange30Days: "2026-11-23", syncwire.UsageRangeAll: "2025-10-05",
	} {
		t.Run(usageRange, func(t *testing.T) {
			w := caseWorld(t)
			var want syncwire.UsageTokens
			for _, b := range w.usage {
				if b.Day >= from && b.Day <= "2026-12-22" {
					want = addTokens(want, tokensOf(b))
				}
			}

			answer, err := w.svc.Overview(w.ctx, testUserID, usageRange)

			require.NoError(t, err)
			o := answer.Overview
			assert.Equal(t, from, o.From)
			assert.False(t, o.Empty)
			assert.Equal(t, want, sumTokens(o.Days, func(d syncwire.UsageDay) syncwire.UsageTokens { return addTokens(d.Main, d.Subagent) }))
			for name, rows := range map[string][]syncwire.UsageTokenRank{
				"agents": o.Agents, "projects": o.Projects, "models": o.Models, "devices": o.Devices,
			} {
				assert.Equal(t, want, sumTokens(rows, func(r syncwire.UsageTokenRank) syncwire.UsageTokens { return r.Tokens }), name)
			}
		})
	}
}

// 热力图固定是含今天在内的 371 天，与所选范围无关。
func TestOverview_TheHeatmapIsAlways371Days(t *testing.T) {
	for _, usageRange := range []string{syncwire.UsageRange7Days, syncwire.UsageRangeAll} {
		w := newWorld(t, "2026-12-22")
		w.addDevice(t, "fp", "机器", "2026-12-22")
		for _, day := range []string{"2025-12-16", "2025-12-17", "2026-12-22"} {
			w.usage = append(w.usage, &activity_entity.TokenDailyBucket{Day: day, PeerFingerprint: "fp", InputTokens: 1})
		}

		answer, err := w.svc.Overview(w.ctx, testUserID, usageRange)

		require.NoError(t, err)
		var days []string
		for _, d := range answer.Overview.Heatmap {
			days = append(days, d.Day)
		}
		assert.Equal(t, []string{"2025-12-17", "2026-12-22"}, days)
		if usageRange == syncwire.UsageRange7Days {
			for _, q := range w.queries {
				assert.NotEmpty(t, q.FromDay, "只看 7 天时不该读全部历史")
			}
		}
	}
}

// 全新的账号：说得清「从来没有过用量」，数组是 [] 而不是 null。今天之后的用量到那天才算。
func TestGivenNoUsageYet_ThenTheAnswersAreEmptyNotNull(t *testing.T) {
	w := newWorld(t, "2026-12-22")
	w.usage = append(w.usage, &activity_entity.TokenDailyBucket{Day: "2027-01-02", PeerFingerprint: "fp", InputTokens: 1})

	overview, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRangeAll)
	require.NoError(t, err)
	assertSample(t, `{"status":"ready","overview":{"empty":true,"today":"2026-12-22","from":"2026-12-22",
		"heatmap":[],"days":[],"agents":[],"projects":[],"models":[],"devices":[]}}`, overview)

	bill, err := w.svc.Bill(w.ctx, testUserID, "")
	require.NoError(t, err)
	zero := `{"usd":"0","cents":0,"under_one_cent":false}`
	assertSample(t, `{"status":"ready","bill":{"month":"2026-12","this_month":"2026-12","first_month":"2026-12",
		"from":"2026-12-01","to":"2026-12-22","total":`+zero+`,"providers":`+zero+`,"unbound":`+zero+`,
		"days":[],"groups":[],"agents":[],"projects":[],"devices":[]}}`, bill)
	assert.Len(t, w.triggered, 2, "还没有用量时更要去拉")
}

// 范围内没有、但账号有过用量：不是 Empty。
func TestOverview_AQuietRangeIsNotAnEmptyAccount(t *testing.T) {
	w := newWorld(t, "2026-12-22")
	w.usage = append(w.usage, &activity_entity.TokenDailyBucket{Day: "2026-01-02", PeerFingerprint: "fp", InputTokens: 1})

	answer, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRange7Days)

	require.NoError(t, err)
	assert.False(t, answer.Overview.Empty)
	assert.Equal(t, "2026-12-16", answer.Overview.From)
	assert.Empty(t, answer.Overview.Days)
	assert.Len(t, answer.Overview.Heatmap, 1)
}

// 过去的月份整月都算、不含邻月；早于最早用量的月份是一份空账单。
func TestBill_MonthBoundaries(t *testing.T) {
	for month, tc := range map[string]struct{ from, to, usd string }{
		"2026-11": {"2026-11-01", "2026-11-30", "3.59"}, // 11-10: 2×0.27+1.1；11-30: 0.3+0.75+0.9
		"2024-02": {"2024-02-01", "2024-02-29", "0"},
	} {
		t.Run(month, func(t *testing.T) {
			w := caseWorld(t)

			answer, err := w.svc.Bill(w.ctx, testUserID, month)

			require.NoError(t, err)
			b := answer.Bill
			assert.Equal(t, []string{month, "2026-12", "2025-10", tc.from, tc.to, tc.usd},
				[]string{b.Month, b.ThisMonth, b.FirstMonth, b.From, b.To, b.Total.USD})
		})
	}
}

// 月中换价：生效当天起按新价，来源与系列说的是最近一天，与行的先后无关。费用相同（都未定价）
// 的模型先按用量排，与桌面端一致。
func TestBill_APriceChangeWithinTheMonth(t *testing.T) {
	w := newWorld(t, "2026-12-22")
	w.addDevice(t, "fp", "机器", "2026-12-22")
	price := func(from string, dollars usagekit.Rate) []usagekit.DatedPrice {
		return []usagekit.DatedPrice{{EffectiveFrom: from, Price: usagekit.Price{Input: dollars * 1_000_000}}}
	}
	w.catalog = usagekit.Catalog{Models: []usagekit.ModelEntry{
		{Name: "mm-*", Prices: price("2026-01-01", 1)}, {Name: "mm-1", Prices: price("2026-12-15", 2)},
	}}
	for _, u := range []struct {
		day, model string
		input      int64
	}{
		{"2026-12-15", "mm-1", 1_000_000}, {"2026-12-14", "mm-1", 1_000_000},
		{"2026-12-14", "a-unknown", 1}, {"2026-12-14", "z-unknown", 2},
	} {
		w.usage = append(w.usage, &activity_entity.TokenDailyBucket{Day: u.day, PeerFingerprint: "fp", ModelKey: u.model, InputTokens: u.input})
	}

	answer, err := w.svc.Bill(w.ctx, testUserID, "")

	require.NoError(t, err)
	require.Len(t, answer.Bill.Groups, 1)
	free := syncwire.UsageMoney{USD: "0"}
	assert.Equal(t, []syncwire.UsageBillRow{
		{Model: "mm-1", Tokens: syncwire.UsageTokens{Input: 2_000_000}, Cost: syncwire.UsageMoney{USD: "3", Cents: 300}, Source: "official"},
		{Model: "z-unknown", Tokens: syncwire.UsageTokens{Input: 2}, Cost: free, Source: "unpriced"},
		{Model: "a-unknown", Tokens: syncwire.UsageTokens{Input: 1}, Cost: free, Source: "unpriced"},
	}, answer.Bill.Groups[0].Rows)
}

// 参数认不出就是 400，既不读库也不触发拉取。
func TestGivenBadParameters_ThenInvalidParameter(t *testing.T) {
	w := caseWorld(t)
	check := func(name string, err error) {
		t.Helper()
		var refused *httputils.Error
		require.ErrorAs(t, err, &refused, name)
		assert.Equal(t, 400, refused.Status, name)
		assert.Equal(t, code.InvalidParameter, refused.Code, name)
	}
	for _, usageRange := range []string{"", "90d", "ALL"} {
		_, err := w.svc.Overview(w.ctx, testUserID, usageRange)
		check(usageRange, err)
	}
	for _, month := range []string{"2027-01", "2026-13", "2026-1", "2026-12-01", "december"} {
		_, err := w.svc.Bill(w.ctx, testUserID, month)
		check(month, err)
	}
	assert.Empty(t, w.tx.Events())
	assert.Empty(t, w.triggered)
}

// 撤销的设备：名字还在，永远不算在线，哪怕它的中继登记还没过期。用户起的名字优先。
func TestDevices_RevokedOnesKeepTheirNameAndAreOffline(t *testing.T) {
	w := newWorld(t, "2026-12-22")
	w.addDevice(t, "fp-gone", "旧笔记本", "2026-12-20")
	w.devices["fp-gone"].Status = consts.DELETE
	w.addDevice(t, "fp-new", "host-1", "2026-12-22")
	w.devices["fp-new"].Kind = device_entity.KindAgentred
	w.devices["fp-new"].DisplayName = "新笔记本"
	w.online["fp-gone"], w.online["fp-new"] = true, true
	for _, fp := range []string{"fp-gone", "fp-new"} {
		w.usage = append(w.usage, &activity_entity.TokenDailyBucket{Day: "2026-12-20", PeerFingerprint: fp, InputTokens: 1})
	}

	answer, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRange7Days)

	require.NoError(t, err)
	var got []syncwire.UsageRank
	for _, d := range answer.Overview.Devices {
		got = append(got, d.UsageRank)
	}
	assert.Equal(t, []syncwire.UsageRank{ // 用量相同，按名字
		{Key: "fp-new", Name: "新笔记本", Device: &syncwire.UsageDevice{Kind: "agentred", Online: true, ReportedThrough: "2026-12-22"}},
		{Key: "fp-gone", Name: "旧笔记本", Device: &syncwire.UsageDevice{Kind: "desktop", Online: false, ReportedThrough: "2026-12-20"}},
	}, got)
}

// 具名对象的标识恰好叫 none / deleted，也不和折叠行混在一起。
func TestRanks_AnObjectNamedLikeAFoldedRowStaysSeparate(t *testing.T) {
	w := newWorld(t, "2026-12-22")
	w.addDevice(t, "fp", "机器", "2026-12-22")
	w.objects = append(w.objects, object(t, syncwire.KindProject, "none", syncwire.ProjectPayload{Name: "真项目"}))
	w.usage = append(w.usage,
		&activity_entity.TokenDailyBucket{Day: "2026-12-20", PeerFingerprint: "fp", ProjectSyncID: "none", ModelKey: "none", InputTokens: 2},
		&activity_entity.TokenDailyBucket{Day: "2026-12-20", PeerFingerprint: "fp", InputTokens: 1})

	answer, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRange7Days)

	require.NoError(t, err)
	assert.Equal(t, []syncwire.UsageTokenRank{
		{UsageRank: syncwire.UsageRank{Key: "none", Name: "真项目"}, Tokens: syncwire.UsageTokens{Input: 2}},
		{UsageRank: syncwire.UsageRank{Key: "none", Kind: syncwire.UsageKindNone}, Tokens: syncwire.UsageTokens{Input: 1}},
	}, answer.Overview.Projects)
	assert.Len(t, answer.Overview.Models, 2)
}

// 合计装不进 int64 就如实报错，不交出一个绕回去的数；装得下的最大值照常作答、金额也不溢出。
func TestGivenTotalsBeyondInt64_ThenTheReadFails(t *testing.T) {
	big := &activity_entity.TokenDailyBucket{Day: "2026-12-20", PeerFingerprint: "fp", ModelKey: "m", InputTokens: math.MaxInt64 - 1}
	for name, tc := range map[string]struct {
		more *activity_entity.TokenDailyBucket
		ok   bool
	}{
		"just fits":        {&activity_entity.TokenDailyBucket{Day: "2026-12-21", PeerFingerprint: "fp", ModelKey: "m", OutputTokens: 1}, true},
		"across cells":     {&activity_entity.TokenDailyBucket{Day: "2026-12-20", PeerFingerprint: "fp", ModelKey: "m", OutputTokens: 2}, false},
		"across two rows":  {&activity_entity.TokenDailyBucket{Day: "2026-12-21", PeerFingerprint: "fp", ModelKey: "n", InputTokens: 2}, false},
		"across the cache": {&activity_entity.TokenDailyBucket{Day: "2026-12-21", PeerFingerprint: "fp", CacheWrite5mTokens: 1, CacheWrite1hTokens: 1}, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, "2026-12-22")
			w.addDevice(t, "fp", "机器", "2026-12-22")
			w.usage = []*activity_entity.TokenDailyBucket{big, tc.more}
			top := usagekit.Rate(10_000_000_000) // 单价上限 $10,000
			w.custom = []usagekit.CustomPrice{{Name: "m", Price: usagekit.Price{Input: top, Output: top}}}

			_, overviewErr := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRange7Days)
			answer, billErr := w.svc.Bill(w.ctx, testUserID, "")

			if !tc.ok {
				require.ErrorIs(t, overviewErr, errTotalTooLarge)
				require.ErrorIs(t, billErr, errTotalTooLarge)
				return
			}
			require.NoError(t, overviewErr)
			require.NoError(t, billErr)
			assert.Equal(t, int64(math.MaxInt64), answer.Bill.Total.Cents)
		})
	}
}

// 读不出来就是失败，不拿零充数，也不触发拉取。
func TestGivenARepositoryFails_ThenTheReadFails(t *testing.T) {
	w := newWorld(t, "2026-12-22")
	broken := mock_activity_repo.NewMockTokenDailyRepo(gomock.NewController(t))
	activity_repo.RegisterTokenDaily(broken)
	boom := errors.New("boom")
	broken.EXPECT().FirstDay(gomock.Any(), gomock.Any()).Return("", boom).Times(2)

	_, err := w.svc.Overview(w.ctx, testUserID, syncwire.UsageRange7Days)
	require.ErrorIs(t, err, boom)
	_, err = w.svc.Bill(w.ctx, testUserID, "")
	require.ErrorIs(t, err, boom)
	assert.Empty(t, w.triggered)
}
