package middleware_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/middleware"
	"github.com/agentre-hub/agentre-server/internal/pkg/code"
)

// otherContractVersion 是「另一端的另一个版本」：由当前契约版本推导，升版本时永远不会与它
// 相等。写死一个字面量只会在下一次升版本时让这条用例莫名其妙地变绿（它曾经是 0.2.0）。
const otherContractVersion = syncwire.ContractVersion + "-other"

type countingBody struct {
	rest  string
	reads int
}

func (b *countingBody) Read(p []byte) (int, error) {
	b.reads++
	if b.rest == "" {
		return 0, io.EOF
	}
	n := copy(p, b.rest)
	b.rest = b.rest[n:]
	return n, nil
}

func TestSyncVersion_ComparesTheHeaderLiterallyAndNeverReadsTheBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name   string
		header *string
		want   int
	}{
		{"missing", nil, http.StatusUpgradeRequired},
		{"empty", strPtr(""), http.StatusUpgradeRequired},
		{"different", strPtr(otherContractVersion), http.StatusUpgradeRequired},
		{"prefix v", strPtr("v" + syncwire.ContractVersion), http.StatusUpgradeRequired},
		{"trailing space", strPtr(syncwire.ContractVersion + " "), http.StatusUpgradeRequired},
		{"matching", strPtr(syncwire.ContractVersion), http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			called := 0
			r := gin.New()
			r.POST("/x", middleware.SyncVersion(), func(c *gin.Context) {
				called++
				c.Status(http.StatusOK)
			})
			body := &countingBody{rest: `{"payload":"unread"}`}
			req := httptest.NewRequest(http.MethodPost, "/x", body)
			if tc.header != nil {
				req.Header.Set(syncwire.HeaderContractVersion, *tc.header)
			}
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			assert.Equal(t, tc.want, w.Code, w.Body.String())
			if tc.want == http.StatusOK {
				assert.Equal(t, 1, called)
				return
			}
			assert.Zero(t, called, "被拒的请求不该进入处理器")
			assert.Zero(t, body.reads, "版本检查不读请求体")

			var envelope struct {
				Code int                       `json:"code"`
				Msg  string                    `json:"msg"`
				Data *syncwire.VersionMismatch `json:"data"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &envelope))
			assert.Equal(t, code.SyncVersionMismatch, envelope.Code)
			assert.Equal(t, syncwire.CodeVersionMismatch, envelope.Code)
			assert.NotEmpty(t, envelope.Msg)
			require.NotNil(t, envelope.Data)
			assert.Equal(t, syncwire.ContractVersion, envelope.Data.ServerVersion)
			want := ""
			if tc.header != nil {
				want = *tc.header
			}
			assert.Equal(t, want, envelope.Data.ClientVersion, "client_version 原样回显请求头")
		})
	}
}

func strPtr(s string) *string { return &s }
