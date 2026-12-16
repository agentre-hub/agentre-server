package appshare_ctr_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/api/appshare"
	"github.com/agentre-hub/agentre-server/internal/controller/appshare_ctr"
	"github.com/agentre-hub/agentre-server/internal/pkg/ginctx"
	"github.com/agentre-hub/agentre-server/internal/service/app_share_svc"
)

type stubShareSvc struct {
	list         []app_share_svc.ShareView
	view         *app_share_svc.ShareView
	err          error
	lastOpen     app_share_svc.OpenInput
	lastUpdate   app_share_svc.UpdateInput
	lastContent  string
	deletedShare int64
	lastUserID   int64
}

func (s *stubShareSvc) List(_ context.Context, userID int64) ([]app_share_svc.ShareView, error) {
	s.lastUserID = userID
	return s.list, s.err
}

func (s *stubShareSvc) GetByRef(_ context.Context, userID int64, _, _, _ string) (*app_share_svc.ShareView, error) {
	s.lastUserID = userID
	return s.view, s.err
}

func (s *stubShareSvc) Open(_ context.Context, userID int64, in app_share_svc.OpenInput) (*app_share_svc.ShareView, error) {
	s.lastUserID = userID
	s.lastOpen = in
	return s.view, s.err
}

func (s *stubShareSvc) Update(_ context.Context, userID, _ int64, in app_share_svc.UpdateInput) (*app_share_svc.ShareView, error) {
	s.lastUserID = userID
	s.lastUpdate = in
	return s.view, s.err
}

func (s *stubShareSvc) UpdateContent(_ context.Context, userID, _ int64, html string) (*app_share_svc.ShareView, error) {
	s.lastUserID = userID
	s.lastContent = html
	return s.view, s.err
}

func (s *stubShareSvc) Delete(_ context.Context, userID, shareID int64) error {
	s.lastUserID = userID
	s.deletedShare = shareID
	return s.err
}

func testGinCtx(userID int64) *gin.Context {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/app-shares", nil)
	if userID > 0 {
		ginctx.SetUserID(c, userID)
	}
	return c
}

func TestAppShareController_CRUDAndMapping(t *testing.T) {
	const digest = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	stub := &stubShareSvc{
		list: []app_share_svc.ShareView{{ID: 1, Kind: "web", Ref: "r1", Prefix: "s-abcdefghijklmnopqrst", URL: "https://s-abcdefghijklmnopqrst.fw.test/", Status: "on", HasPassword: true, OpenCount: 4, ContentSHA256: digest}},
		view: &app_share_svc.ShareView{ID: 1, Kind: "web", Ref: "r1", Prefix: "s-abcdefghijklmnopqrst", URL: "https://s-abcdefghijklmnopqrst.fw.test/", Status: "on", HasPassword: true, OpenCount: 4, ContentSHA256: digest},
	}
	ctr := appshare_ctr.New(stub)
	c := testGinCtx(7)

	listResp, err := ctr.List(c, &appshare.ListRequest{})
	require.NoError(t, err)
	require.Len(t, listResp.Shares, 1)
	assert.Equal(t, int64(4), listResp.Shares[0].OpenCount)
	assert.True(t, listResp.Shares[0].HasPassword)
	assert.Equal(t, digest, listResp.Shares[0].ContentSHA256)

	openResp, err := ctr.Open(c, &appshare.OpenRequest{Kind: "web", Ref: "r1", HTML: "<h1>hi</h1>"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), openResp.Share.ID)
	assert.Equal(t, "<h1>hi</h1>", stub.lastOpen.HTML)

	getResp, err := ctr.GetByRef(c, &appshare.GetByRefRequest{Kind: "web", Ref: "r1"})
	require.NoError(t, err)
	assert.Equal(t, "r1", getResp.Share.Ref)

	off := "off"
	updResp, err := ctr.Update(c, &appshare.UpdateRequest{ID: 1, Status: &off, RotatePrefix: true})
	require.NoError(t, err)
	assert.Equal(t, int64(1), updResp.Share.ID)
	assert.True(t, stub.lastUpdate.RotatePrefix)

	contentResp, err := ctr.UpdateContent(c, &appshare.UpdateContentRequest{ID: 1, HTML: "<h1>v2</h1>"})
	require.NoError(t, err)
	assert.Equal(t, int64(1), contentResp.Share.ID)
	assert.Equal(t, "<h1>v2</h1>", stub.lastContent)

	_, err = ctr.Delete(c, &appshare.DeleteRequest{ID: 1})
	require.NoError(t, err)
	assert.Equal(t, int64(1), stub.deletedShare)
	assert.Equal(t, int64(7), stub.lastUserID)

	// 未鉴权上下文必须报错
	_, err = ctr.List(testGinCtx(0), &appshare.ListRequest{})
	assert.Error(t, err)
}
