package admin_svc

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/agent_session_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/personal_token_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/webauthn_credential_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/relay_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

// AccountDetailQuery 是账号详情的读取条件。
type AccountDetailQuery struct {
	// ID 是被查看的账号。
	ID int64
	// ActorID 是这次请求的管理员，用来判 self（页面上「你」这个标记与「不能对自己
	// 操作」的禁用原因）。
	ActorID int64
	// CurrentSID 是这次请求自己的会话 sid。只有它对应的那一条 sessions 带 current；
	// 服务层负责换成句柄，这个值不出这个包（同一个接口的答复里没有 sid）。
	CurrentSID string
}

// AccountProfile 是详情头部的账号字段。
type AccountProfile struct {
	ID        int64
	Name      string
	Email     string
	AvatarURL string
	Status    string
	IsAdmin   bool
	Self      bool
	CreatedAt int64
}

// AccountDevice 是详情里的一台设备。Name 与设备页同一个回落（备注名 → 自报名 → 指纹
// 缩写）；Online 与设备页同一判定，cli 设备不连中继、永远是 false。
type AccountDevice struct {
	ID         int64
	Name       string
	Kind       string
	Version    string
	Online     bool
	LastSeenAt int64
}

// AccountSession 是一条网页登录。Handle 是 session.Handle(sid)，sid 本身不进这里。
type AccountSession struct {
	Handle       string
	UserAgent    string
	IP           string
	CreatedAt    int64
	LastActiveAt int64
	Current      bool
}

// AccountToken 是一枚个人令牌的元数据：名字、创建、最后使用、到期。密钥与摘要不在这里。
type AccountToken struct {
	ID         int64
	Name       string
	CreatedAt  int64
	LastUsedAt int64
	ExpiresAt  int64
}

// AccountData 是账号占用的数据量：同步数据大小、保存的对话条数与大小、供应商个数。
// 只有数字与计数——正文、对话标题、供应商名称与 key 都不读（Hard invariant）。
type AccountData struct {
	SyncBytes         int64
	SavedSessions     int64
	SavedSessionBytes int64
	Providers         int64
}

// AccountDetail 是后台账号详情的全部内容（规格 2026-12-03「账号」详情）。
type AccountDetail struct {
	Account      AccountProfile
	AdminCount   int64
	GithubLogin  string
	PasskeyCount int64
	Devices      []AccountDevice
	Sessions     []AccountSession
	Tokens       []AccountToken
	Data         AccountData
}

