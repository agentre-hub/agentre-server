package usage_svc

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
)

// heatmapDays 是热力图固定的 53 周，含今天。
const heatmapDays = 53 * 7

// overviewData 是一次读到的全部数字。
type overviewData struct {
	// first 是最早有用量的那天，空串 = 从来没有过。
	first string
	// days 按天与主线 / 子代理求和，盖住热力图与所选范围。
	days []*activity_entity.TokenDailyBucket
	// ranks 是所选范围内按 Agent、项目、模型与机器求和，四个排行都由它合并出来。
	ranks   []*activity_entity.TokenDailyBucket
	cursors []*activity_entity.TokenCursor
}

func (s *usageSvc) Overview(
	ctx context.Context, userID int64, usageRange string,
) (*syncwire.UsageOverviewAnswer, error) {
	today := s.today()
	// from 为空 = 全部。
	from, _, _, err := activitystats.Window(usageRange, today)
	if err != nil {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	heatFrom, err := daysBefore(today, heatmapDays-1)
	if err != nil {
		return nil, err
	}
	var data overviewData
	enabled, err := snapshot(ctx, userID, func(ctx context.Context) error {
		return data.read(ctx, userID, from, min(from, heatFrom), today)
	})
	if err != nil {
		return nil, err
	}
	if !enabled {
		return &syncwire.UsageOverviewAnswer{Status: syncwire.UsageNotEnabled}, nil
	}
	refresh(ctx, userID)

	names, err := loadDirectory(ctx, userID)
	if err != nil {
		return nil, err
	}
	machines, err := loadDevices(ctx, userID, data.ranks, data.cursors)
	if err != nil {
		return nil, err
	}
	heatmap, days := usageDays{}, usageDays{}
	for _, b := range data.days {
		if b.Day >= heatFrom {
			heatmap.add(b)
		}
		if b.Day >= from {
			days.add(b)
		}
	}
	agents, projects := ranking[syncwire.UsageTokens]{}, ranking[syncwire.UsageTokens]{}
	models, devices := ranking[syncwire.UsageTokens]{}, ranking[syncwire.UsageTokens]{}
	for _, b := range data.ranks {
		tokens := tokensOf(b)
		agents.add(names.agent(b.AgentSyncID), tokens, addTokens)
		projects.add(names.project(b.ProjectSyncID), tokens, addTokens)
		models.add(names.model(b.ModelKey), tokens, addTokens)
		devices.add(machines[b.PeerFingerprint], tokens, addTokens)
	}
	return &syncwire.UsageOverviewAnswer{Status: syncwire.UsageReady, Overview: &syncwire.UsageOverview{
		Empty: data.first == "", Today: today, From: cmp.Or(from, data.first, today),
		Heatmap: heatmap.sorted(), Days: days.sorted(),
		Agents: tokenRanks(agents), Projects: tokenRanks(projects), Models: tokenRanks(models), Devices: tokenRanks(devices),
	}}, nil
}

// read 的 daysFrom 是 days 要盖到的最早一天，空串 = 不设界。today 之后的用量（时钟偏快的
// 机器记下的）到那天才算。
func (d *overviewData) read(ctx context.Context, userID int64, from, daysFrom, today string) (err error) {
	until := activity_repo.DailyQuery{UserID: userID, ToDay: today}
	if d.first, err = activity_repo.TokenDaily().FirstDay(ctx, until); err != nil || d.first == "" {
		return err
	}
	until.FromDay = daysFrom
	if d.days, err = sumByDims(ctx, until, activity_repo.DimDay, activity_repo.DimSubagent); err != nil {
		return err
	}
	until.FromDay = from
	if d.ranks, err = sumByDims(ctx, until,
		activity_repo.DimAgent, activity_repo.DimProject, activity_repo.DimModel, activity_repo.DimMachine); err != nil {
		return err
	}
	d.cursors, err = activity_repo.TokenDaily().ListCursors(ctx, userID)
	return err
}

func daysBefore(day string, n int) (string, error) {
	d, err := time.Parse(time.DateOnly, day)
	return d.AddDate(0, 0, -n).Format(time.DateOnly), err
}

// usageDays 按天合并。
type usageDays map[string]syncwire.UsageDay

func (t usageDays) add(b *activity_entity.TokenDailyBucket) {
	d := t[b.Day]
	d.Day = b.Day
	if b.Subagent {
		d.Subagent = addTokens(d.Subagent, tokensOf(b))
	} else {
		d.Main = addTokens(d.Main, tokensOf(b))
	}
	t[b.Day] = d
}

func (t usageDays) sorted() []syncwire.UsageDay {
	out := make([]syncwire.UsageDay, 0, len(t))
	for _, d := range t {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b syncwire.UsageDay) int { return cmp.Compare(a.Day, b.Day) })
	return out
}

func tokenRanks(t ranking[syncwire.UsageTokens]) []syncwire.UsageTokenRank {
	rows := t.sorted(func(a, b syncwire.UsageTokens) int { return cmp.Compare(totalTokens(a), totalTokens(b)) })
	out := make([]syncwire.UsageTokenRank, 0, len(rows))
	for _, r := range rows {
		out = append(out, syncwire.UsageTokenRank{UsageRank: r.rank, Tokens: r.value})
	}
	return out
}
