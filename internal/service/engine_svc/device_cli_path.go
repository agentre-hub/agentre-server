package engine_svc

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/pkg/i18n"

	"github.com/agentre-hub/agentre-server/internal/model/entity/sync_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/repository/sync_repo"
	"github.com/agentre-hub/agentre-server/internal/service/workspace_svc"
)

// device_cli_path 是（运行时类型, 设备）上的一个可执行文件路径（规格 2026-11-25「设置 › 设备」：
// 仅此设备的覆盖，空 = 自动探测）。身份在列上——ScopeSyncID 装运行时类型、AgentredFingerprint
// 装设备，服务端按这对自然键合并（sync_svc.hasNaturalKey）——正文只有 cli_path。
//
// 与桌面端 device_pref_svc.SetCLIPath 同一套：「空 = 自动探测」就是没有这一行，清空即落墓碑，
// 从没配过又清空则什么都不写。

// DeviceCLIPathView 是一条每设备 CLI 路径。CLIPath **刻意**下发浏览器：控制台要配它，就得先
// 读得回配过的值（与 CLIOverlayView 同一个理由）。
type DeviceCLIPathView struct {
	Runtime     string
	Fingerprint string
	CLIPath     string
}

// DeviceCLIPathWriteInput 是「把这台设备上这种运行时的 CLI 路径设成这个」。UserID 来自鉴权。
type DeviceCLIPathWriteInput struct {
	UserID      int64
	Runtime     string
	Fingerprint string
	CLIPath     string
}

// cliRuntimes 是自带 CLI、因此有路径可配的运行时（桌面端 agent_backend_entity 各 kind 的
// AllowsCLIPath）。OpenClaw / Hermes / ACP / builtin 没有本机 CLI。
var cliRuntimes = map[string]bool{"claudecode": true, "codex": true, "piagent": true, "antigravity": true}

func (s *profileSvc) ListDeviceCLIPaths(ctx context.Context, userID int64) ([]DeviceCLIPathView, error) {
	rows, err := sync_repo.SyncObject().ListByKinds(ctx, userID, []string{syncwire.KindDeviceCLIPath})
	if err != nil {
		return nil, err
	}
	out := make([]DeviceCLIPathView, 0, len(rows))
	for _, row := range rows {
		if row.IsDeleted() || row.ScopeSyncID == "" {
			continue
		}
		var p syncwire.DeviceCLIPathPayload
		if json.Unmarshal([]byte(row.Payload), &p) != nil {
			continue
		}
		out = append(out, DeviceCLIPathView{Runtime: row.ScopeSyncID, Fingerprint: row.AgentredFingerprint, CLIPath: p.CLIPath})
	}
	return out, nil
}

func (s *profileSvc) SetDeviceCLIPath(ctx context.Context, in DeviceCLIPathWriteInput) (*DeviceCLIPathView, error) {
	runtime, fingerprint, path := strings.TrimSpace(in.Runtime), strings.TrimSpace(in.Fingerprint), strings.TrimSpace(in.CLIPath)
	if !cliRuntimes[runtime] || fingerprint == "" {
		return nil, i18n.NewError(ctx, code.InvalidParameter)
	}
	if err := requireActiveAccountDevice(ctx, in.UserID, fingerprint); err != nil {
		return nil, err
	}
	key := sync_repo.NaturalKey{Kind: syncwire.KindDeviceCLIPath, ScopeSyncID: runtime, AgentredFingerprint: fingerprint}
	var saved *sync_entity.SyncObject
	if err := workspace_svc.WithOrgWriteTx(ctx, in.UserID, func(ctx context.Context) error {
		// 账号序列在 WithOrgWriteTx 里已经锁着：同账号的上行与直写在此串行，读到的就是最新的那一行。
		live, err := sync_repo.SyncObject().FindLiveByNaturalKeys(ctx, in.UserID, []sync_repo.NaturalKey{key})
		if err != nil {
			return err
		}
		row := live[key]
		switch {
		case row == nil && path == "":
			return nil
		case path == "":
			row.DeletedAt = s.now()
		default:
			if row == nil {
				now := s.now()
				row = &sync_entity.SyncObject{
					UserID: in.UserID, Kind: syncwire.KindDeviceCLIPath, SyncID: workspace_svc.NewOrgSyncID(now),
					ScopeSyncID: runtime, AgentredFingerprint: fingerprint, Createtime: now, Payload: `{}`,
				}
			}
			doc, ok := parseBackendDoc(row.Payload)
			if !ok {
				// 存着的正文不是 JSON 对象：没有可保留的键，按新正文写。
				doc = backendDoc{}
			}
			doc.setString("cli_path", &path)
			if row.Payload, err = doc.encode(); err != nil {
				return err
			}
		}
		saved = row
		return workspace_svc.WriteOrgRow(ctx, in.UserID, row)
	}); err != nil {
		return nil, err
	}
	if saved != nil {
		workspace_svc.BroadcastOrgWrite(ctx, in.UserID, saved.Version)
	}
	return &DeviceCLIPathView{Runtime: runtime, Fingerprint: fingerprint, CLIPath: path}, nil
}
