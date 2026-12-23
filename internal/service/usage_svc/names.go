package usage_svc

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/usagekit"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/activitystats"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
)

var (
	noneRank    = syncwire.UsageRank{Key: string(syncwire.UsageKindNone), Kind: syncwire.UsageKindNone}
	deletedRank = syncwire.UsageRank{Key: string(syncwire.UsageKindDeleted), Kind: syncwire.UsageKindDeleted}
)

// directory 是账号里现存的对象，回答「这个标识是排行里的哪一行」。
type directory struct {
	agents, projects map[string]syncwire.UsageRank
	// providers 是 provider_key → 名字。
	providers map[string]string
	models    map[string]syncwire.UsageRank
}

func loadDirectory(ctx context.Context, userID int64) (*directory, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID,
		[]string{syncwire.KindAgent, syncwire.KindProject, syncwire.KindLLMProvider})
	if err != nil {
		return nil, err
	}
	d := &directory{
		agents: map[string]syncwire.UsageRank{}, projects: map[string]syncwire.UsageRank{},
		providers: map[string]string{}, models: map[string]syncwire.UsageRank{},
	}
	for _, row := range rows {
		// 三种载荷的这几项同名。只解这几项：Agent 的提示词用不上，供应商的 key 不该碰。
		// 解不开的仍算现存，只是没有名字。
		var p struct {
			Name        string `json:"name"`
			AvatarColor string `json:"avatar_color"`
			AvatarIcon  string `json:"avatar_icon"`
			AvatarHash  string `json:"avatar_hash"`
		}
		_ = json.Unmarshal([]byte(row.Payload), &p)
		switch row.Kind {
		case syncwire.KindAgent:
			d.agents[row.SyncID] = syncwire.UsageRank{
				Key: row.SyncID, Name: p.Name, AvatarColor: p.AvatarColor, AvatarIcon: p.AvatarIcon, AvatarHash: p.AvatarHash,
			}
		case syncwire.KindProject:
			d.projects[row.SyncID] = syncwire.UsageRank{Key: row.SyncID, Name: p.Name}
		case syncwire.KindLLMProvider:
			d.providers[row.SyncID] = p.Name
		}
	}
	return d, nil
}

// agent 把查不到的都算已删除，包括记账时就没有 Agent 标识的。
func (d *directory) agent(syncID string) syncwire.UsageRank {
	if r, ok := d.agents[syncID]; ok {
		return r
	}
	return deletedRank
}

func (d *directory) project(syncID string) syncwire.UsageRank {
	if syncID == "" {
		return noneRank
	}
	if r, ok := d.projects[syncID]; ok {
		return r
	}
	return deletedRank
}

// model 按整理后的名字归行。每个原名只整理一次：同一个名字会出现在成千上万行里。
func (d *directory) model(raw string) syncwire.UsageRank {
	r, ok := d.models[raw]
	if !ok {
		r = noneRank
		if name := usagekit.Normalize(raw); name != "" {
			r = syncwire.UsageRank{Key: name, Name: name}
		}
		d.models[raw] = r
	}
	return r
}

func (d *directory) provider(key string) syncwire.UsageProvider {
	if key == "" {
		return syncwire.UsageProvider{Kind: syncwire.UsageKindNone}
	}
	if name, ok := d.providers[key]; ok {
		return syncwire.UsageProvider{Key: key, Name: name}
	}
	return syncwire.UsageProvider{Key: key, Kind: syncwire.UsageKindDeleted}
}

// daemonPresenceBatch 是一次问一批机器在不在线，由 relay_svc 的真实实现满足。
type daemonPresenceBatch interface {
	DaemonsOnline(ctx context.Context, userID int64, fingerprints []string) ([]bool, error)
}

// loadDevices 交回 rows 里出现过的机器各自的那一行，键是设备指纹。含已撤销的：名字照旧，
// 不算在线。在线态问不到时按离线显示，与设备列表一致。
func loadDevices(
	ctx context.Context, userID int64, rows []*activity_entity.TokenDailyBucket, cursors []*activity_entity.TokenCursor,
) (map[string]syncwire.UsageRank, error) {
	_, loc := activitystats.ServerZone()
	reported := make(map[string]string, len(cursors))
	for _, c := range cursors {
		reported[c.PeerFingerprint] = time.UnixMilli(c.Updatetime).In(loc).Format(time.DateOnly)
	}
	out := map[string]syncwire.UsageRank{}
	var active []string
	for _, b := range rows {
		fingerprint := b.PeerFingerprint
		if _, done := out[fingerprint]; done {
			continue
		}
		// 一个账号的机器是个位数，逐台走唯一键查。
		device, err := device_repo.Device().FindByFingerprint(ctx, userID, fingerprint)
		if err != nil {
			return nil, err
		}
		if device.IsActive() {
			active = append(active, fingerprint)
		}
		out[fingerprint] = syncwire.UsageRank{
			Key: fingerprint, Name: device.EffectiveName(),
			Device: &syncwire.UsageDevice{Kind: device.Kind, ReportedThrough: reported[fingerprint]},
		}
	}
	if batch, ok := relay_svc.Default().(daemonPresenceBatch); ok && len(active) > 0 {
		online, _ := batch.DaemonsOnline(ctx, userID, active)
		for i, fingerprint := range active {
			out[fingerprint].Device.Online = online[i]
		}
	}
	return out, nil
}

// rankKey 是一行的身份。带上 Kind：具名对象的 Key 可能恰好叫 none / deleted。
type rankKey struct {
	kind syncwire.UsageKind
	key  string
}

type ranked[V any] struct {
	rank  syncwire.UsageRank
	value V
}

// ranking 按排行里的行合并数值。
type ranking[V any] map[rankKey]ranked[V]

func (t ranking[V]) add(into syncwire.UsageRank, value V, plus func(a, b V) V) {
	key := rankKey{into.Kind, into.Key}
	t[key] = ranked[V]{rank: into, value: plus(t[key].value, value)}
}

// sorted 从高到低，并列时按名字、再按 Key。
func (t ranking[V]) sorted(compare func(a, b V) int) []ranked[V] {
	out := make([]ranked[V], 0, len(t))
	for _, r := range t {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b ranked[V]) int {
		return cmp.Or(compare(b.value, a.value), cmp.Compare(a.rank.Name, b.rank.Name), cmp.Compare(a.rank.Key, b.rank.Key))
	})
	return out
}
