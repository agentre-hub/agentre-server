package ctl_svc

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/personal_token_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

// 账号执行器的「立即运行」：agrctl 账号模式与 /v1/automations/run 同一份 JSON 请求，但
// 这里只负责把一次 remote 触发写进收件箱。server 从不执行自动化、不开会话、不跑脚本；
// 试运行要在执行设备上同步跑脚本，账号执行器做不了，因此是明确的用法错误。

// AutomationRunRequest 是一次运行请求（与桌面端 /ctl/v1/automation-run、agrctl 的
// internal/cli/ctlcmd/run.go 同一份 camelCase JSON）。
type AutomationRunRequest struct {
	AutomationID int64                    `json:"automationId"`
	DryRun       bool                     `json:"dryRun"`
	Caller       string                   `json:"caller"`
	CallerInfo   *AutomationRunCallerInfo `json:"callerInfo,omitempty"`
	Command      string                   `json:"command"`
}

// AutomationRunCallerInfo 是外部调用方上报的进程信息；server 只用它出现在错误 / 日志的
// 上下文里，不落库。
type AutomationRunCallerInfo struct {
	ParentProcess string `json:"parentProcess"`
	Pid           int64  `json:"pid"`
	Cwd           string `json:"cwd"`
}

// AutomationRunReply 是一次运行的结果。账号执行器的成功结果是 sent：事件已经交给执行设备。
type AutomationRunReply struct {
	Outcome      string `json:"outcome,omitempty"`
	RunID        int64  `json:"runId,omitempty"`
	Status       string `json:"status,omitempty"`
	Reason       string `json:"reason,omitempty"`
	DeviceName   string `json:"deviceName,omitempty"`
	DeviceOnline bool   `json:"deviceOnline,omitempty"`
}

// 运行结果词表与执行设备 / agrctl 同一套；账号执行器只会给出 sent。
const (
	automationRunOutcomeSent  = "sent"
	automationRunStatusQueued = "queued"
)

// RunAutomation 见 CtlSvc 接口注释。
func (s *ctlSvc) RunAutomation(
	ctx context.Context, caller Caller, req *AutomationRunRequest,
) (*AutomationRunReply, error) {
	if err := caller.requireScope(personal_token_entity.ScopeResourcesWrite); err != nil {
		return nil, err
	}
	if req == nil || req.AutomationID <= 0 {
		return nil, badRequest("automationId is required")
	}
	if req.DryRun {
		return nil, unsupported("dry run runs the data-source script on the automation's execution device; " +
			"the account executor only queues runs — run it on that device (in an Agentre session on it, or with --desktop there)")
	}
	st, err := loadState(ctx, caller)
	if err != nil {
		return nil, err
	}
	row := st.row(sync_entity.KindAutomation, req.AutomationID)
	if row == nil {
		return nil, notFound(automationKind(), req.AutomationID)
	}
	var payload syncwire.AutomationPayload
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		return nil, notFound(automationKind(), req.AutomationID)
	}
	if strings.TrimSpace(payload.ExecutionDeviceFingerprint) == "" {
		return nil, unsupported("automation %q has no execution device; set one in the automation editor before running it",
			strings.TrimSpace(payload.Name))
	}
	result, err := automation_svc.Inbox().Enqueue(ctx, automation_svc.EnqueueInboxInput{
		UserID: caller.UserID, AutomationSyncID: row.SyncID, Source: syncwire.AutomationEventSourceRemote,
	})
	if err != nil {
		return nil, err
	}
	logger.Ctx(ctx).Info("ctl_svc.RunAutomation: remote run queued",
		zap.Int64("userId", caller.UserID), zap.Int64("automationId", req.AutomationID),
		zap.String("syncId", row.SyncID), zap.String("eventId", result.EventID))
	return &AutomationRunReply{
		Outcome: automationRunOutcomeSent, Status: automationRunStatusQueued,
		DeviceName: result.Device.Name, DeviceOnline: result.Device.Online,
	}, nil
}

func automationKind() agentrewire.CtlKind { return agentrewire.CtlKind_CTL_KIND_AUTOMATION }
