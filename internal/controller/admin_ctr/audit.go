package admin_ctr

import (
	"encoding/json"

	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
)

// Audit 交出审计日志的一页。
func (a *Admin) Audit(c *gin.Context, req *api.AuditRequest) (*api.AuditResponse, error) {
	page, err := a.svc.AuditList(c.Request.Context(), admin_svc.AuditQuery{
		ActorID: req.ActorID,
		Action:  req.Action,
		SinceMs: req.SinceMs,
		Q:       req.Q,
		Page:    req.Page,
		Size:    req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.AuditResponse{
		Items:  make([]api.AuditItem, 0, len(page.Items)),
		Total:  page.Total,
		Actors: make([]api.AuditActorOption, 0, len(page.Actors)),
	}
	for _, item := range page.Items {
		var detail json.RawMessage
		// 空值必须是 null：直接塞一个长度为 0 的 RawMessage 序列化出来是空正文，不是合法 JSON。
		if len(item.Detail) > 0 {
			detail = item.Detail
		}
		resp.Items = append(resp.Items, api.AuditItem{
			ID:        item.ID,
			CreatedAt: item.CreatedAt,
			Actor: api.AuditActorRef{
				ID:    item.ActorID,
				Name:  item.ActorName,
				Email: item.ActorEmail,
			},
			Action: item.Action,
			Object: api.AuditObject{
				Type: item.ObjectType,
				ID:   item.ObjectID,
				Name: item.ObjectName,
			},
			IP:     item.IP,
			Detail: detail,
		})
	}
	for _, actor := range page.Actors {
		resp.Actors = append(resp.Actors, api.AuditActorOption{ID: actor.ID, Name: actor.Name})
	}
	return resp, nil
}
