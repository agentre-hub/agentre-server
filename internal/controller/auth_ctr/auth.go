package auth_ctr

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/cago-frame/cago/pkg/i18n"
	"github.com/cago-frame/cago/pkg/utils/httputils"
	"github.com/gin-gonic/gin"

	api "github.com/agentre-hub/agentre-server/internal/api/auth"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/pkg/redirectpath"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/oauth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/portforward_svc"
	"github.com/agentre-hub/agentre-server/internal/service/user_svc"
)

type Auth struct {
	insecureCookies bool
}

func NewAuth(insecureCookies bool) *Auth { return &Auth{insecureCookies: insecureCookies} }

// nextWithUserCode 是登录后的落点：先按 redirectpath.Local 收敛，再把设备流的 user_code 带回去
// （用户是从「输码」那一页被送去登录的，回来要接着那一步）。
func nextWithUserCode(next, userCode string) string {
	target := redirectpath.Local(next)
	if userCode == "" {
		return target
	}
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	// user_code 来自请求方（GithubAuthorizeRequest.UserCode 没有 binding 约束），
	// 拼进 query 前必须转义：不转义的话一个 & 就能往落点上再挂一个参数，一个 #
	// 就能把 query 整段截断。
	return target + sep + "user_code=" + url.QueryEscape(userCode)
}

func (a *Auth) GithubAuthorize(c *gin.Context, req *api.GithubAuthorizeRequest) error {
	state, err := auth_svc.Default().CreateOAuthState(c.Request.Context(), auth_svc.OAuthStatePayload{
		Next: redirectpath.Local(req.Next), UserCode: req.UserCode, IP: ginctx.ClientIP(c),
	})
	if err != nil {
		return i18n.NewInternalError(c.Request.Context(), code.OAuthExchangeFailed)
	}
	url := oauth_svc.DefaultGithub().BuildAuthorizeURL(state)
	c.Redirect(http.StatusFound, url)
	return nil
}

func (a *Auth) GithubCallback(c *gin.Context, req *api.GithubCallbackRequest) error {
	ctx := c.Request.Context()

	payload, err := auth_svc.Default().ConsumeOAuthState(ctx, req.State)
	if err != nil || payload == nil {
		c.Redirect(http.StatusFound, "/login?err=oauth_state_invalid")
		return nil
	}
	if req.Error == "access_denied" {
		c.Redirect(http.StatusFound, "/login?err=access_denied")
		return nil
	}
	accessTok, err := oauth_svc.DefaultGithub().ExchangeCode(ctx, req.Code)
	if err != nil {
		c.Redirect(http.StatusFound, "/login?err=oauth_exchange_failed")
		return nil
	}
	profile, err := oauth_svc.DefaultGithub().FetchProfile(ctx, accessTok)
	if err != nil {
		c.Redirect(http.StatusFound, "/login?err=oauth_profile_failed")
		return nil
	}
	if profile.Email == "" {
		c.Redirect(http.StatusFound, "/login?err=github_email_missing")
		return nil
	}
	u, err := user_svc.User().FindOrCreateFromGithub(ctx, user_svc.GithubProfile{
		GithubID:    strconv.FormatInt(profile.ID, 10),
		Login:       profile.Login,
		DisplayName: profile.Name,
		Email:       profile.Email,
		AvatarURL:   profile.AvatarURL,
		RawProfile:  profile.RawProfile,
	})
	if err != nil {
		// identity 存在但账号不可用（被封禁）是这条路径的常态，不是基础设施故障：
		// user_svc 在这种情形下返回 user_entity.Check 产出的成形错误，这里把它变成一次
		// 重定向而不是 500——同时也是不让调用方继续往下对 nil 账号解引用 u.ID 的关键。
		// 其它错误（真正的 DB/identity 查询故障）性质不同，仍按 500 处理。
		if target, ok := githubAccountErrRedirect(err); ok {
			c.Redirect(http.StatusFound, target)
			return nil
		}
		return i18n.NewInternalError(ctx, code.ServerError)
	}
	sid, sess, err := auth_svc.Default().StartSession(ctx, u.ID, session.Client{
		// UA 与 IP 只有这一刻取得到，之后会话清单全靠它们让用户认出自己的浏览器。
		UserAgent: c.Request.UserAgent(),
		IP:        ginctx.ClientIP(c),
	})
	if err != nil {
		return i18n.NewInternalError(ctx, code.ServerError)
	}
	session.SetCookie(c, auth_svc.Default().CookieName(), sid, sess.Lifetime(), a.insecureCookies)

	c.Redirect(http.StatusFound, nextWithUserCode(payload.Next, payload.UserCode))
	return nil
}

