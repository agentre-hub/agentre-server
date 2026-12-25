package crontab

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/plugin_ui_svc"
)

type stubPluginUIReclaimSvc struct {
	plugin_ui_svc.PluginUISvc
	calls int
	err   error
}

func (s *stubPluginUIReclaimSvc) ReclaimUnreferenced(_ context.Context) (*plugin_ui_svc.ReclaimStats, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	return &plugin_ui_svc.ReclaimStats{DeletedRows: 1}, nil
}

func TestReclaimPluginUIFiles(t *testing.T) {
	prev := plugin_ui_svc.Default()
	t.Cleanup(func() { plugin_ui_svc.SetDefault(prev) })

	// 服务未装配时安静返回 nil。
	plugin_ui_svc.SetDefault(nil)
	require.NoError(t, ReclaimPluginUIFiles(context.Background()))

	// 正常调用转发到 ReclaimUnreferenced。
	stub := &stubPluginUIReclaimSvc{}
	plugin_ui_svc.SetDefault(stub)
	require.NoError(t, ReclaimPluginUIFiles(context.Background()))
	assert.Equal(t, 1, stub.calls)

	// 失败时原样向上返回错误。
	boom := errors.New("reclaim failed")
	stub.err = boom
	assert.ErrorIs(t, ReclaimPluginUIFiles(context.Background()), boom)
}
