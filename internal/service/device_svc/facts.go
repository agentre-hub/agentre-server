package device_svc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_facts_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/device_repo"
	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

// FactsSvc 是设备情况上报（规格 2026-11-25「设备情况上报」）的服务端：每台设备只留
// 最后一份上报与 server 收到它的时刻，离线的设备照样交出它最后那一份。
//
// 刻意不并进 DeviceSvc：那是 Device Flow 与凭据生命周期的宽接口，别的包里有逐方法手写
// 的替身；读写设备情况的只有设备情况这三个端点（ISP）。线上形状直接是共享契约
// syncwire 的类型——桌面端、agentred 与本仓消费同一份定义，与引擎快照同一做法。
type FactsSvc interface {
	// Report 用调用方设备的这一份上报整体替换它的上一份。上报的是哪台设备只由凭据决定。
	Report(ctx context.Context, in ReportFactsInput) error
	// List 读账号下全部会跑会话的设备（桌面与 agentred，不含 cli）的最后一份上报；
	// 没上报过的设备也在（Reported=false）。
	List(ctx context.Context, userID int64) (*syncwire.DeviceFactsList, error)
	// Of 读账号下一台设备的最后一份上报。不归他、已撤销、不存在、不跑会话的设备一律
	// DeviceNotFound。
	Of(ctx context.Context, userID, deviceID int64) (*syncwire.DeviceFactsResponse, error)
}

// ReportFactsInput 是一次上报：账号、设备与形态全部取自已验证的凭据，不来自请求体。
type ReportFactsInput struct {
	UserID   int64
	DeviceID int64
	// Kind 是调用方设备的形态（库内 kind，由凭据解析时读出）；会话分支为空串。
	Kind   string
	Report *syncwire.DeviceFactsReport
}

type factsSvc struct {
	// now 是 server 收到上报的时刻，注入而不是就地 time.Now()，与本包 deviceSvc 同一形状。
	now func() int64
}

func newFactsSvc(now func() int64) *factsSvc { return &factsSvc{now: now} }

// defaultFacts 没有配置、只读两个已注册的 repo，所以不需要组合根装配。
var defaultFacts FactsSvc = newFactsSvc(func() int64 { return time.Now().UnixMilli() })

// Facts 取设备情况服务。
func Facts() FactsSvc { return defaultFacts }

// SetFacts 让控制器测试注入替身；传 nil 恢复成默认实现。
func SetFacts(s FactsSvc) {
	if s == nil {
		s = newFactsSvc(func() int64 { return time.Now().UnixMilli() })
	}
	defaultFacts = s
}

func (s *factsSvc) Report(ctx context.Context, in ReportFactsInput) error {
	// 只有会跑会话的设备才有「这台设备上的情况」：cli 设备、个人 token、网页对端与浏览器
	// 会话都没有。路由组已经拒掉 cli 与个人 token，这里按形态再判一次，不靠路由装配对。
	if in.UserID == 0 || in.DeviceID == 0 || !device_entity.RunsSessions(in.Kind) {
		return i18n.NewForbiddenError(ctx, code.Forbidden)
	}
	row, err := device_facts_entity.New(in.UserID, in.DeviceID, in.Report, s.now())
	switch {
	case errors.Is(err, device_facts_entity.ErrReportTooLarge):
		return i18n.NewErrorWithStatus(ctx, http.StatusRequestEntityTooLarge, code.InvalidParameter)
	case err != nil:
		// 错误文本只说是哪一类字段（device_facts_entity.invalid），不带取值——上报里有
		// 本机路径与版本串。
		logger.Ctx(ctx).Warn("device_svc.FactsReport: report rejected",
			zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID), zap.Error(err))
		return i18n.NewError(ctx, code.InvalidParameter)
	}
	prev, prevErr := device_facts_repo.DeviceFacts().FindByDevice(ctx, in.DeviceID)
	changed := true
	if prevErr != nil {
		// 查旧行失败不阻断上报落库；若落库成功则保守视为有变化，由信号触发前端重读。
		logger.Ctx(ctx).Warn("device_svc.FactsReport: find previous report failed",
			zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID), zap.Error(prevErr))
	} else {
		changed = !sameFactsContent(prev, in.Report)
	}
	if err := device_facts_repo.DeviceFacts().Upsert(ctx, row); err != nil {
		logger.Ctx(ctx).Error("device_svc.FactsReport: store report failed",
			zap.Int64("userId", in.UserID), zap.Int64("deviceId", in.DeviceID), zap.Error(err))
		return i18n.NewInternalError(ctx, code.ServerError)
	}
	if changed {
		// 仅在实质内容变化时发 device_presence，让开着的控制台页面重读最新设备情况；
		// 广播失败只记日志，不影响已经落库的上报。
		accountchan_svc.BroadcastSignalBestEffort(ctx, in.UserID, accountchan_svc.FrameTypeDevicePresence)
	}
	return nil
}

