// Package admin_repo 是管理后台里不属于任何一个领域仓储的数据操作：今天是「把一个
// 账号名下的全部数据删干净」，它横跨会话、同步、设备、账号四组基线表，放进任何单
// 个领域仓储都会让那一组去认识另外三组的表。
package admin_repo

import (
	"context"

	"github.com/cago-frame/cago/database/db"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_flow_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/portforward_link_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_identity_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/webauthn_credential_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
)

//go:generate mockgen -source account.go -destination mock_admin_repo/mock_admin_repo.go

// AccountRepo 是「一个账号名下的全部数据」这一侧的数据访问。
type AccountRepo interface {
	// PurgeAccount 在调用方的事务里删掉该账号的全部数据行，users 最后。
	// 审计日志不在其中：它要活过账号，保留当时的邮箱作为对象名。
	PurgeAccount(ctx context.Context, userID int64) error
}

var defaultRepo AccountRepo

// Account 是仓储单例。
func Account() AccountRepo { return defaultRepo }

// RegisterAccount 装配仓储，由组合根调用。
func RegisterAccount(i AccountRepo) { defaultRepo = i }

// NewAccount 构造一份实现。
func NewAccount() AccountRepo { return &repo{} }

type repo struct{}

// purgeStep 是按账号删除的一步。
//
// entity 为空表示这张表没有仓储实体（sync_account_seqs 只有 NextVersion 读它），
// 用 sql 直删；其余走 dbutil.DeleteBatched，与本仓其它回收路径同一套语句形状——
// 这几张表稳态几十万到几百万行。注意分批并不缩短整个事务持锁的时间（删除与审计
// 同一个事务，锁要到提交才放），它管的是单条语句扫过的范围。
type purgeStep struct {
	entity any
	where  string
	sql    string
}

// purgeSteps 是删除顺序。硬要求只有两条：
//
//   - device_tokens 在 devices 之前——它没有 user_id 列，按所属设备的 id 删，
//     先把 devices 删了这条子查询就再也匹配不到任何令牌；
//   - users 最后——它是这一切的所有者，删掉之后就没有东西能定位这个账号了。
//
// 审计日志（admin_audit_logs）刻意不在清单里：它要活过账号。admin_bootstrap、
// server_settings、server_key_checks 也不是某个账号的数据。
var purgeSteps = []purgeStep{
	// 会话与保存的对话
	{entity: &agent_session_entity.DurableFrame{}, where: "user_id=?"},
	{entity: &agent_session_entity.DeleteTodo{}, where: "user_id=?"},
	{entity: &agent_session_entity.SessionSave{}, where: "user_id=?"},
	{entity: &agent_session_entity.SessionSummary{}, where: "user_id=?"},
	// 同步数据与头像
	{entity: &sync_entity.SyncObject{}, where: "user_id=?"},
	{entity: &sync_entity.SyncAvatar{}, where: "user_id=?"},
	{entity: &sync_entity.DeviceSyncState{}, where: "user_id=?"},
	{sql: "DELETE FROM `sync_account_seqs` WHERE user_id=?"},
	// 设备：令牌按设备 id 删（见上），设备本身在令牌之后
	{entity: &device_token_entity.DeviceToken{}, where: "device_id IN (SELECT `id` FROM `devices` WHERE user_id=?)"},
	{entity: &device_facts_entity.DeviceFacts{}, where: "user_id=?"},
	{entity: &sync_entity.DeviceLocalPath{}, where: "user_id=?"},
	{entity: &portforward_link_entity.PortForwardLink{}, where: "user_id=?"},
	// device_flow_codes 的主键是 device_code，只有 authorized_user_id 记得账号
	{entity: &device_flow_entity.DeviceFlowCode{}, where: "authorized_user_id=?"},
	{entity: &device_entity.Device{}, where: "user_id=?"},
	// 令牌、通行密钥、登录身份、管理员身份、用户设置、活动统计
	{entity: &personal_token_entity.PersonalToken{}, where: "user_id=?"},
	{entity: &webauthn_credential_entity.WebAuthnCredential{}, where: "user_id=?"},
	{entity: &user_identity_entity.UserIdentity{}, where: "user_id=?"},
	{entity: &user_entity.Admin{}, where: "user_id=?"},
	{entity: &user_entity.Settings{}, where: "user_id=?"},
	{entity: &activity_entity.DailyBucket{}, where: "user_id=?"},
	{entity: &user_entity.User{}, where: "id=?"},
}

// PurgeAccount 删掉该账号的全部数据行。事务由调用方开：审计要在同一个事务里写下，
// 任何一条删除失败都连带回滚审计与被删除的行。
func (r *repo) PurgeAccount(ctx context.Context, userID int64) error {
	for _, step := range purgeSteps {
		if step.entity == nil {
			if err := db.Ctx(ctx).Exec(step.sql, userID).Error; err != nil {
				return err
			}
			continue
		}
		if _, err := dbutil.DeleteBatched(ctx, step.entity, step.where, userID); err != nil {
			return err
		}
	}
	return nil
}
