package activity_svc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/repository/activity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
)

// 对端是别人的机器，一份答复的规模要有上限：正常对端每页约两万个桶、按整天分页，
// 这两个数远超任何真实账本；超出即视为不停翻页，整份拒收。
const (
	maxUsagePages   = 100
	maxUsageBuckets = 500_000
)

// 维度列的字符上限，与建表迁移一致。
const (
	maxDimensionRunes   = 255
	maxBackendTypeRunes = 64
)

var errInvalidUsageAnswer = errors.New("activity_svc: invalid usage answer")

// usageAnswer 是取齐全部分页之后的一份答复。
type usageAnswer struct {
	cursor    int64
	fromDay   string
	unchanged bool
	buckets   []*agentrewire.UsageDailyBucket
}

// PullTokens 从一台机器拉一次 token 用量并落库（协议见 wire.proto 的 UsageRollup）。
//
// since_day 是账号的回填下界而不是「已经存到哪天」：增量靠游标 after_record_id，机器
// 据此自己决定从哪天起整段重算，迟到的记账因此不会漏。下界提前或服务端时区变了，存着
// 的游标作废（已存的日子是按另一套切的），从 0 重取。
//
// 存着的最后一天总会重新取（规格「收集」）：机器按新记的账判断有没有变化，已经记下的账改了
// 归属（如合并项目）时它照样答「没变」。答复没盖到那一天时另问一次。
//
// 全部分页取齐并校验通过后，才在一个事务里替换 day >= from_day 的行并记下游标；中途
// 任何错误整份丢弃，下一轮从头来。事务里带行锁复核开关（storeAnswer）。
func (s *activitySvc) PullTokens(
	ctx context.Context, userID int64, peer UsagePeer, peerFingerprint string,
) (bool, error) {
	settings, err := user_repo.Settings().Get(ctx, userID)
	if err != nil {
		return false, err
	}
	if !settings.ActivityStatsEnabled {
		return false, nil
	}
	cursor, err := activity_repo.TokenDaily().GetCursor(ctx, userID, peerFingerprint)
	if err != nil {
		return false, err
	}
	stored, err := activity_repo.TokenDaily().ListLastDay(ctx, userID, peerFingerprint)
	if err != nil {
		return false, err
	}
	floor := settings.ActivityBackfillFrom
	zoneName, _ := activitystats.ServerZone()
	after := cursor.RecordCursor
	// 日界是 "2006-01-02"，字符串序就是日期序；空串（无下界）排在任何日期之前。
	if cursor.TimeZone != zoneName || floor < cursor.SinceDay {
		after = 0
	}
	answer, err := fetchUsage(ctx, peer, &agentrewire.UsageRollupRequest{
		SinceDay: floor, TimeZone: zoneName, AfterRecordId: after,
	})
	if err != nil {
		return false, err
	}

	now := time.Now().UnixMilli()
	rows := tokenRows(answer.buckets, now)
	if len(stored) > 0 && stored[0].Day >= floor && (answer.unchanged || answer.fromDay > stored[0].Day) {
		lastDay, err := fetchUsage(ctx, peer, &agentrewire.UsageRollupRequest{SinceDay: stored[0].Day, TimeZone: zoneName})
		if err != nil {
			return false, err
		}
		rows = tokenRows(lastDay.buckets, now)
		// 游标仍是第一份的：两次之间新记的，由下一次从它那天起重算。
		answer.fromDay = lastDay.fromDay
		answer.unchanged = answer.unchanged && sameUsage(stored, rows)
	}

	changed := false
	err = storeAnswer(ctx, userID, settings, func(ctx context.Context) error {
		if !answer.unchanged {
			if err := activity_repo.TokenDaily().ReplaceBucketsFrom(
				ctx, userID, peerFingerprint, answer.fromDay, rows,
			); err != nil {
				return err
			}
			// 游标还是 0 的机器没有存着的行：空账本每轮都答一份空的，那不是变化。
			changed = len(rows) > 0 || cursor.RecordCursor > 0
		}
		return activity_repo.TokenDaily().SaveCursor(ctx, &activity_entity.TokenCursor{
			UserID: userID, PeerFingerprint: peerFingerprint,
			RecordCursor: answer.cursor, SinceDay: floor, TimeZone: zoneName,
			Createtime: now, Updatetime: now,
		})
	})
	if err != nil {
		return false, err
	}
	return changed, nil
}

func tokenRows(buckets []*agentrewire.UsageDailyBucket, now int64) []*activity_entity.TokenDailyBucket {
	rows := make([]*activity_entity.TokenDailyBucket, 0, len(buckets))
	for _, b := range buckets {
		rows = append(rows, &activity_entity.TokenDailyBucket{
			Day:                b.GetDay(),
			AgentSyncID:        b.GetAgentSyncId(),
			BackendType:        b.GetBackendType(),
			ProviderKey:        b.GetProviderKey(),
			ModelKey:           b.GetModelKey(),
			ProjectSyncID:      b.GetProjectSyncId(),
			Subagent:           b.GetSubagent(),
			InputTokens:        b.GetInputTokens(),
			OutputTokens:       b.GetOutputTokens(),
			CacheReadTokens:    b.GetCacheReadTokens(),
			CacheWrite5mTokens: b.GetCacheWrite_5MTokens(),
			CacheWrite1hTokens: b.GetCacheWrite_1HTokens(),
			Createtime:         now,
			Updatetime:         now,
		})
	}
	return rows
}

