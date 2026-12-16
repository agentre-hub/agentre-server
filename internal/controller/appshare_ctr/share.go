// Package appshare_ctr 提供应用分享的管理端点控制器（列表、按引用查询、开启、更新、更新网页内容、删除）。
package appshare_ctr

import (
	"context"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/gin-gonic/gin"

	"github.com/agentre-hub/agentre-server/internal/api/appshare"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
)

// ShareService 是控制器依赖的服务窄接口（ISP），实现是 *app_share_svc.Shares。
type ShareService interface {
	List(ctx context.Context, userID int64) ([]app_share_svc.ShareView, error)
	GetByRef(ctx context.Context, userID int64, kind, ref, deviceFingerprint string) (*app_share_svc.ShareView, error)
	Open(ctx context.Context, userID int64, in app_share_svc.OpenInput) (*app_share_svc.ShareView, error)
	Update(ctx context.Context, userID, shareID int64, in app_share_svc.UpdateInput) (*app_share_svc.ShareView, error)
	UpdateContent(ctx context.Context, userID, shareID int64, html string) (*app_share_svc.ShareView, error)
	Delete(ctx context.Context, userID, shareID int64) error
}

// AppShare 是 /v1/app-shares 端点组的控制器。
type AppShare struct {
	svc ShareService
}

// New 构造控制器；svc 为 nil 时在请求期回落到 app_share_svc.Default()。
func New(svc ShareService) *AppShare {
	return &AppShare{svc: svc}
}

func (a *AppShare) service(ctx context.Context) (ShareService, error) {
	if a.svc != nil {
		return a.svc, nil
	}
	if def := app_share_svc.Default(); def != nil {
		return def, nil
	}
	return nil, i18n.NewInternalError(ctx, code.ServerError)
}

func toDTO(v app_share_svc.ShareView) appshare.Share {
	return appshare.Share{
		ID:                v.ID,
		Kind:              v.Kind,
		Ref:               v.Ref,
		DeviceFingerprint: v.DeviceFingerprint,
		MappingID:         v.MappingID,
		Prefix:            v.Prefix,
		URL:               v.URL,
		Status:            v.Status,
		HasPassword:       v.HasPassword,
		ExpiresAt:         v.ExpiresAt,
		OpenCount:         v.OpenCount,
		VisitorAware:      v.VisitorAware,
		UsesAgents:        v.UsesAgents,
		AgentAck:          v.AgentAck,
		Title:             v.Title,
		ContentSHA256:     v.ContentSHA256,
		CreatedAt:         v.CreatedAt,
		UpdatedAt:         v.UpdatedAt,
	}
}

func (a *AppShare) List(c *gin.Context, _ *appshare.ListRequest) (*appshare.ListResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc, err := a.service(ctx)
	if err != nil {
		return nil, err
	}
	views, err := svc.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	items := make([]appshare.Share, 0, len(views))
	for _, v := range views {
		items = append(items, toDTO(v))
	}
	return &appshare.ListResponse{Shares: items}, nil
}

func (a *AppShare) GetByRef(c *gin.Context, req *appshare.GetByRefRequest) (*appshare.GetByRefResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc, err := a.service(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.GetByRef(ctx, userID, req.Kind, req.Ref, req.DeviceFingerprint)
	if err != nil {
		return nil, err
	}
	return &appshare.GetByRefResponse{Share: toDTO(*view)}, nil
}

func (a *AppShare) Open(c *gin.Context, req *appshare.OpenRequest) (*appshare.OpenResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc, err := a.service(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.Open(ctx, userID, app_share_svc.OpenInput{
		Kind:              req.Kind,
		Ref:               req.Ref,
		DeviceFingerprint: req.DeviceFingerprint,
		MappingID:         req.MappingID,
		Title:             req.Title,
		Password:          req.Password,
		Expiry:            req.Expiry,
		VisitorAware:      req.VisitorAware,
		UsesAgents:        req.UsesAgents,
		AgentAck:          req.AgentAck,
		HTML:              req.HTML,
	})
	if err != nil {
		return nil, err
	}
	return &appshare.OpenResponse{Share: toDTO(*view)}, nil
}

func (a *AppShare) Update(c *gin.Context, req *appshare.UpdateRequest) (*appshare.UpdateResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc, err := a.service(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.Update(ctx, userID, req.ID, app_share_svc.UpdateInput{
		Status:       req.Status,
		RotatePrefix: req.RotatePrefix,
		Password:     req.Password,
		Expiry:       req.Expiry,
		Title:        req.Title,
		MappingID:    req.MappingID,
		VisitorAware: req.VisitorAware,
		UsesAgents:   req.UsesAgents,
		AgentAck:     req.AgentAck,
		HTML:         req.HTML,
	})
	if err != nil {
		return nil, err
	}
	return &appshare.UpdateResponse{Share: toDTO(*view)}, nil
}

func (a *AppShare) UpdateContent(c *gin.Context, req *appshare.UpdateContentRequest) (*appshare.UpdateContentResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc, err := a.service(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.UpdateContent(ctx, userID, req.ID, req.HTML)
	if err != nil {
		return nil, err
	}
	return &appshare.UpdateContentResponse{Share: toDTO(*view)}, nil
}

func (a *AppShare) Delete(c *gin.Context, req *appshare.DeleteRequest) (*appshare.DeleteResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	svc, err := a.service(ctx)
	if err != nil {
		return nil, err
	}
	if err := svc.Delete(ctx, userID, req.ID); err != nil {
		return nil, err
	}
	return &appshare.DeleteResponse{}, nil
}
