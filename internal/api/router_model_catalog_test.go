package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/agentre-hub/agentre/pkg/syncwire/syncwiretest"

	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/model_catalog_svc"
)

// 谁能读模型资料（规格 2026-12-22-token-usage「读取」）：桌面端、agentred 与控制台会话可以，
// cli 设备与个人令牌 403。
func TestRouter_ModelCatalogReaders(t *testing.T) {
	h := newVersionHarness(t, 100)
	prev := auth_svc.Default()
	auth_svc.SetDefault(auth_svc.New(redis.Default(), session.New(redis.Default())))
	t.Cleanup(func() { auth_svc.SetDefault(prev) })
	for name, tc := range map[string]struct {
		token  string
		status int
	}{
		"desktop":        {bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 4, Kind: device_entity.KindDesktop}), http.StatusOK},
		"agentred":       {agentredToken(7, 9), http.StatusOK},
		"cli device":     {bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 3, Kind: device_entity.KindCLI}), http.StatusForbidden},
		"personal token": {patToken("read", "chat", "resources:write"), http.StatusForbidden},
		"no credentials": {"", http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			h.models.revisions = nil
			w, _ := serveVersion(h.engine, http.MethodGet, syncwire.PathModelCatalog+"?revision=r9", tc.token, "", versionStr(syncwire.ContractVersion))
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.Equal(t, []string{"r9"}, h.models.revisions)
			} else {
				assert.Empty(t, h.models.revisions)
			}
		})
	}

	// 浏览器没有同步契约版本，不该被要求带。
	t.Run("browser session", func(t *testing.T) {
		sid, _, err := auth_svc.Default().StartSession(context.Background(), 7)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodGet, syncwire.PathModelCatalog, nil)
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sid})
		w := httptest.NewRecorder()
		h.engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}

type sampleModelCatalog struct {
	model_catalog_svc.ModelCatalogSvc
	sample string
}

func (s sampleModelCatalog) Read(context.Context, string) (*syncwire.ModelCatalog, error) {
	out := new(syncwire.ModelCatalog)
	return out, json.Unmarshal([]byte(s.sample), out)
}

// 信封里的 data 与两端共用的样例逐字节相同：真实路由与编码没有多加、改写或换序任何字段。
func TestRouter_ModelCatalogAnswersTheSharedSampleBytes(t *testing.T) {
	h := newVersionHarness(t, 100)
	for name, sample := range map[string]string{
		"full": syncwiretest.ModelCatalog, "unchanged": syncwiretest.ModelCatalogUnchanged,
	} {
		t.Run(name, func(t *testing.T) {
			model_catalog_svc.SetDefault(sampleModelCatalog{sample: sample})
			w, _ := serveVersion(h.engine, http.MethodGet, syncwire.PathModelCatalog, agentredToken(7, 9), "", versionStr(syncwire.ContractVersion))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var envelope struct {
				Data json.RawMessage `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
			assert.Equal(t, sample, string(envelope.Data))
		})
	}
}
