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
			encodeSignals(context.Background(), sub, frames, tc.fingerprint)
			var got [][]byte
			for f := range frames {
				got = append(got, f)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

type fakeSubscription struct{ ch chan accountchan_svc.Frame }

func (s *fakeSubscription) Signals() <-chan accountchan_svc.Frame { return s.ch }
func (s *fakeSubscription) Close()                                {}