func (a *Auth) Logout(c *gin.Context, _ *api.LogoutRequest) (*api.LogoutResponse, error) {
	sid, _ := c.Cookie(auth_svc.Default().CookieName())
	if sid != "" {
		_ = auth_svc.Default().EndSession(c.Request.Context(), sid)
	}
	session.ClearCookie(c, auth_svc.Default().CookieName())
	return &api.LogoutResponse{}, nil
}

// ListSessions 列出当前账号的全部登录会话，并标出请求自己所在的那一条。
func (a *Auth) ListSessions(c *gin.Context, _ *api.ListSessionsRequest) (*api.ListSessionsResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	list, err := auth_svc.Default().ListSessions(ctx, userID)
	if err != nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	current, _ := c.Cookie(auth_svc.Default().CookieName())
	items := make([]api.SessionItem, 0, len(list))
	for _, info := range list {
		items = append(items, api.SessionItem{
			UserAgent:    info.UserAgent,
			IP:           info.IP,
			CreatedAt:    info.CreatedAt,
			LastActiveAt: info.LastActiveAt,
			Current:      info.SID == current,
		})
	}
	return &api.ListSessionsResponse{Sessions: items}, nil
}

// RevokeOtherSessions 结束除当前会话外的全部登录，返回实际撤销的条数。
func (a *Auth) RevokeOtherSessions(c *gin.Context, _ *api.RevokeOtherSessionsRequest) (
	*api.RevokeOtherSessionsResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	current, _ := c.Cookie(auth_svc.Default().CookieName())
	revoked, err := auth_svc.Default().EndOtherSessions(ctx, userID, current)
	if err != nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	return &api.RevokeOtherSessionsResponse{Revoked: revoked}, nil
}

func (a *Auth) Me(c *gin.Context, _ *api.MeRequest) (*api.MeResponse, error) {
	ctx := c.Request.Context()
	userID, err := ginctx.RequireUserID(c)
	if err != nil {
		return nil, err
	}
	u, err := user_svc.User().Find(ctx, userID)
	if err != nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	if u == nil {
		return nil, i18n.NewErrorWithStatus(ctx, http.StatusUnauthorized, code.UserNotFound)
	}
	resp := &api.MeResponse{
		UserID:      u.ID,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		AvatarURL:   u.AvatarURL,
	}

	// 填充 github_login。读不到就留空：一个附属字段不该让整个 /me 挂掉。
	if login, err := user_svc.User().GithubLogin(ctx, userID); err == nil {
		resp.GithubLogin = login
	}

	// 管理员身份是控制台入口的判据：查不到就按其它内部错误处理，不能悄悄当成非管理员。
	isAdmin, err := user_svc.User().IsAdmin(ctx, userID)
	if err != nil {
		return nil, i18n.NewInternalError(ctx, code.ServerError)
	}
	resp.IsAdmin = isAdmin

	resp.CSRFToken = ginctx.CSRFToken(c)
	resp.DeviceID = ginctx.DeviceID(c)
	portForward := portforward_svc.StatusForHost(ginctx.RequestHost(c))
	resp.PortForward = api.PortForwardStatus{
		Enabled:  portForward.Enabled,
		SameSite: portForward.SameSite,
	}
	return resp, nil
}

// githubAccountErrRedirect 把 user_svc.FindOrCreateFromGithub 在「账号这条路自己的
// 裁决」上返回的错误映射成 /login?err= 重定向目标：账号被封禁，以及这条登录本来要建
// 一个新账号、却被注册规则挡住（规格 2026-12-03「设置 · 注册规则只管新建账号」）。
// 其它错误（包括理论上的 UserNotFound——账号行本身缺失，当前没有账号删除功能所以
// 不可达——以及真正的基础设施故障）都不在这里处理，ok 返回 false 交给调用方按 500
// 处理。
func githubAccountErrRedirect(err error) (string, bool) {
	var he *httputils.Error
	if !errors.As(err, &he) {
		return "", false
	}
	switch he.Code {
	case code.UserBanned:
		return "/login?err=user_banned", true
	case code.RegistrationClosed:
		return "/login?err=registration_closed", true
	case code.EmailDomainNotAllowed:
		return "/login?err=email_domain_not_allowed", true
	}
	return "", false
}
