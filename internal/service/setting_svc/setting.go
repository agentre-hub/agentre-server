// Package setting_svc 把运行设置（runtimesettings）与数据库里的 server_settings 接起来：
// 启动时装载已保存的分节，保存时分节与审计记录同生共死，提交后通知其它副本重载
// （规格 2026-12-03「设置」、决策 8/9/17）。
package setting_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"time"

	"github.com/cago-frame/cago/database/db"
	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/repository/setting_repo"
	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

// defaultPollInterval 是轮询版本号的周期：Redis 通知丢了或连接断过，下一次轮询仍能
// 把改动带进来，保证「保存后 10 秒内所有副本生效」（决策 9）。
const defaultPollInterval = 5 * time.Second

// Actor 是这次保存的操作者，原样抄进审计记录。
type Actor struct {
	ID    int64
	Name  string
	Email string
	IP    string
}

// SettingSvc 是运行设置的装载、保存与跨副本刷新。
type SettingSvc interface {
	// Load 读出全部已保存的分节，覆盖在 Defaults 之上装进进程内持有人。
	Load(ctx context.Context) error
	// Save 保存一个分节并写审计；校验失败返回字段错误且不写任何东西。
	Save(ctx context.Context, actor Actor, section string, raw json.RawMessage) ([]runtimesettings.FieldError, error)
	// Refresh 在后台按周期与通知重载，直到 ctx 取消。
	Refresh(ctx context.Context)
}

type settingSvc struct {
	publicHost   string
	audit        audit_svc.AuditSvc
	pollInterval time.Duration
}

var defaultSetting SettingSvc = New("", audit_svc.Audit())

// Setting 是服务单例。
func Setting() SettingSvc { return defaultSetting }

// SetDefault 换掉默认实现，供启动装配与测试注入。
func SetDefault(s SettingSvc) { defaultSetting = s }

// New 构造一个设置服务。publicURL 用来判「端口转发域名不能与公开地址同名」，
// 只取主机名部分；audit 为 nil 时用审计服务的单例。
func New(publicURL string, audit audit_svc.AuditSvc) SettingSvc {
	if audit == nil {
		audit = audit_svc.Audit()
	}
	return &settingSvc{
		publicHost:   publicHostOf(publicURL),
		audit:        audit,
		pollInterval: defaultPollInterval,
	}
}

func publicHostOf(publicURL string) string {
	u, err := url.Parse(publicURL)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (s *settingSvc) Load(ctx context.Context) error {
	rows, err := setting_repo.Setting().ListAll(ctx)
	if err != nil {
		return fmt.Errorf("setting_svc.Load: read stored settings: %w", err)
	}
	values := runtimesettings.Defaults()
	for _, row := range rows {
		next, err := runtimesettings.ApplySection(values, row.Section, json.RawMessage(row.Value))
		if err != nil {
			// 一行坏掉只丢那一行：其余分节照常生效，启动不因为一条脏数据失败。
			logger.Ctx(ctx).Warn("setting_svc.Load: stored runtime settings section skipped",
				zap.String("section", row.Section), zap.Error(err))
			continue
		}
		values = next
	}
	runtimesettings.Set(values)
	return nil
}

func (s *settingSvc) Save(
	ctx context.Context, actor Actor, section string, raw json.RawMessage,
) ([]runtimesettings.FieldError, error) {
	cur := runtimesettings.Current()
	next, err := runtimesettings.ApplySection(cur, section, raw)
	if err != nil {
		if errors.Is(err, runtimesettings.ErrUnknownSection) {
			return []runtimesettings.FieldError{
				{Field: section, Code: runtimesettings.CodeUnknownSection},
			}, nil
		}
		return []runtimesettings.FieldError{
			{Field: section, Code: runtimesettings.CodeInvalid},
		}, nil
	}
	if errs := runtimesettings.Validate(section, next, s.publicHost); len(errs) > 0 {
		return errs, nil
	}

	changes, err := changedFields(cur, next, section)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, nil
	}
	detail, err := json.Marshal(settingsDetail{Section: section, Changes: changes})
	if err != nil {
		return nil, fmt.Errorf("setting_svc.Save: encode audit detail: %w", err)
	}
	value, err := runtimesettings.SectionJSON(next, section)
	if err != nil {
		return nil, err
	}

	err = db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
		txCtx := db.WithContextDB(ctx, tx)
		if err := setting_repo.Setting().Upsert(txCtx, section, value, actor.ID); err != nil {
			return err
		}
		// 审计写不进去就整笔回滚：记不下的管理操作不执行（决策 17）。
		return s.audit.Record(txCtx, audit_svc.Entry{
			ActorID:    actor.ID,
			ActorName:  actor.Name,
			ActorEmail: actor.Email,
			IP:         actor.IP,
			Action:     audit_svc.ActionUpdateSettings,
			ObjectType: audit_svc.ObjectSettings,
			ObjectID:   section,
			ObjectName: section,
			Detail:     string(detail),
		})
	})
	if err != nil {
		return nil, err
	}
	// 只有提交成功才换本地持有人并通知其它副本。
	runtimesettings.Set(next)
	s.notify(ctx)
	return nil, nil
}

type fieldChange struct {
	Field  string          `json:"field"`
	Before json.RawMessage `json:"before"`
	After  json.RawMessage `json:"after"`
}

type settingsDetail struct {
	Section string        `json:"section"`
	Changes []fieldChange `json:"changes"`
}

// changedFields 比较两个分节的规范 JSON，只列真正变了的字段。字段名取 JSON 名，
// 按字母序列出，同一个改动在任何一次保存里都得到同一份详情。
func changedFields(before, after runtimesettings.Values, section string) ([]fieldChange, error) {
	beforeRaw, err := runtimesettings.SectionJSON(before, section)
	if err != nil {
		return nil, err
	}
	afterRaw, err := runtimesettings.SectionJSON(after, section)
	if err != nil {
		return nil, err
	}
	var beforeFields, afterFields map[string]json.RawMessage
	if err := json.Unmarshal(beforeRaw, &beforeFields); err != nil {
		return nil, fmt.Errorf("setting_svc.Save: decode %s before: %w", section, err)
	}
	if err := json.Unmarshal(afterRaw, &afterFields); err != nil {
		return nil, fmt.Errorf("setting_svc.Save: decode %s after: %w", section, err)
	}

	names := make([]string, 0, len(afterFields))
	for name := range afterFields {
		names = append(names, name)
	}
	sort.Strings(names)

	changes := make([]fieldChange, 0, len(names))
	for _, name := range names {
		if bytes.Equal(beforeFields[name], afterFields[name]) {
			continue
		}
		changes = append(changes, fieldChange{
			Field:  name,
			Before: beforeFields[name],
			After:  afterFields[name],
		})
	}
	return changes, nil
}

// notify bump 一个版本号并发布一条消息：轮询兜住丢失的通知与 Redis 重连，发布让
// 其它副本立刻重载。设置已经落库，通知失败只记日志——下一次保存或轮询仍会把值带走。
func (s *settingSvc) notify(ctx context.Context) {
	client := redis.Default()
	if client == nil {
		return
	}
	version, err := client.Incr(ctx, versionKey).Result()
	if err != nil {
		logger.Ctx(ctx).Warn("setting_svc: bump runtime settings version failed", zap.Error(err))
		return
	}
	if err := client.Publish(ctx, settingsChannel, fmt.Sprintf("%d", version)).Err(); err != nil {
		logger.Ctx(ctx).Warn("setting_svc: publish runtime settings change failed", zap.Error(err))
	}
}
