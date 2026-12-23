// Package modelcatalog 是模型资料下发（官方价与上下文长度，规格 2026-12-22-token-usage
// 「读取」）的 HTTP 契约。形状归共享 module syncwire 所有，桌面端、agentred 与本仓同一份。
package modelcatalog

import (
	"github.com/cago-frame/cago/server/mux"

	"github.com/agentre-hub/agentre/pkg/syncwire"
)

// ReadRequest 读当前的模型资料；Revision 是调用方手里那份的版本号，没有就不带。
type ReadRequest struct {
	mux.Meta `path:"/v1/model-catalog" method:"GET"`
	Revision string `form:"revision"`
}

// ReadResponse 是整张表，或者「没变」。
type ReadResponse = syncwire.ModelCatalog
