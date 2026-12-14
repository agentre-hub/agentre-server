// Package automation_svc 是「自动化」在 server 一侧的服务层：运行记录的收下、落库与读取
// （规格 2026-12-10-automation「运行记录上报与查看」）。
//
// server 不执行自动化、不开会话、不跑脚本：运行记录由执行设备产生并上报，这里只做三件事
// ——判定这次上报是否来自那条自动化的执行设备、按 revision 收敛成一行、按上限保留。
package automation_svc

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/automation_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/automation_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 列表的默认与上限（spec「运行记录上报与查看」：默认 50，最多 200）。上限就是保留条数
// ——再要更多也只能在同一批里翻。
const (
	DefaultRunListLimit = 50
	MaxRunListLimit     = syncwire.AutomationRunsKeptPerAutomation
)

// RunSvc 是运行记录的服务端：执行设备上报、桌面端与网页端读取。
//
// 刻意与「自动化定义」那一条通道分开：定义住在 sync_objects 里整行覆盖，运行记录是追加型
// 日志，两者的写路径与并发模型完全不同。
type RunSvc interface {
	// Report 收下一批运行记录：账号、设备与形态全部取自已验证的凭据，不来自请求体。
	// 自动化在 server 上不存在（从没同步上来或已删除）的 run_uid 交回 Gone，客户端据此
	// 停止再上报它们。
	Report(ctx context.Context, in ReportRunsInput) (*syncwire.AutomationRunsResult, error)
	// List 读一条自动化的运行记录，新的在前。自动化已删除时 404——它的记录不再可见。
	List(ctx context.Context, in ListRunsInput) (*syncwire.AutomationRunsList, error)
	// LastRuns 读账号下每条自动化最近一次运行的状态与触发时刻（一条语句）。
	LastRuns(ctx context.Context, userID int64) (*syncwire.AutomationLastRunsList, error)
}

// ReportRunsInput 是一次上报。UserID / DeviceID / Kind 取自已验证的凭据。
type ReportRunsInput struct {
	UserID   int64
	DeviceID int64
	// Kind 是调用方设备的形态（库内 kind）。只有桌面端能做执行设备，这里再判一次，不靠
	// 路由装配对。
	Kind string
	Runs []syncwire.AutomationRunReport
}

// ListRunsInput 是一次列表读取。Limit <= 0 按默认值，超上限就地夹住。
type ListRunsInput struct {
	UserID           int64
	AutomationSyncID string
	Limit            int
}

// RejectedError 是「这一条记录明确被拒」：4xx + 一句只点名 run_uid 的原因。
//
// 它与 i18n 的错误分开走，理由与 ctl_svc.Error 相同：这条端点的调用方是另一端的代码
// （桌面端的上报器），它按状态码分流、不读文案；而文案里只能出现那条记录的不透明标识，
// 绝不能回显状态、原因或提示词——那里面有从外部拉来的内容。状态码只取桌面端会当「这条
// 记录本身有问题」的那几档（400 / 413 / 422），其余 4xx 它按「稍后再试」处理。
type RejectedError struct {
	Status int
	Msg    string
}

func (e *RejectedError) Error() string { return e.Msg }

type runSvc struct {
	// now 是 server 收到上报的时刻，注入而不是就地 time.Now()，与本包其它服务同一形状。
	now func() int64
}

func newRunSvc(now func() int64) *runSvc { return &runSvc{now: now} }

// defaultRun 只读三个已注册的 repo，没有配置，因此不需要组合根装配。
var defaultRun RunSvc = newRunSvc(func() int64 { return time.Now().UnixMilli() })

// Runs 取运行记录服务。
func Runs() RunSvc { return defaultRun }

// SetRuns 让控制器与接口测试注入替身；传 nil 恢复成默认实现。
func SetRuns(s RunSvc) {
	if s == nil {
		s = newRunSvc(func() int64 { return time.Now().UnixMilli() })
	}
	defaultRun = s
}

