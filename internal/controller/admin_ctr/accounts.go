package admin_ctr

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/logger"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/admin"
	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/service/admin_svc"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
)

// Accounts 交出后台账号清单的一页（规格 2026-12-03「账号」）。self 由服务层按
// 当前管理员判定，这里只把操作者 id 传下去。
func (a *Admin) Accounts(c *gin.Context, req *api.AccountsRequest) (*api.AccountsResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	page, err := a.svc.Accounts(c.Request.Context(), actor.ID, admin_svc.AccountQuery{
		Q:      req.Q,
		Status: req.Status,
		Role:   req.Role,
		Page:   req.Page,
		Size:   req.PageSize,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.AccountsResponse{
		Items: make([]api.AccountItem, 0, len(page.Items)),
		Total: page.Total,
	}
	for _, item := range page.Items {
		resp.Items = append(resp.Items, api.AccountItem{
			ID:           item.ID,
			Name:         item.Name,
			Email:        item.Email,
			AvatarURL:    item.AvatarURL,
			Status:       item.Status,
			IsAdmin:      item.IsAdmin,
			Self:         item.Self,
			DeviceCount:  item.DeviceCount,
			StorageBytes: item.StorageBytes,
			LastOnline: api.AccountLastOnline{
				Online: item.LastOnline.Online,
				At:     item.LastOnline.At,
			},
			CreatedAt: item.CreatedAt,
		})
	}
	return resp, nil
}

// BanAccount 封禁一个账号（规格 2026-12-03「账号」、决策 15）。操作者只从
// middleware.AdminActor 取；原因原样交给服务层裁剪、限长并写进审计。
func (a *Admin) BanAccount(c *gin.Context, req *api.BanAccountRequest) (*api.AccountStatusResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.Ban(c.Request.Context(), adminActor(actor), req.ID, req.Reason); err != nil {
		return nil, err
	}
	return &api.AccountStatusResponse{Status: "banned"}, nil
}

// UnbanAccount 解封一个账号：恢复登录能力，设备需要重新登录（决策 15）。
func (a *Admin) UnbanAccount(c *gin.Context, req *api.UnbanAccountRequest) (*api.AccountStatusResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.Unban(c.Request.Context(), adminActor(actor), req.ID); err != nil {
		return nil, err
	}
	return &api.AccountStatusResponse{Status: "active"}, nil
}

// GrantAdmin 授予管理员身份（规格 2026-12-03「账号」、决策 5）。
func (a *Admin) GrantAdmin(c *gin.Context, req *api.GrantAdminAccountRequest) (*api.AccountRoleResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.GrantAdmin(c.Request.Context(), adminActor(actor), req.ID); err != nil {
		return nil, err
	}
	return &api.AccountRoleResponse{IsAdmin: true}, nil
}

// RevokeAdmin 撤销管理员身份：至少保留一位，最后一位会被服务层拒绝（决策 5）。
func (a *Admin) RevokeAdmin(c *gin.Context, req *api.RevokeAdminAccountRequest) (*api.AccountRoleResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	if err := a.svc.RevokeAdmin(c.Request.Context(), adminActor(actor), req.ID); err != nil {
		return nil, err
	}
	return &api.AccountRoleResponse{IsAdmin: false}, nil
}

func adminActor(actor middleware.Actor) admin_svc.Actor {
	return admin_svc.Actor{ID: actor.ID, Name: actor.Name, Email: actor.Email, IP: actor.IP}
}

// SignOutAll 让一个账号退出所有登录（规格 2026-12-03「账号」）。对自己的账号是
// 「退出其它登录」：这次请求自己的 sid 从 cookie 取，服务层只保留它，不会结束它。
func (a *Admin) SignOutAll(c *gin.Context, req *api.SignOutAllAccountRequest) (
	*api.SignOutAllAccountResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	current, _ := c.Cookie(auth_svc.Default().CookieName())
	ended, err := a.svc.SignOutAll(c.Request.Context(), adminActor(actor), current, req.ID)
	if err != nil {
		return nil, err
	}
	return &api.SignOutAllAccountResponse{EndedSessions: ended}, nil
}

// maxDeleteAccountBody 是一次删除请求的正文上限：正文里只有一个确认邮箱。
const maxDeleteAccountBody = 4 << 10

// DeleteAccount 永久删除一个账号及其全部数据（规格 2026-12-03「账号」删除账号）。
//
// 它是一条自己写信封的裸 gin 处理器：mux 的绑定对 DELETE 只读查询串、不读正文
// （cago server/mux/binding.go），而确认邮箱按契约在 JSON 正文里。成功与拒绝的信封
// 与其它后台端点一致：错误码原样透出，比较与拒绝都在服务层。
func (a *Admin) DeleteAccount(c *gin.Context) {
	ctx := c.Request.Context()
	actor, ok := middleware.AdminActor(ctx)
	if !ok {
		// 路由组保证走到这里的请求都有操作者；没有就是装配错了，不能猜一个去写审计。
		logger.Ctx(ctx).Error("admin_ctr.DeleteAccount: 请求上下文里没有管理员操作者")
		_ = httputils.HandleError(c, i18n.NewInternalError(ctx, code.ServerError))
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID < 1 {
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	var req api.DeleteAccountRequest
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, maxDeleteAccountBody))
	if err := dec.Decode(&req); err != nil {
		// 正文整体解不开（含空正文）：当场拒绝，不拿一次注定失败的删除去打服务层。
		_ = httputils.HandleError(c, i18n.NewError(ctx, code.InvalidParameter))
		return
	}
	if err := a.svc.DeleteAccount(ctx, adminActor(actor), accountID, req.ConfirmEmail); err != nil {
		_ = httputils.HandleError(c, err)
		return
	}
	httputils.HandleResp(c, &api.DeleteAccountResponse{Deleted: true})
}

// AccountDetail 交出一个账号的详情（规格 2026-12-03「账号」详情）。
//
// 这次请求自己的会话 sid 从 cookie 取：它只用来在清单里标出「当前这一条」，服务层
// 立刻换成句柄，答复里没有 sid。读 cookie 只认这次部署的 CookieName()（https 下带
// __Host- 前缀），与中间件同一个判据。
func (a *Admin) AccountDetail(c *gin.Context, req *api.AccountDetailRequest) (*api.AccountDetailResponse, error) {
	actor, _ := middleware.AdminActor(c.Request.Context())
	current, _ := c.Cookie(auth_svc.Default().CookieName())
	detail, err := a.svc.AccountDetail(c.Request.Context(), admin_svc.AccountDetailQuery{
		ID:         req.ID,
		ActorID:    actor.ID,
		CurrentSID: current,
	})
	if err != nil {
		return nil, err
	}
	resp := &api.AccountDetailResponse{
		Account: api.AccountProfile{
			ID:        detail.Account.ID,
			Name:      detail.Account.Name,
			Email:     detail.Account.Email,
			AvatarURL: detail.Account.AvatarURL,
			Status:    detail.Account.Status,
			IsAdmin:   detail.Account.IsAdmin,
			Self:      detail.Account.Self,
			CreatedAt: detail.Account.CreatedAt,
		},
		AdminCount:   detail.AdminCount,
		GithubLogin:  detail.GithubLogin,
		PasskeyCount: detail.PasskeyCount,
		Devices:      make([]api.AccountDevice, 0, len(detail.Devices)),
		Sessions:     make([]api.AccountSession, 0, len(detail.Sessions)),
		Tokens:       make([]api.AccountToken, 0, len(detail.Tokens)),
		Data: api.AccountData{
			SyncBytes:         detail.Data.SyncBytes,
			SavedSessions:     detail.Data.SavedSessions,
			SavedSessionBytes: detail.Data.SavedSessionBytes,
			Providers:         detail.Data.Providers,
		},
	}
	for _, d := range detail.Devices {
		resp.Devices = append(resp.Devices, api.AccountDevice{
			ID:         d.ID,
			Name:       d.Name,
			Kind:       d.Kind,
			Version:    d.Version,
			Online:     d.Online,
			LastSeenAt: d.LastSeenAt,
		})
	}
	for _, s := range detail.Sessions {
		resp.Sessions = append(resp.Sessions, api.AccountSession{
			Handle:       s.Handle,
			UserAgent:    s.UserAgent,
			IP:           s.IP,
			CreatedAt:    s.CreatedAt,
			LastActiveAt: s.LastActiveAt,
			Current:      s.Current,
		})
	}
	for _, t := range detail.Tokens {
		resp.Tokens = append(resp.Tokens, api.AccountToken{
			ID:         t.ID,
			Name:       t.Name,
			CreatedAt:  t.CreatedAt,
			LastUsedAt: t.LastUsedAt,
			ExpiresAt:  t.ExpiresAt,
		})
	}
	return resp, nil
}
