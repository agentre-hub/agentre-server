package task

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/activity_svc"
)

type stoppedRefresher struct{ stops int }

func (*stoppedRefresher) Trigger(context.Context, int64) {}
func (r *stoppedRefresher) Stop(ctx context.Context) {
	if ctx.Err() == nil {
		r.stops++
	}
}

// 进程退出时停掉后台的用量拉取，并给它一段还没过期的时间收尾。
func TestUsageRefreshResident_CloseHandle_StopsTheRefresher(t *testing.T) {
	refresher := &stoppedRefresher{}
	prev := activity_svc.Refresher()
	activity_svc.SetRefresher(refresher)
	t.Cleanup(func() { activity_svc.SetRefresher(prev) })
	component := UsageRefreshResident()
	ctx, cancel := context.WithCancel(context.Background())
	require.NoError(t, component.Start(ctx, nil))
	cancel()

	component.CloseHandle()

	assert.Equal(t, 1, refresher.stops)
}
