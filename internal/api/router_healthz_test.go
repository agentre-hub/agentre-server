package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/database/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apihealthz "github.com/agentre-hub/agentre-server/internal/api/healthz"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type healthzBody struct {
	Status      string `json:"status"`
	DBPing      bool   `json:"db_ping"`
	Redis       bool   `json:"redis"`
	SyncVersion string `json:"sync_version"`
}

func serveHealthz(t *testing.T) (*httptest.ResponseRecorder, healthzBody) {
	t.Helper()
	engine := newScopeRouter(t)
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/v1/healthz", nil))
	var envelope struct {
		Code int         `json:"code"`
		Data healthzBody `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope), w.Body.String())
	return w, envelope.Data
}

func TestRouter_HealthzReportsTheSyncContractVersion(t *testing.T) {
	testutils.Redis(t)
	_, gormDB, _ := testutils.Database(t)
	db.SetDefault(gormDB)

	w, data := serveHealthz(t)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "ok", data.Status)
	assert.True(t, data.DBPing)
	assert.True(t, data.Redis)
	assert.Equal(t, syncwire.ContractVersion, data.SyncVersion)
}

func TestRouter_HealthzStillReportsTheSyncVersionWhenTheDatabaseAndRedisAreDown(t *testing.T) {
	mini := testutils.Redis(t)
	mini.Close()
	_, gormDB, sqlMock := testutils.Database(t)
	db.SetDefault(gormDB)
	sqlDB, err := gormDB.DB()
	require.NoError(t, err)
	sqlMock.ExpectClose()
	require.NoError(t, sqlDB.Close())

	w, data := serveHealthz(t)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "ok", data.Status)
	assert.False(t, data.DBPing)
	assert.False(t, data.Redis)
	assert.Equal(t, syncwire.ContractVersion, data.SyncVersion)

	// 这个用例把全局默认库关了；换一台开着的，别让后面的用例撞上一个已关闭的连接。
	_, fresh, _ := testutils.Database(t)
	db.SetDefault(fresh)
}

func TestHealthzResponse_JSONNameIsTheSharedContractField(t *testing.T) {
	field, ok := reflect.TypeOf(apihealthz.HealthzResponse{}).FieldByName("SyncVersion")
	require.True(t, ok)
	assert.Equal(t, syncwire.HealthzVersionField, field.Tag.Get("json"))
}
