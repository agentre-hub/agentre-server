package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cago-frame/cago/database/redis"
	"github.com/cago-frame/cago/server/mux/muxtest"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/agentre-hub/agentre-server/internal/bootstrap"
	"github.com/agentre-hub/agentre-server/internal/middleware/bearertest"
	"github.com/agentre-hub/agentre-server/internal/model/entity/device_entity"
	"github.com/agentre-hub/agentre-server/internal/pkg/session"
	"github.com/agentre-hub/agentre-server/internal/service/auth_svc"
	"github.com/agentre-hub/agentre-server/internal/service/device_svc"
	"github.com/agentre-hub/agentre-server/internal/service/review_svc"
	"github.com/agentre-hub/agentre-server/internal/testutils"
)

type stubReviewSvc struct{ review_svc.ReviewSvc }

func (stubReviewSvc) List(context.Context, review_svc.ListQuery) (*review_svc.ListResult, error) {
	return &review_svc.ListResult{
		Items:        []review_svc.ReviewView{},
		StatusCounts: map[string]int64{},
	}, nil
}

func (stubReviewSvc) Close(context.Context, int64, string) (*review_svc.MutationResult, error) {
	return &review_svc.MutationResult{SyncID: "rev-1", Version: 1}, nil
}

func (stubReviewSvc) SetMark(context.Context, review_svc.SetMarkInput) (*review_svc.MutationResult, error) {
	return &review_svc.MutationResult{SyncID: "mk-1", Version: 2}, nil
}

func (stubReviewSvc) AddReviewer(context.Context, review_svc.ReviewerActionInput) (*review_svc.MutationResult, error) {
	return &review_svc.MutationResult{SyncID: "rev-1", Version: 3}, nil
}

func (stubReviewSvc) DeleteComment(context.Context, review_svc.DeleteCommentInput) (*review_svc.CommentMutationResult, error) {
	return &review_svc.CommentMutationResult{SyncID: "cm-1", Version: 4}, nil
}

func (stubReviewSvc) Arrange(context.Context, review_svc.ArrangeInput) (string, error) {
	return "arrange", nil
}

func (stubReviewSvc) Resume(context.Context, review_svc.ResumeInput) (*review_svc.MutationResult, error) {
	return &review_svc.MutationResult{SyncID: "rev-1", Version: 5}, nil
}

func newReviewAuthRouter(t *testing.T) (*gin.Engine, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	testutils.Redis(t)

	prevAuth := auth_svc.Default()
	store := session.New(redis.Default())
	auth_svc.SetDefault(auth_svc.New(redis.Default(), store))
	t.Cleanup(func() { auth_svc.SetDefault(prevAuth) })

	sid, sess, err := store.Create(context.Background(), 7, session.Client{UserAgent: "ua", IP: "127.0.0.1"})
	require.NoError(t, err)

	testMux := muxtest.NewTestMux()
	require.NoError(t, (&RouterDeps{
		Cfg:            &bootstrap.ServerConfig{PublicURL: "https://app.example.com"},
		Bearer:         bearertest.Resolver{},
		PersonalTokens: &scopedPATs{},
		Review:         stubReviewSvc{},
	}).Router(context.Background(), testMux.Router))
	return testMux.IRouter.(*gin.Engine), sid, sess.CSRFToken
}

func TestRouter_ReviewsAuthAndCSRF(t *testing.T) {
	engine, sessID, csrf := newReviewAuthRouter(t)

	t.Run("unauthenticated refused 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/reviews", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("personal token refused 401 on review routes", func(t *testing.T) {
		all := patToken("read", "chat", "approve", "resources:write", "devices:write")
		for _, rt := range []struct{ method, path, body string }{
			{http.MethodGet, "/v1/reviews", ``},
			{http.MethodPost, "/v1/reviews/rev-1/close", `{}`},
		} {
			w := serveWithBearer(engine, rt.method, rt.path, all, rt.body)
			assert.Equal(t, http.StatusUnauthorized, w.Code, rt.path)
		}
	})

	t.Run("browser session GET allowed without CSRF", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/v1/reviews", nil)
		req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sessID})
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})

	t.Run("browser session writes refused 403 without CSRF on all new routes", func(t *testing.T) {
		for _, rt := range []struct{ method, path, body string }{
			{http.MethodPost, "/v1/reviews/rev-1/close", `{}`},
			{http.MethodPut, "/v1/reviews/rev-1/marks/1-1", `{"mark":"approved"}`},
			{http.MethodPut, "/v1/reviews/rev-1/reviewers/ag-1", `{}`},
			{http.MethodDelete, "/v1/reviews/rev-1/comments/cm-1", ``},
			{http.MethodPost, "/v1/reviews/arrange", `{"conversation":"conv-1"}`},
			{http.MethodPost, "/v1/reviews/rev-1/resume", `{"agent_sync_id":"ag-1"}`},
		} {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
			req.Header.Set("Content-Type", "application/json")
			req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sessID})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusForbidden, w.Code, rt.method+" "+rt.path)
		}
	})

	t.Run("browser session writes allowed with CSRF and origin on new routes", func(t *testing.T) {
		for _, rt := range []struct{ method, path, body string }{
			{http.MethodPost, "/v1/reviews/rev-1/close", `{}`},
			{http.MethodPut, "/v1/reviews/rev-1/marks/1-1", `{"mark":"approved"}`},
			{http.MethodPut, "/v1/reviews/rev-1/reviewers/ag-1", `{}`},
			{http.MethodDelete, "/v1/reviews/rev-1/comments/cm-1", ``},
			{http.MethodPost, "/v1/reviews/arrange", `{"conversation":"conv-1"}`},
			{http.MethodPost, "/v1/reviews/rev-1/resume", `{"agent_sync_id":"ag-1"}`},
		} {
			req := httptest.NewRequest(rt.method, rt.path, strings.NewReader(rt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-CSRF-Token", csrf)
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.AddCookie(&http.Cookie{Name: session.CookieName, Value: sessID})
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			assert.Equal(t, http.StatusOK, w.Code, rt.method+" "+rt.path+": "+w.Body.String())
		}
	})

	t.Run("device access token allowed", func(t *testing.T) {
		tok := bearertest.Issue(device_svc.Principal{AccountID: 7, DeviceID: 2, Kind: device_entity.KindDesktop})
		w := serveWithBearer(engine, http.MethodPost, "/v1/reviews/rev-1/close", tok, `{}`)
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})
}
