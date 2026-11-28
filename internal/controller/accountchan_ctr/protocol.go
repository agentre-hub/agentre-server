package accountchan_ctr

import (
	"fmt"

	"google.golang.org/protobuf/proto"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

func encodeNotification(signal accountchan_svc.Frame) ([]byte, error) {
	notification := &agentrewire.Notification{}
	switch signal.Type {
	case accountchan_svc.FrameTypeSyncVersion:
		if signal.Version < 0 {
			return nil, fmt.Errorf("account sync version must not be negative")
		}
		notification.Payload = &agentrewire.Notification_AccountSyncVersion{AccountSyncVersion: &agentrewire.AccountSyncVersion{Version: uint64(signal.Version)}}
	case accountchan_svc.FrameTypeMirrorChanged:
		notification.Payload = &agentrewire.Notification_AccountMirrorChanged{AccountMirrorChanged: &agentrewire.AccountMirrorChanged{}}
	case accountchan_svc.FrameTypeDevicePresence:
		notification.Payload = &agentrewire.Notification_AccountDevicePresence{AccountDevicePresence: &agentrewire.AccountDevicePresence{}}
	case accountchan_svc.FrameTypeLeaseRevoked:
		// 这一版 pin 的 agentre-wire 还没有 Notification.account_lease_revoked：不发（交回
		// nil，encodeSignals 跳过）、也不当成认不出的种类告警。抬钉时（任务 24）映射成
		// AccountLeaseRevoked{provider_keys}，并只发给 Devices 圈到的那台 agentred 的连接。
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown account channel signal %q", signal.Type)
	}
	return proto.Marshal(&agentrewire.WireFrame{Body: &agentrewire.WireFrame_Notification{
		Notification: notification,
	}})
}
