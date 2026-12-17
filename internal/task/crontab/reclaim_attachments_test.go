package crontab

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/service/attachment_svc"
)

type stubAttachmentReclaimSvc struct {
	attachment_svc.AttachmentSvc
	called int
	err    error
}

func (s *stubAttachmentReclaimSvc) ReclaimUnreferenced(_ context.Context) (*attachment_svc.ReclaimStats, error) {
	s.called++
	if s.err != nil {
		return nil, s.err
	}
	return &attachment_svc.ReclaimStats{DeletedRows: 1}, nil
}

func TestReclaimReviewAttachments(t *testing.T) {
	prev := attachment_svc.Default()
	t.Cleanup(func() { attachment_svc.SetDefault(prev) })

	// 服务未初始化时安静跳过，不 panic。
	attachment_svc.SetDefault(nil)
	require.NoError(t, ReclaimReviewAttachments(context.Background()))

	// 正常触发服务回收。
	stub := &stubAttachmentReclaimSvc{}
	attachment_svc.SetDefault(stub)
	require.NoError(t, ReclaimReviewAttachments(context.Background()))
	assert.Equal(t, 1, stub.called)

	// 回收失败原样返回错误。
	boom := errors.New("db failed")
	stub.err = boom
	assert.ErrorIs(t, ReclaimReviewAttachments(context.Background()), boom)
}
