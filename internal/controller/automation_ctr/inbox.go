package automation_ctr

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/automation"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/automation_svc"
)

// RequestRun 把一次「立即运行」写成收件箱里的 remote 事件。调用方是浏览器会话或账号里的
// 任一桌面端；server 不执行自动化，只排队并提醒执行设备。
func (a *Automation) RequestRun(c *gin.Context, req *api.RunRequest) (*api.RunResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	result, err := automation_svc.Inbox().Enqueue(c.Request.Context(), automation_svc.EnqueueInboxInput{
		UserID:           userID,
		AutomationSyncID: req.AutomationSyncID,
		Source:           syncwire.AutomationEventSourceRemote,
	})
	if err != nil {
		return nil, serviceError(err)
	}
	return result, nil
}

// ClaimInbox 让执行设备认领自己的事件。账号、设备与形态全部取自凭据；请求体里只有条数。
func (a *Automation) ClaimInbox(c *gin.Context, req *api.InboxClaimRequest) (*api.InboxClaimResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	claim, err := automation_svc.Inbox().Claim(c.Request.Context(), automation_svc.ClaimInboxInput{
		UserID:   userID,
		DeviceID: ginctx.DeviceID(c),
		Kind:     ginctx.DeviceKind(c),
		Limit:    req.Limit,
	})
	if err != nil {
		return nil, serviceError(err)
	}
	return claim, nil
}

// AckInbox 确认调用设备已经持久处理的事件。确认即删除；未知 / 别人的 id 都回成功。
func (a *Automation) AckInbox(c *gin.Context, req *api.InboxAckRequest) (*api.InboxAckResponse, error) {
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	if err := automation_svc.Inbox().Ack(c.Request.Context(), automation_svc.AckInboxInput{
		UserID:   userID,
		DeviceID: ginctx.DeviceID(c),
		Kind:     ginctx.DeviceKind(c),
		EventIDs: req.EventIDs,
	}); err != nil {
		return nil, serviceError(err)
	}
	return &api.InboxAckResponse{}, nil
}