// sameUsage 报告两组行的日期、维度与数字是否完全相同，与次序无关。一个维度组合只有一行。
func sameUsage(a, b []*activity_entity.TokenDailyBucket) bool {
	type content struct {
		day, agent, backend, provider, model, project string
		subagent                                      bool
		tokens                                        [5]int64
	}
	of := func(r *activity_entity.TokenDailyBucket) content {
		return content{
			r.Day, r.AgentSyncID, r.BackendType, r.ProviderKey, r.ModelKey, r.ProjectSyncID, r.Subagent,
			[5]int64{r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWrite5mTokens, r.CacheWrite1hTokens},
		}
	}
	seen := make(map[content]bool, len(a))
	for _, r := range a {
		seen[of(r)] = true
	}
	return len(a) == len(b) && !slices.ContainsFunc(b, func(r *activity_entity.TokenDailyBucket) bool { return !seen[of(r)] })
}

// fetchUsage 按页取齐一份答复。first 是第一页的请求；续页原样重发，只加上
// page_from_day 与第一页的游标 through_record_id。
func fetchUsage(
	ctx context.Context, peer UsagePeer, first *agentrewire.UsageRollupRequest,
) (usageAnswer, error) {
	var out usageAnswer
	pageFrom := ""
	for page := 0; page < maxUsagePages; page++ {
		resp, err := peer.UsageRollup(ctx, &agentrewire.UsageRollupRequest{
			SinceDay: first.SinceDay, TimeZone: first.TimeZone, AfterRecordId: first.AfterRecordId,
			ThroughRecordId: out.cursor, PageFromDay: pageFrom,
		})
		if err != nil {
			return usageAnswer{}, err
		}
		if page == 0 {
			out.cursor, out.fromDay, out.unchanged = resp.GetRecordCursor(), resp.GetFromDay(), resp.GetUnchanged()
		}
		if err := checkUsagePage(resp, first, out, pageFrom, page); err != nil {
			return usageAnswer{}, err
		}
		out.buckets = append(out.buckets, resp.GetBuckets()...)
		if len(out.buckets) > maxUsageBuckets {
			return usageAnswer{}, fmt.Errorf("%w: more than %d buckets", errInvalidUsageAnswer, maxUsageBuckets)
		}
		pageFrom = resp.GetNextPageFromDay()
		if pageFrom == "" {
			return out, nil
		}
	}
	return usageAnswer{}, fmt.Errorf("%w: more than %d pages", errInvalidUsageAnswer, maxUsagePages)
}

// checkUsagePage 校验一页。任何一项不合都拒收整份答复：替换是按整段做的，放过一部分
// 就等于用残缺的数字盖掉完整的。
func checkUsagePage(
	resp *agentrewire.UsageRollupResponse, first *agentrewire.UsageRollupRequest,
	out usageAnswer, pageFrom string, page int,
) error {
	invalid := func(what string) error { return fmt.Errorf("%w: %s", errInvalidUsageAnswer, what) }
	next := resp.GetNextPageFromDay()
	switch {
	case resp.GetRecordCursor() < 0:
		return invalid("negative record cursor")
	case resp.GetRecordCursor() != out.cursor || resp.GetFromDay() != out.fromDay ||
		resp.GetUnchanged() != out.unchanged:
		return invalid("pages disagree")
	}
	if out.unchanged {
		// 「没变」只能回答带游标的请求，且不带任何内容。
		if page != 0 || first.AfterRecordId == 0 || len(resp.GetBuckets()) != 0 || next != "" {
			return invalid("unchanged answer with content or without a cursor")
		}
		return nil
	}
	// 从下界之前开始的答复会删掉、写进用户没要的历史。
	if (out.fromDay != "" && !validDay(out.fromDay)) || out.fromDay < first.SinceDay {
		return invalid("from_day")
	}
	// 续页要带第一页的游标，游标 0 无从续起；续取日必须严格向后。
	if next != "" && (!validDay(next) || next <= pageFrom || next <= out.fromDay || out.cursor == 0) {
		return invalid("next_page_from_day")
	}
	for _, b := range resp.GetBuckets() {
		day := b.GetDay()
		switch {
		case !validDay(day) || day < out.fromDay || day < pageFrom || (next != "" && day >= next):
			return invalid("bucket day")
		case tooLong(maxDimensionRunes, b.GetAgentSyncId(), b.GetProviderKey(), b.GetModelKey(), b.GetProjectSyncId()) ||
			tooLong(maxBackendTypeRunes, b.GetBackendType()):
			return invalid("dimension too long")
		case min(b.GetInputTokens(), b.GetOutputTokens(), b.GetCacheReadTokens(),
			b.GetCacheWrite_5MTokens(), b.GetCacheWrite_1HTokens()) < 0:
			return invalid("negative tokens")
		}
	}
	return nil
}

func validDay(day string) bool {
	_, err := time.Parse(dayLayout, day)
	return err == nil
}

func tooLong(limit int, values ...string) bool {
	for _, v := range values {
		if utf8.RuneCountInString(v) > limit {
			return true
		}
	}
	return false
}