// AccountDetail 交出后台账号详情。不存在的账号是 404（i18n），不是空详情；每一段的
// 读失败都如实上抛——缺了一段还当详情答复，等于给管理员一个错的账号。
//
// 封禁的账号照样读得到：FindIgnoreStatus 而不是 Find，后台要看的就是被封的那一个。
func (s *adminSvc) AccountDetail(ctx context.Context, q AccountDetailQuery) (AccountDetail, error) {
	u, err := user_repo.User().FindIgnoreStatus(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	if u == nil {
		return AccountDetail{}, i18n.NewNotFoundError(ctx, code.UserNotFound)
	}
	isAdmin, err := user_repo.Admin().IsAdmin(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	adminCount, err := user_repo.Admin().Count(ctx)
	if err != nil {
		return AccountDetail{}, err
	}
	githubLogin, err := user_svc.User().GithubLogin(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	passkeys, err := webauthn_credential_repo.WebAuthnCredential().CountByUser(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	devices, err := accountDevices(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	sessions, err := accountSessions(ctx, q.ID, q.CurrentSID)
	if err != nil {
		return AccountDetail{}, err
	}
	tokens, err := accountTokens(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	data, err := accountData(ctx, q.ID)
	if err != nil {
		return AccountDetail{}, err
	}
	return AccountDetail{
		Account: AccountProfile{
			ID:        u.ID,
			Name:      u.DisplayName,
			Email:     u.Email,
			AvatarURL: u.AvatarURL,
			Status:    accountStatus(u.Status),
			IsAdmin:   isAdmin,
			Self:      u.ID == q.ActorID,
			CreatedAt: u.Createtime,
		},
		AdminCount:   adminCount,
		GithubLogin:  githubLogin,
		PasskeyCount: passkeys,
		Devices:      devices,
		Sessions:     sessions,
		Tokens:       tokens,
		Data:         data,
	}, nil
}

// accountDevices 读账号的在用设备，并批量问一次中继在线态（与设备列表同一口径）。
func accountDevices(ctx context.Context, userID int64) ([]AccountDevice, error) {
	rows, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	refs := make([]relay_svc.DaemonRef, len(rows))
	for i, d := range rows {
		refs[i] = relay_svc.DaemonRef{AccountID: userID, Fingerprint: d.Fingerprint}
	}
	online := daemonsOnline(ctx, refs)
	out := make([]AccountDevice, 0, len(rows))
	for i, d := range rows {
		out = append(out, AccountDevice{
			ID:         d.ID,
			Name:       d.EffectiveName(),
			Kind:       d.Kind,
			Version:    d.Version,
			Online:     online[i] && d.Kind != device_entity.KindCLI,
			LastSeenAt: d.LastSeenAt,
		})
	}
	return out, nil
}

// accountSessions 读账号的网页登录清单，sid 一律换成句柄；只有这次请求自己的那一条
// 带 current。
func accountSessions(ctx context.Context, userID int64, currentSID string) ([]AccountSession, error) {
	list, err := auth_svc.Default().ListSessions(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]AccountSession, 0, len(list))
	for _, info := range list {
		out = append(out, AccountSession{
			Handle:       session.Handle(info.SID),
			UserAgent:    info.UserAgent,
			IP:           info.IP,
			CreatedAt:    info.CreatedAt,
			LastActiveAt: info.LastActiveAt,
			Current:      currentSID != "" && info.SID == currentSID,
		})
	}
	return out, nil
}

// accountTokens 读账号的个人令牌清单，只取四格元数据（名称、创建、最后使用、到期）：
// 仓储那一行还带着密钥摘要，它不进这份形状，也就不可能进答复（Hard invariant）。
func accountTokens(ctx context.Context, userID int64) ([]AccountToken, error) {
	rows, err := personal_token_repo.PersonalToken().ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]AccountToken, 0, len(rows))
	for _, t := range rows {
		out = append(out, AccountToken{
			ID:         t.ID,
			Name:       t.Name,
			CreatedAt:  t.Createtime,
			LastUsedAt: t.LastUsedAt,
			ExpiresAt:  t.ExpiresAt,
		})
	}
	return out, nil
}

// accountData 读四格数字。同步数据与保存的对话大小复用账号清单的批量查询（口径只有
// 一份），供应商个数是一条只数行的 COUNT。
func accountData(ctx context.Context, userID int64) (AccountData, error) {
	ids := []int64{userID}
	syncBytes, err := sync_repo.SyncObject().StorageBytesByUsers(ctx, ids)
	if err != nil {
		return AccountData{}, err
	}
	saved, err := agent_session_repo.Save().CountByUser(ctx, userID)
	if err != nil {
		return AccountData{}, err
	}
	savedBytes, err := agent_session_repo.DurableFrame().SavedSessionBytesByUsers(ctx, ids)
	if err != nil {
		return AccountData{}, err
	}
	providers, err := sync_repo.SyncObject().CountLiveByKind(ctx, userID, sync_entity.KindLLMProvider)
	if err != nil {
		return AccountData{}, err
	}
	return AccountData{
		SyncBytes:         syncBytes[userID],
		SavedSessions:     saved,
		SavedSessionBytes: savedBytes[userID],
		Providers:         providers,
	}, nil
}

// daemonPresence 是后台对中继在线态的全部需要：任意多个账号下的一批机器，一次往返
// 问完。只有真实实现答得了批量，所以按窄接口取用。
type daemonPresence interface {
	DaemonsOnlineAcross(ctx context.Context, refs []relay_svc.DaemonRef) ([]bool, error)
}

// daemonsOnline 是后台各页唯一的在线态读取：与 refs 逐格对应；答不了批量（未装配中继）
// 或 Redis 抖动时每一格都是离线——在线态只是一列，不该拖垮整页。
func daemonsOnline(ctx context.Context, refs []relay_svc.DaemonRef) []bool {
	if len(refs) == 0 {
		return nil
	}
	batch, ok := relay_svc.Default().(daemonPresence)
	if !ok {
		return make([]bool, len(refs))
	}
	online, err := batch.DaemonsOnlineAcross(ctx, refs)
	if err != nil || len(online) != len(refs) {
		return make([]bool, len(refs))
	}
	return online
}