func (s *runSvc) Report(ctx context.Context, in ReportRunsInput) (*syncwire.AutomationRunsResult, error) {
	// 只有桌面端能做执行设备：cli 设备与个人 token 在路由组上就被拒（403，先于请求体
	// 绑定），这里按形态再判一次。
	if in.UserID == 0 || in.DeviceID == 0 || in.Kind != device_entity.KindDesktop {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	if len(in.Runs) == 0 {
		return emptyRunsResult(), nil
	}
	if len(in.Runs) > syncwire.AutomationReportMaxRuns {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusRequestEntityTooLarge, code.InvalidParameter)
	}
	// 上报的是哪台设备只由凭据决定；它是否还归这个账号、是否已撤销由 device_repo 判。
	device, err := device_repo.Device().Find(ctx, in.DeviceID)
	if err != nil {
		return nil, err
	}
	if !device.UsableBy(in.UserID) {
		return nil, i18n.NewForbiddenError(ctx, code.Forbidden)
	}

	// 先逐条校验：不合契约的那一条当场 4xx，一个字节都不落库，也不去问自动化。
	rows := make([]*automation_entity.Run, len(in.Runs))
	for i, report := range in.Runs {
		row, err := automation_entity.NewRun(in.UserID, device.Fingerprint, report, s.now())
		if err != nil {
			return nil, rejectedRun(report, err)
		}
		rows[i] = row
	}

	automations, err := s.liveAutomations(ctx, in.UserID, in.Runs)
	if err != nil {
		return nil, err
	}

	result := emptyRunsResult()
	touched := make(map[string]struct{}, len(automations))
	// 逐条处理而不是整批一个事务：同一 run_uid 的重发是幂等的，一条坏记录不该把整批
	// 已经合法的记录一起退掉（客户端会拆成逐条重发，正是靠这一点收敛）。
	for i, report := range in.Runs {
		payload, live := automations[report.AutomationSyncID]
		if !live {
			// 自动化在 server 上已经不存在：不落库，告诉客户端别再报这条。
			result.Gone = append(result.Gone, report.RunUID)
			continue
		}
		if err := s.authorizeReport(ctx, in.UserID, device.Fingerprint, payload, report.RunUID); err != nil {
			return nil, err
		}
		if err := automation_repo.Run().Save(ctx, rows[i]); err != nil {
			return nil, err
		}
		result.Accepted = append(result.Accepted, report.RunUID)
		touched[report.AutomationSyncID] = struct{}{}
	}

	for syncID := range touched {
		// 保留条数是读路径的上限，裁剪失败不该把已经落库的记录退回给客户端：下一条记录
		// 到来时还会再裁一次，多留几条只会让列表外多几行。
		if err := automation_repo.Run().Trim(ctx, in.UserID, syncID, syncwire.AutomationRunsKeptPerAutomation); err != nil {
			logger.Ctx(ctx).Warn("automation_svc.Report: trim runs failed",
				zap.Int64("userId", in.UserID), zap.String("automationSyncId", syncID), zap.Error(err))
		}
	}
	return result, nil
}

func (s *runSvc) List(ctx context.Context, in ListRunsInput) (*syncwire.AutomationRunsList, error) {
	if in.UserID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	// 自动化的定义由同步通路维护：删除（墓碑）之后它的运行记录不再可见，与「删除自动化」
	// 这条规则一致——记录还躺在库里，只是读不到了。
	obj, err := sync_repo.SyncObject().Find(ctx, in.UserID, in.AutomationSyncID)
	if err != nil {
		return nil, err
	}
	if !isLiveAutomation(obj) {
		return nil, i18n.NewNotFoundError(ctx, code.NotFound)
	}
	rows, err := automation_repo.Run().List(ctx, in.UserID, in.AutomationSyncID, clampRunListLimit(in.Limit))
	if err != nil {
		return nil, err
	}
	return &syncwire.AutomationRunsList{Runs: reportsOf(rows)}, nil
}

func (s *runSvc) LastRuns(ctx context.Context, userID int64) (*syncwire.AutomationLastRunsList, error) {
	if userID == 0 {
		return nil, i18n.NewUnauthorizedError(ctx, code.Unauthorized)
	}
	rows, err := automation_repo.Run().LastPerAutomation(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]syncwire.AutomationLastRun, 0, len(rows))
	if len(rows) == 0 {
		return &syncwire.AutomationLastRunsList{Runs: out}, nil
	}
	// 一次问回这些自动化的当前状态，把已经删除的那些滤掉：列表页按它着色，给一条不存在的
	// 自动化留着「最近一次运行」只会画出一个打不开的条目。
	syncIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		syncIDs = append(syncIDs, row.AutomationSyncID)
	}
	objects, err := sync_repo.SyncObject().FindMany(ctx, userID, syncIDs)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if !isLiveAutomation(objects[row.AutomationSyncID]) {
			continue
		}
		out = append(out, row.LastRun())
	}
	return &syncwire.AutomationLastRunsList{Runs: out}, nil
}

