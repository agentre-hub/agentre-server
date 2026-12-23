// Package admin_repo 是管理后台里不属于任何一个领域仓储的数据操作：今天是「把一个
// 账号名下的全部数据删干净」，它横跨会话、同步、设备、账号四组基线表，放进任何单
// 个领域仓储都会让那一组去认识另外三组的表。
package admin_repo

import (
	"context"

	"github.com/agentre-hub/agentre-server/internal/model/entity/activity_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/agent_session_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/attachment_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_flow_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/git_repo_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_preinstall_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/plugin_ui_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/portforward_link_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_identity_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/webauthn_credential_entity"
	"github.com/agentre-hub/agentre-server/internal/repository/dbutil"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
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
// purge 不为空表示这一步交给别的仓储：同步数据（含 sync_objects / sync_avatars）的
// 语句只能写在 sync_repo。其余走 dbutil.DeleteBatched，与本仓其它回收路径同一套语句
// 形状——这几张表稳态几十万到几百万行。注意分批并不缩短整个事务持锁的时间（删除与
// 审计同一个事务，锁要到提交才放），它管的是单条语句扫过的范围。
type purgeStep struct {
	entity any
	where  string
	purge  func(ctx context.Context, userID int64) error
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
	// 同步数据、头像、账号序列与本机路径，由 sync_repo 删
	{purge: func(ctx context.Context, userID int64) error { return sync_repo.SyncState().PurgeAccount(ctx, userID) }},
	// 托管 git 仓库元数据（磁盘目录在事务提交后由 admin_svc 删除）
	{entity: &git_repo_entity.GitRepo{}, where: "user_id=?"},
	// 审阅附件元数据（文件卷目录在事务提交后由 admin_svc 删除）
	{entity: &attachment_entity.ReviewAttachment{}, where: "account_id=?"},
	// 插件界面文件元数据（文件卷目录在事务提交后由 admin_svc 删除）
	{entity: &plugin_ui_entity.PluginUIFile{}, where: "user_id=?"},
	// 附带插件的预装记录：随账号一起删，重建账号不会继承旧记录
	{entity: &plugin_preinstall_entity.PluginPreinstall{}, where: "user_id=?"},
	// 设备：令牌按设备 id 删（见上），设备本身在令牌之后
	{entity: &device_token_entity.DeviceToken{}, where: "device_id IN (SELECT `id` FROM `devices` WHERE user_id=?)"},
	{entity: &device_facts_entity.DeviceFacts{}, where: "user_id=?"},
	{entity: &portforward_link_entity.PortForwardLink{}, where: "user_id=?"},
	{entity: &app_share_entity.AppShareContent{}, where: "user_id=?"},
	{entity: &app_share_entity.AppShare{}, where: "user_id=?"},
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
	// token 用量要排在 user_settings 之后：在途的拉取落库前锁那一行复核开关，删设置行
	// 在前，拉取要么先写完（随后被这里删掉），要么等删除提交后读到没有行。
	{entity: &activity_entity.TokenDailyBucket{}, where: "user_id=?"},
	{entity: &activity_entity.TokenCursor{}, where: "user_id=?"},
	{entity: &user_entity.User{}, where: "id=?"},
}

// PurgeAccount 删掉该账号的全部数据行。事务由调用方开：审计要在同一个事务里写下，
// 任何一条删除失败都连带回滚审计与被删除的行。
func (r *repo) PurgeAccount(ctx context.Context, userID int64) error {
	for _, step := range purgeSteps {
		if step.purge != nil {
			if err := step.purge(ctx, userID); err != nil {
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
