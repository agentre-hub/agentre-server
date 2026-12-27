package app_share_svc

import (
	"context"
	"encoding/json"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"

	"github.com/agentre-hub/agentre/pkg/syncwire"

	"github.com/agentre-hub/agentre-server/internal/model/entity/app_share_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/device_facts_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
)

// 一个应用能不能分享由应用自己声明（清单的 shareable），server 每次都读手上最新的那一份。
// 读到「不能」只拒绝，不动分享记录：值变回来之后同一条链接照常可用。
// 返回的 error 只表示这一次没查成。

// programShareable 看设备最后一次上报。设备离线或上报陈旧时用的仍是那一份；没报过、
// 报的里面没有这个应用、或读不懂，都按不能分享算。
func programShareable(ctx context.Context, deviceID int64, ref string) (bool, error) {
	repo := device_facts_repo.DeviceFacts()
	if repo == nil {
		return false, nil
	}
	row, err := repo.FindByDevice(ctx, deviceID)
	if err != nil || row == nil {
		return false, err
	}
	report, err := row.DecodeReport()
	if err != nil {
		logger.Ctx(ctx).Warn("app share device facts unreadable", zap.Int64("deviceId", deviceID), zap.Error(err))
		return false, nil
	}
	for _, app := range report.Apps {
		if app.ID == ref && app.Kind == syncwire.AppKindProgram {
			return app.Shareable, nil
		}
	}
	return false, nil
}

// webShareable 看账号同步上来的网页应用。这个账号下没有这条记录时可以分享：桌面端可能先
// 分享、后同步。已删除、读不懂、或这个标识不是网页应用，都按不能分享算。
func webShareable(ctx context.Context, userID int64, ref string) (bool, error) {
	repo := sync_repo.SyncObject()
	if repo == nil {
		return true, nil
	}
	obj, err := repo.Find(ctx, userID, ref)
	if err != nil {
		return false, err
	}
	if obj == nil {
		return true, nil
	}
	if obj.DeletedAt > 0 || obj.Kind != sync_entity.KindWebApp {
		return false, nil
	}
	var payload syncwire.WebAppPayload
	if err := json.Unmarshal([]byte(obj.Payload), &payload); err != nil {
		logger.Ctx(ctx).Warn("app share web app payload unreadable", zap.String("syncId", ref), zap.Error(err))
		return false, nil
	}
	return payload.Shareable, nil
}

// requireShareable 是管理一侧的检查：新建、重新开启、换前缀与更新内容之前调用。
func (s *Shares) requireShareable(ctx context.Context, userID int64, kind, ref, fingerprint string) error {
	var (
		allowed bool
		err     error
	)
	if kind == app_share_entity.KindWeb {
		allowed, err = webShareable(ctx, userID, ref)
	} else {
		device, derr := s.requireActiveDevice(ctx, userID, fingerprint)
		if derr != nil {
			return derr
		}
		allowed, err = programShareable(ctx, device.ID, ref)
	}
	if err != nil {
		return err
	}
	if !allowed {
		return i18n.NewError(ctx, code.AppShareNotAllowed)
	}
	return nil
}
