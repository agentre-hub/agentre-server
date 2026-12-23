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
		// 只带作用域里的供应商；圈哪几台设备由 encodeSignals 按连接过滤（addressedTo），
		// 不上线——agentred 收到的就是「这几个供应商（空 = 全部）的租约作废了」。
		notification.Payload = &agentrewire.Notification_AccountLeaseRevoked{AccountLeaseRevoked: &agentrewire.AccountLeaseRevoked{
			ProviderKeys: signal.ProviderKeys,
		}}
	case accountchan_svc.FrameTypeAutomationInbox:
		// 设备指纹要上线：客户端连接没有机器身份，筛选由桌面端收到后按本机指纹做。
		notification.Payload = &agentrewire.Notification_AccountAutomationInbox{AccountAutomationInbox: &agentrewire.AccountAutomationInbox{
			DeviceFingerprints: signal.Devices,
		}}
	case accountchan_svc.FrameTypeUsageUpdated:
		notification.Payload = &agentrewire.Notification_AccountUsageUpdated{AccountUsageUpdated: &agentrewire.AccountUsageUpdated{}}
	default:
		return nil, fmt.Errorf("unknown account channel signal %q", signal.Type)
	}
	return proto.Marshal(&agentrewire.WireFrame{Body: &agentrewire.WireFrame_Notification{
		Notification: notification,
	}})
}
