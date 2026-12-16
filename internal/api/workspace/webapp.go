package workspace

import (
	"github.com/agentre-hub/agentre/pkg/syncwire"
	"github.com/cago-frame/cago/server/mux"
)

// WebAppItem 是一条已同步网页应用定义（kind=web_app），供控制台应用页展示、打开与分享。
type WebAppItem struct {
	SyncID    string                 `json:"sync_id"`
	Version   int64                  `json:"version"`
	UpdatedAt int64                  `json:"updated_at"`
	Payload   syncwire.WebAppPayload `json:"payload"`
}

type ListWebAppsRequest struct {
	mux.Meta `path:"/v1/workspace/web-apps" method:"GET"`
}

type ListWebAppsResponse struct {
	WebApps []WebAppItem `json:"web_apps"`
}

type DeleteWebAppRequest struct {
	mux.Meta `path:"/v1/workspace/web-apps/delete" method:"POST"`
	SyncID   string `json:"sync_id" binding:"required,max=255"`
}