// liveAutomations 一次问回这批上报涉及的自动化对象，按同步标识归档成载荷。不在结果里的
// 同步标识表示「server 上没有这条自动化（从没同步上来 / 已删除 / 载荷损坏）」。
func (s *runSvc) liveAutomations(
	ctx context.Context, userID int64, reports []syncwire.AutomationRunReport,
) (map[string]*syncwire.AutomationPayload, error) {
	ids := make([]string, 0, len(reports))
	seen := make(map[string]struct{}, len(reports))
	for _, report := range reports {
		if _, ok := seen[report.AutomationSyncID]; ok {
			continue
		}
		seen[report.AutomationSyncID] = struct{}{}
		ids = append(ids, report.AutomationSyncID)
	}
	objects, err := sync_repo.SyncObject().FindMany(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*syncwire.AutomationPayload, len(objects))
	for _, syncID := range ids {
		obj := objects[syncID]
		if !isLiveAutomation(obj) {
			continue
		}
		var payload syncwire.AutomationPayload
		if err := json.Unmarshal([]byte(obj.Payload), &payload); err != nil {
			// 载荷在上行时已经过契约守卫，解不开只可能是数据被外部改坏了：把它当成
			// 「这条自动化不在了」，而不是在没有执行设备的情况下照收。
			logger.Ctx(ctx).Warn("automation_svc.Report: undecodable automation payload",
				zap.Int64("userId", userID), zap.String("automationSyncId", syncID))
			continue
		}
		out[syncID] = &payload
	}
	return out, nil
}

// authorizeReport 判定这条记录该不该由这台设备上报。
//
// 只有执行设备能上报（执行设备来自**存活载荷**里的 execution_device_fingerprint）。
// 例外只有一条：执行设备被改成另一台时，旧设备在它已经开出的那条记录上仍要能继续上报
// ——判据是这条 run_uid 已经归它。载荷里的执行设备为空（服务端新建、还没指定设备）时
// 没有哪台设备能被排除，照收；那种自动化在桌面端眼里就是「本机」。
func (s *runSvc) authorizeReport(
	ctx context.Context, userID int64, reporter string,
	payload *syncwire.AutomationPayload, runUID string,
) error {
	if payload.ExecutionDeviceFingerprint == "" || payload.ExecutionDeviceFingerprint == reporter {
		return nil
	}
	owner, found, err := automation_repo.Run().Reporter(ctx, userID, runUID)
	if err != nil {
		return err
	}
	if found && owner == reporter {
		return nil
	}
	logger.Ctx(ctx).Warn("automation_svc.Report: run reported by a device that does not own it",
		zap.Int64("userId", userID), zap.String("runUid", runUID))
	return &RejectedError{
		Status: http.StatusForbidden,
		Msg:    "run " + runUID + ": not the execution device of its automation",
	}
}

// rejectedRun 把「这一条记录不合契约」译成 4xx。文案只点名 run_uid 与字段名：记录里有
// 状态、原因与提示词，一个都不回显。run_uid 自己不合契约时连它都不回显。
func rejectedRun(report syncwire.AutomationRunReport, err error) error {
	field := automation_entity.InvalidField(err)
	if field == "run_uid" {
		return &RejectedError{Status: http.StatusBadRequest, Msg: "run_uid is invalid"}
	}
	return &RejectedError{
		Status: http.StatusBadRequest,
		Msg:    "run " + report.RunUID + ": " + field + " is invalid",
	}
}

// isLiveAutomation 判一个同步对象是不是「存活着的自动化定义」。
func isLiveAutomation(obj *sync_entity.SyncObject) bool {
	return obj != nil && obj.Kind == sync_entity.KindAutomation && !obj.IsDeleted()
}

// clampRunListLimit 把请求的条数收敛到 [1, MaxRunListLimit]；没给（<=0）按默认值。
func clampRunListLimit(limit int) int {
	switch {
	case limit <= 0:
		return DefaultRunListLimit
	case limit > MaxRunListLimit:
		return MaxRunListLimit
	default:
		return limit
	}
}

// emptyRunsResult 造一个两条清单都是空数组的结果：客户端按数组解，null 会被当成坏应答。
func emptyRunsResult() *syncwire.AutomationRunsResult {
	return &syncwire.AutomationRunsResult{Accepted: []string{}, Gone: []string{}}
}

// reportsOf 把落库的行投影成契约结构；空列表写成 []，不是 null。
func reportsOf(rows []*automation_entity.Run) []syncwire.AutomationRunReport {
	out := make([]syncwire.AutomationRunReport, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Report())
	}
	return out
}
