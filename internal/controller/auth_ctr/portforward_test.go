package auth_ctr_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/agentre-hub/agentre-server/internal/api"
	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_entity"
	"github.com/agentre-hub/agentre-server/internal/model/entity/user_identity_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/runtimesettings"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_identity_repo/mock_user_identity_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo"
	"github.com/agentre-hub/agentre-server/internal/repository/user_repo/mock_user_repo"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type portForwardBody struct {
	Enabled  bool `json:"enabled"`
	SameSite bool `json:"same_site"`
}

// /v1/auth/me 的 port_forward 说明控制台此刻能不能尝试内嵌转发：未开启、开启且与访问
// 主机同站、开启但不同站三种结果必须分得开；X-Forwarded-Host 只在可信代理后面才作数。
func TestMe_PortForwardStatus(t *testing.T) {
	tests := []struct {
		name          string
		domain        string
		trusted       []string
		peer          string
		host          string
		forwardedHost string
		want          portForwardBody
	}{
		{
			name:   "未设置转发域时关闭且不同站",
			domain: "",
			host:   "app.example.com",
			want:   portForwardBody{Enabled: false, SameSite: false},
		},
		{
			name:   "控制台与转发域同站",
			domain: "fw.example.com",
			host:   "app.example.com",
			want:   portForwardBody{Enabled: true, SameSite: true},
		},
		{
			name:   "IP 访问不同站",
			domain: "fw.example.com",
			host:   "192.168.1.2:8443",
			want:   portForwardBody{Enabled: true, SameSite: false},
		},
		{
			name:   "localhost 与 fw.localhost 不同站",
			domain: "fw.localhost",
			host:   "localhost:8443",
			want:   portForwardBody{Enabled: true, SameSite: false},
		},
		{
			name:          "可信代理转发的 Host 参与判断",
			domain:        "fw.example.com",
			trusted:       []string{"10.0.0.0/8"},
			peer:          "10.0.0.1:1234",
			host:          "console.internal:8080",
			forwardedHost: "APP.Example.COM.:443",
			want:          portForwardBody{Enabled: true, SameSite: true},
		},
		{
			name:          "不可信来源的 X-Forwarded-Host 不采信",
			domain:        "fw.example.com",
			peer:          "203.0.113.9:1234",
			host:          "192.168.1.2:8443",
			forwardedHost: "app.example.com",
			want:          portForwardBody{Enabled: true, SameSite: false},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gin.SetMode(gin.TestMode)
			testutils.Redis(t)

			ctrl := gomock.NewController(t)
			t.Cleanup(ctrl.Finish)

			userMock := mock_user_repo.NewMockUserRepo(ctrl)
			identityMock := mock_user_identity_repo.NewMockUserIdentityRepo(ctrl)
			adminMock := mock_user_repo.NewMockAdminRepo(ctrl)

			const uid = int64(7201)
			userMock.EXPECT().Find(gomock.Any(), uid).Return(&user_entity.User{
				ID: uid, Email: "portforward@example.com", Status: 1,
			}, nil)
			identityMock.EXPECT().
				FindByUserAndProvider(gomock.Any(), uid, user_identity_entity.ProviderGithub).
				Return(nil, nil)
			adminMock.EXPECT().IsAdmin(gomock.Any(), uid).Return(false, nil)

			user_repo.RegisterUser(userMock)
			user_identity_repo.RegisterUserIdentity(identityMock)
			user_repo.RegisterAdmin(adminMock)
			t.Cleanup(func() {
				user_repo.RegisterUser(nil)
				user_identity_repo.RegisterUserIdentity(nil)
				user_repo.RegisterAdmin(nil)
			})

			prev := runtimesettings.Current()
			t.Cleanup(func() { runtimesettings.Set(prev) })
			v := prev
			v.PortForwardDomain = tt.domain
			v.TrustedProxies = tt.trusted
			runtimesettings.Set(v)

			auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))

			testMux := muxtest.NewTestMux()
			require.NoError(t, (&api.RouterDeps{Cfg: &bootstrap.ServerConfig{}}).
				Router(t.Context(), testMux.Router))

			sid, _ := startSession(t, uid)

			req := httptest.NewRequest(http.MethodGet, "/v1/auth/me", nil)
			req.Host = tt.host
			if tt.peer != "" {
				req.RemoteAddr = tt.peer
			}
			if tt.forwardedHost != "" {
				req.Header.Set("X-Forwarded-Host", tt.forwardedHost)
			}
			req.AddCookie(&http.Cookie{Name: testCookieName, Value: sid})

			rec := httptest.NewRecorder()
			testMux.IRouter.(*gin.Engine).ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

			var envelope struct {
				Data struct {
					PortForward *portForwardBody `json:"port_forward"`
				} `json:"data"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope), rec.Body.String())
			require.NotNil(t, envelope.Data.PortForward, "响应必须包含 port_forward 对象")
			assert.Equal(t, tt.want, *envelope.Data.PortForward)
		})
	}
}
