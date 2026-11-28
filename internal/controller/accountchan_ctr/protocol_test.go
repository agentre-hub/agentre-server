package accountchan_ctr

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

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

// lease_revoked 在这一版 pin 的 agentre-wire 里还没有对应的 Notification（任务 24 抬钉时
// 映射成 account_lease_revoked）：这一路**不发也不报错**，后面的信号照常编出来。
func TestEncodeSignals_SkipsLeaseRevokedUntilTheWireCarriesIt(t *testing.T) {
	payload, err := encodeNotification(accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked, Devices: []string{"fp-a"}})
	require.NoError(t, err)
	require.Nil(t, payload)

	sub := &fakeSubscription{ch: make(chan accountchan_svc.Frame, 2)}
	sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeLeaseRevoked}
	sub.ch <- accountchan_svc.Frame{Type: accountchan_svc.FrameTypeSyncVersion, Version: 42}
	close(sub.ch)
	frames := make(chan []byte, 2)
	encodeSignals(context.Background(), sub, frames)

	var got [][]byte
	for f := range frames {
		got = append(got, f)
	}
	require.Equal(t, [][]byte{{0x0a, 0x04, 0x0a, 0x02, 0x08, 0x2a}}, got)
}

type fakeSubscription struct{ ch chan accountchan_svc.Frame }

func (s *fakeSubscription) Signals() <-chan accountchan_svc.Frame { return s.ch }
func (s *fakeSubscription) Close()                                {}