// sameFactsContent 比较旧上报与新上报除 collected_at / reported_at 之外的实质内容是否一致。
func sameFactsContent(prev *device_facts_entity.DeviceFacts, next *syncwire.DeviceFactsReport) bool {
	if prev == nil || next == nil {
		return false
	}
	oldReport, err := prev.DecodeReport()
	if err != nil {
		return false
	}
	oldCopy := *oldReport
	oldCopy.CollectedAt = 0
	newCopy := *next
	newCopy.CollectedAt = 0
	oldRaw, err := json.Marshal(oldCopy)
	if err != nil {
		return false
	}
	newRaw, err := json.Marshal(newCopy)
	if err != nil {
		return false
	}
	return bytes.Equal(oldRaw, newRaw)
}

func (s *factsSvc) List(ctx context.Context, userID int64) (*syncwire.DeviceFactsList, error) {
	// 设备清单只含在用设备：已撤销设备的上报行（撤销时删失败遗留的）因此不会出现。
	devices, err := device_repo.Device().ListByUser(ctx, userID)
	if err != nil {
		logger.Ctx(ctx).Error("device_svc.FactsList: list devices failed",
			zap.Int64("userId", userID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.DeviceListFailed)
	}
	rows, err := device_facts_repo.DeviceFacts().ListByUser(ctx, userID)
	if err != nil {
		logger.Ctx(ctx).Error("device_svc.FactsList: list facts failed",
			zap.Int64("userId", userID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	byDevice := make(map[int64]*device_facts_entity.DeviceFacts, len(rows))
	for _, row := range rows {
		byDevice[row.DeviceID] = row
	}
	out := &syncwire.DeviceFactsList{Devices: make([]syncwire.DeviceFactsEntry, 0, len(devices))}
	for _, d := range devices {
		if !device_entity.RunsSessions(d.Kind) {
			continue
		}
		out.Devices = append(out.Devices, syncwire.DeviceFactsEntry{
			DeviceID:            d.ID,
			Fingerprint:         d.Fingerprint,
			Name:                d.EffectiveName(),
			Kind:                d.Kind,
			DeviceFactsResponse: factsResponse(ctx, d.ID, byDevice[d.ID]),
		})
	}
	return out, nil
}

func (s *factsSvc) Of(ctx context.Context, userID, deviceID int64) (*syncwire.DeviceFactsResponse, error) {
	d, err := device_repo.Device().Find(ctx, deviceID)
	if err != nil {
		logger.Ctx(ctx).Error("device_svc.FactsOf: find device failed",
			zap.Int64("userId", userID), zap.Int64("deviceId", deviceID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	if !d.UsableBy(userID) || !device_entity.RunsSessions(d.Kind) {
		return nil, i18n.NewNotFoundError(ctx, code.DeviceNotFound)
	}
	row, err := device_facts_repo.DeviceFacts().FindByDevice(ctx, deviceID)
	if err != nil {
		logger.Ctx(ctx).Error("device_svc.FactsOf: find facts failed",
			zap.Int64("userId", userID), zap.Int64("deviceId", deviceID), zap.Error(err))
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	resp := factsResponse(ctx, deviceID, row)
	return &resp, nil
}

// factsResponse 把一行落库的上报转成读取应答；没有这一行就是「还没上报过」。
//
// 那一格解不开（不是合法的契约 JSON）时按没上报过呈现并记一条：一台设备的坏行不该让
// 账号下全部设备的情况都读不出来，它下一次上报就把这一行整个换掉。
func factsResponse(ctx context.Context, deviceID int64, row *device_facts_entity.DeviceFacts) syncwire.DeviceFactsResponse {
	if row == nil {
		return syncwire.DeviceFactsResponse{}
	}
	report, err := row.DecodeReport()
	if err != nil {
		logger.Ctx(ctx).Error("device_svc.factsResponse: stored report is unreadable",
			zap.Int64("deviceId", deviceID), zap.Error(err))
		return syncwire.DeviceFactsResponse{}
	}
	return syncwire.DeviceFactsResponse{Reported: true, ReportedAt: row.ReportedAt, Report: report}
}
