package admin_svc

import (
	"context"
	"encoding/json"

	"github.com/agentre-hub/agentre-server/internal/service/audit_svc"
)

// AuditQuery 是审计清单的筛选条件与分页窗口。Page 从 1 开始；Size 为 0 取缺省
// （50），超过上限（100）按上限。
type AuditQuery struct {
	ActorID int64
	Action  string
	SinceMs int64
	// Q 按对象名称或对象 ID 搜索。
	Q    string
	Page int
	Size int
}

// AuditItem 是一条审计记录。操作者的名字与邮箱、对象的名称都是当时的取值。
type AuditItem struct {
	ID         int64
	CreatedAt  int64
	ActorID    int64
	ActorName  string
	ActorEmail string
	Action     string
	ObjectType string
	ObjectID   string
	ObjectName string
	IP         string
	// Detail 是操作相关的补充信息（设置前后值、封禁原因），没有就是 nil。
	Detail json.RawMessage
}

// AuditActor 是筛选下拉里的一个操作者。
type AuditActor struct {
	ID   int64
	Name string
}

// AuditPage 是审计清单的一页。
type AuditPage struct {
	Items  []AuditItem
	Total  int64
	Actors []AuditActor
}

func (s *adminSvc) AuditList(ctx context.Context, q AuditQuery) (AuditPage, error) {
	page, size := q.Page, q.Size
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = audit_svc.DefaultPageSize
	}
	if size > audit_svc.MaxPageSize {
		size = audit_svc.MaxPageSize
	}
	entries, total, err := s.audit.List(ctx, audit_svc.Filter{
		ActorID: q.ActorID,
		Action:  q.Action,
		SinceMs: q.SinceMs,
		Q:       q.Q,
		Page:    page,
		Size:    size,
	})
	if err != nil {
		return AuditPage{}, err
	}
	actors, err := s.audit.Actors(ctx)
	if err != nil {
		return AuditPage{}, err
	}
	out := AuditPage{
		Items:  make([]AuditItem, 0, len(entries)),
		Total:  total,
		Actors: make([]AuditActor, 0, len(actors)),
	}
	for _, e := range entries {
		var detail json.RawMessage
		if e.Detail != "" {
			detail = json.RawMessage(e.Detail)
		}
		out.Items = append(out.Items, AuditItem{
			ID:         e.ID,
			CreatedAt:  e.Createtime,
			ActorID:    e.ActorID,
			ActorName:  e.ActorName,
			ActorEmail: e.ActorEmail,
			Action:     e.Action,
			ObjectType: e.ObjectType,
			ObjectID:   e.ObjectID,
			ObjectName: e.ObjectName,
			IP:         e.IP,
			Detail:     detail,
		})
	}
	for _, a := range actors {
		out.Actors = append(out.Actors, AuditActor{ID: a.ID, Name: a.Name})
	}
	return out, nil
}
