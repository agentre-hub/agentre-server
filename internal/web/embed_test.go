package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	cagomw "github.com/cago-frame/cago/middleware"
	"github.com/gin-gonic/gin"
	"github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// TestNoRouteHandler_AssetsReturn404 是本项修复的决定性用例：滚动更新期间，
// 浏览器拿着新副本的 index.html 向旧副本要新 hash 的 /assets/*，旧副本没有
// 这个文件时必须回 404；回落 index.html 会返回 200 + text/html，浏览器把
// HTML 当 JS 解析报错，而 200 既不触发重试也不会被监控计成失败。
func TestNoRouteHandler_AssetsReturn404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("/assets/ 下不存在的文件返回 404", t, func() {
		handler, err := newNoRouteHandler()
		convey.So(err, convey.ShouldBeNil)

		engine := gin.New()
		engine.NoRoute(handler)

		req := httptest.NewRequest(http.MethodGet, "/assets/does-not-exist.js", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		convey.So(w.Code, convey.ShouldEqual, http.StatusNotFound)
		// body 是 gin 默认的空 404，而不是 index.html 的内容。
		// 这里断言「完全为空」而不是「短于 N 字节」：make prepare-web-dist 造的
		// 测试用 index.html 只有 15 字节，任何带阈值的写法都是恒真的。
		convey.So(w.Body.String(), convey.ShouldBeEmpty)
		convey.So(w.Header().Get("Content-Type"), convey.ShouldNotContainSubstring, "text/html")
	})
}

// TestNoRouteHandler_SPAFallback 验证无扩展名的前端路由回落行为不变。
func TestNoRouteHandler_SPAFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("无扩展名的 SPA 路由仍回落 index.html", t, func() {
		handler, err := newNoRouteHandler()
		convey.So(err, convey.ShouldBeNil)

		engine := gin.New()
		engine.NoRoute(handler)

		req := httptest.NewRequest(http.MethodGet, "/device", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		convey.So(w.Code, convey.ShouldEqual, http.StatusOK)
		convey.So(w.Header().Get("Content-Type"), convey.ShouldContainSubstring, "text/html")
	})
}

// TestNoRouteHandler_V1Returns404 验证 /v1/ 未命中仍是 404，不被 SPA 回落吞掉。
func TestNoRouteHandler_V1Returns404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("/v1/ 未命中返回 404", t, func() {
		handler, err := newNoRouteHandler()
		convey.So(err, convey.ShouldBeNil)

		engine := gin.New()
		engine.NoRoute(handler)

		req := httptest.NewRequest(http.MethodGet, "/v1/nonexistent", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		convey.So(w.Code, convey.ShouldEqual, http.StatusNotFound)
	})
}

// TestNoRouteHandler_RootServesIndex 验证根路径仍然拿得到 index.html。
func TestNoRouteHandler_RootServesIndex(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("根路径返回 index.html", t, func() {
		handler, err := newNoRouteHandler()
		convey.So(err, convey.ShouldBeNil)

		engine := gin.New()
		engine.NoRoute(handler)

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		convey.So(w.Code, convey.ShouldEqual, http.StatusOK)
		convey.So(w.Header().Get("Content-Type"), convey.ShouldContainSubstring, "text/html")
		convey.So(w.Body.Len(), convey.ShouldBeGreaterThan, 0)
	})
}

// TestNoRouteHandler_PluginOAuthCallbackPrivacy 验证 /oauth/plugin/callback：
// 返回 SPA 页面时带 Referrer-Policy: no-referrer 与 Cache-Control: no-store，
// 且服务端访问日志不记录 query 里的授权码或 state。
func TestNoRouteHandler_PluginOAuthCallbackPrivacy(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("/oauth/plugin/callback 不记录查询参数并设置防泄漏头", t, func() {
		handler, err := newNoRouteHandler()
		convey.So(err, convey.ShouldBeNil)

		core, logs := observer.New(zap.DebugLevel)
		engine := gin.New()
		engine.Use(cagomw.Logger(zap.New(core)))
		engine.NoRoute(handler)

		const secretCode = "oauth-secret-code-987654"
		const opaqueState = "oauth-state-xyz-123"
		req := httptest.NewRequest(http.MethodGet,
			PluginOAuthCallbackPath+"?code="+secretCode+"&state="+opaqueState, nil)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)

		convey.So(w.Code, convey.ShouldEqual, http.StatusOK)
		convey.So(w.Header().Get("Content-Type"), convey.ShouldContainSubstring, "text/html")
		convey.So(w.Header().Get("Referrer-Policy"), convey.ShouldEqual, "no-referrer")
		convey.So(w.Header().Get("Cache-Control"), convey.ShouldEqual, "no-store")
		convey.So(req.URL.RawQuery, convey.ShouldBeEmpty)

		for _, entry := range logs.All() {
			convey.So(entry.Message, convey.ShouldNotContainSubstring, secretCode)
			convey.So(entry.Message, convey.ShouldNotContainSubstring, opaqueState)
			for _, f := range entry.Context {
				convey.So(f.String, convey.ShouldNotContainSubstring, secretCode)
				convey.So(f.String, convey.ShouldNotContainSubstring, opaqueState)
			}
		}

		// 带尾斜杠的回调路径同样由 React Router 命中回调页，必须同样清除 query 并下发防泄漏响应头。
		logs.TakeAll()
		reqSlash := httptest.NewRequest(http.MethodGet,
			PluginOAuthCallbackPath+"/?code="+secretCode+"&state="+opaqueState, nil)
		wSlash := httptest.NewRecorder()
		engine.ServeHTTP(wSlash, reqSlash)

		convey.So(wSlash.Code, convey.ShouldEqual, http.StatusOK)
		convey.So(wSlash.Header().Get("Referrer-Policy"), convey.ShouldEqual, "no-referrer")
		convey.So(wSlash.Header().Get("Cache-Control"), convey.ShouldEqual, "no-store")
		convey.So(reqSlash.URL.RawQuery, convey.ShouldBeEmpty)
		for _, entry := range logs.All() {
			convey.So(entry.Message, convey.ShouldNotContainSubstring, secretCode)
			convey.So(entry.Message, convey.ShouldNotContainSubstring, opaqueState)
			for _, f := range entry.Context {
				convey.So(f.String, convey.ShouldNotContainSubstring, secretCode)
				convey.So(f.String, convey.ShouldNotContainSubstring, opaqueState)
			}
		}
	})
}
