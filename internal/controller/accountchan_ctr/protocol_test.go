package accountchan_ctr

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	agentrewire "github.com/agentre-hub/agentre/pkg/wire/agentrewire"

	"github.com/agentre-hub/agentre-server/internal/service/accountchan_svc"
)

func TestEncodeNotificationUsesSharedProtobufContract(t *testing.T) {
	payload, err := encodeNotification(accountchan_svc.Frame{
		Type:    accountchan_svc.FrameTypeSyncVersion,
		Version: 42,
	})

	require.NoError(t, err)
	require.Equal(t, []byte{0x0a, 0x04, 0x0a, 0x02, 0x08, 0x2a}, payload)
}

// lease_revoked 映射成 wire 的 Notification.account_lease_revoked{provider_keys}，且只发给被
// 点名（或不点名 = 每一台）的 daemon 连接；客户端连接（指纹为空）永远收不到。
func TestEncodeSignals_GivenLeaseRevoked_ThenOnlyTheTargetedDaemonConnectionGetsIt(t *testing.T) {
	revoked := func(devices ...string) accountchan_svc.Frame {
		return accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked, Devices: devices, ProviderKeys: []string{"openai"}}
	}
	want, err := proto.Marshal(&agentrewire.WireFrame{Body: &agentrewire.WireFrame_Notification{
		Notification: &agentrewire.Notification{Payload: &agentrewire.Notification_AccountLeaseRevoked{
			AccountLeaseRevoked: &agentrewire.AccountLeaseRevoked{ProviderKeys: []string{"openai"}}}}}})
	require.NoError(t, err)
	fence := []byte{0x0a, 0x04, 0x0a, 0x02, 0x08, 0x2a}

	cases := []struct {
		name        string
		fingerprint string
		frame       accountchan_svc.Frame
		want        [][]byte
	}{
		{"点名这台", "fp-a", revoked("fp-b", "fp-a"), [][]byte{want, fence}},
		{"不点名 = 每一台", "fp-a", revoked(), [][]byte{want, fence}},
		{"点名别的机器", "fp-a", revoked("fp-b"), [][]byte{fence}},
		{"客户端连接", "", revoked(), [][]byte{fence}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sub := &fakeSubscription{ch: make(chan accountchan_svc.Frame, 2)}
			sub.ch <- tc.frame
			sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeSyncVersion, Version: 42}
			close(sub.ch)
			frames := make(chan []byte, 2)
			encodeSignals(context.Background(), sub, frames, make(chan struct{}, 1), tc.fingerprint)
			var got [][]byte
			for f := range frames {
				got = append(got, f)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// 「复查连接」是服务端内部的信号（封禁之后叫各副本立即重跑连接守卫）：它不上线——对端
// 不认识它，也不该知道——而是变成这条连接上的一次复查请求，daemon 与客户端连接都收。
// 同一批里连来几条也只需要复查一次：复查问的是此刻的判据，不是第几条信号。
func TestEncodeSignals_GivenConnectionRecheck_ThenItRaisesARecheckAndIsNotForwarded(t *testing.T) {
	fence := []byte{0x0a, 0x04, 0x0a, 0x02, 0x08, 0x2a}
	for _, fingerprint := range []string{"fp-a", ""} {
		t.Run("fingerprint="+fingerprint, func(t *testing.T) {
			sub := &fakeSubscription{ch: make(chan accountchan_svc.Frame, 3)}
			sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeConnectionRecheck}
			sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeConnectionRecheck}
			sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeSyncVersion, Version: 42}
			close(sub.ch)
			frames := make(chan []byte, 3)
			rechecks := make(chan struct{}, 1)

			encodeSignals(context.Background(), sub, frames, rechecks, fingerprint)

			var got [][]byte
			for f := range frames {
				got = append(got, f)
			}
			require.Equal(t, [][]byte{fence}, got, "复查信号不该上线")
			require.Len(t, rechecks, 1, "复查信号要变成一次复查请求")
		})
	}
}

type fakeSubscription struct{ ch chan accountchan_svc.Frame }

func (s *fakeSubscription) Signals() <-chan accountchan_svc.Frame { return s.ch }
func (s *fakeSubscription) Close()                                {}

// 收件箱提醒映射成 wire 的 Notification.account_automation_inbox{device_fingerprints}。
// 它照常发给每条连接：桌面端的客户端连接没有机器身份（指纹为空），筛选在收到之后按
// 帧里的指纹做。空列表不点名任何设备，也照样上线。
func TestEncodeSignals_GivenAutomationInbox_ThenItCarriesTheNamedDevicesToEveryConnection(t *testing.T) {
	inbox := func(devices ...string) accountchan_svc.Frame {
		return accountchan_svc.Frame{Type: accountchan_svc.FrameTypeAutomationInbox, Devices: devices}
	}
	want := func(devices ...string) []byte {
		payload, err := proto.Marshal(&agentrewire.WireFrame{Body: &agentrewire.WireFrame_Notification{
			Notification: &agentrewire.Notification{Payload: &agentrewire.Notification_AccountAutomationInbox{
				AccountAutomationInbox: &agentrewire.AccountAutomationInbox{DeviceFingerprints: devices}}}}})
		require.NoError(t, err)
		return payload
	}
	fence := []byte{0x0a, 0x04, 0x0a, 0x02, 0x08, 0x2a}

	for name, tc := range map[string]struct {
		fingerprint string
		frame       accountchan_svc.Frame
		want        [][]byte
	}{
		"客户端连接也收到":     {"", inbox("fp-a"), [][]byte{want("fp-a"), fence}},
		"daemon 连接也收到": {"fp-b", inbox("fp-a"), [][]byte{want("fp-a"), fence}},
		"空列表不点名任何设备":   {"fp-a", inbox(), [][]byte{want(), fence}},
	} {
		t.Run(name, func(t *testing.T) {
			sub := &fakeSubscription{ch: make(chan accountchan_svc.Frame, 2)}
			sub.ch <- tc.frame
			sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeSyncVersion, Version: 42}
			close(sub.ch)
			frames := make(chan []byte, 2)
			encodeSignals(context.Background(), sub, frames, make(chan struct{}, 1), tc.fingerprint)
			var got [][]byte
			for f := range frames {
				got = append(got, f)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// 用量更新的提醒没有内容，每条连接都收（控制台与桌面端各自重读一次）。
func TestEncodeSignals_GivenUsageUpdated_ThenEveryConnectionGetsTheTypedNotification(t *testing.T) {
	want, err := proto.Marshal(&agentrewire.WireFrame{Body: &agentrewire.WireFrame_Notification{
		Notification: &agentrewire.Notification{Payload: &agentrewire.Notification_AccountUsageUpdated{
			AccountUsageUpdated: &agentrewire.AccountUsageUpdated{}}}}})
	require.NoError(t, err)
	for _, fingerprint := range []string{"", "fp-a"} {
		sub := &fakeSubscription{ch: make(chan accountchan_svc.Frame, 1)}
		sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeUsageUpdated}
		close(sub.ch)
		frames := make(chan []byte, 1)

		encodeSignals(context.Background(), sub, frames, make(chan struct{}, 1), fingerprint)

		require.Equal(t, want, <-frames)
	}
}
